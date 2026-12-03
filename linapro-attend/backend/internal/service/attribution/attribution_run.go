// 本文件实现一轮归属的编排：取到期标记 → 反解 → 分组切批 → 调 user_tasks → 写每日记录 → 收尾。
//
// 收尾按标记分三类（design D3）：
//   - remove：归属成功，或确定无法再处理（格式非法、单人 / 整批永久错误、超出实时范围），条件删除；
//   - postpone：可重试的失败且仍在实时范围内，条件推迟到 now + retryDelay；
//   - 两类都按「分数没变才动」执行，处理期间被新打卡刷新过的标记保持原样，下一轮按新分数处理。
package attribution

import (
	"context"
	"errors"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/larksvc"
)

// settlement 汇总本轮需要收尾的标记。
type settlement struct {
	// remove 是要条件删除的标记。
	remove []pendingq.Entry
	// postpone 是要条件推迟的标记。
	postpone []pendingq.Entry
}

// Run 执行一轮归属。
func (s *serviceImpl) Run(ctx context.Context) RoundResult {
	entries, err := s.queue.FetchDue(ctx, s.now(), fetchLimit)
	if err != nil {
		s.markRedisDown(ctx, err)
		return RoundResult{Skipped: true}
	}
	s.markRedisUp(ctx)
	if len(entries) == 0 {
		return RoundResult{}
	}

	var (
		started = time.Now()
		result  = RoundResult{Fetched: len(entries)}
		settle  settlement
	)
	items := s.parseEntries(ctx, entries, &result, &settle)
	batches := planBatches(items)
	result.Batches = len(batches)
	for i := range batches {
		s.processBatch(ctx, &batches[i], &result, &settle)
	}
	s.settle(ctx, &settle, &result)

	logger.Infof(ctx, "linapro-attend：归属本轮完成 读到=%d 批数=%d 成功=%d 失败=%d 推迟=%d 移出=%d 耗时=%s",
		result.Fetched, result.Batches, result.Succeeded, result.Failed, result.Postponed, result.Dropped,
		time.Since(started))
	return result
}

// parseEntries 反解 member；格式非法的标记无法处理也无法修复，记入移出并告警。
func (s *serviceImpl) parseEntries(
	ctx context.Context, entries []pendingq.Entry, result *RoundResult, settle *settlement,
) []item {
	items := make([]item, 0, len(entries))
	for _, entry := range entries {
		marker, err := pendingq.ParseMarker(entry.Member)
		if err != nil {
			logger.Warningf(ctx, "linapro-attend：待归属标记格式非法，移出队列：%v", err)
			settle.remove = append(settle.remove, entry)
			result.Dropped++
			continue
		}
		items = append(items, item{entry: entry, marker: marker})
	}
	return items
}

// processBatch 处理一批：调 user_tasks，剔除单人永久错误，其余交给 DailyWriter。
func (s *serviceImpl) processBatch(ctx context.Context, b *batch, result *RoundResult, settle *settlement) {
	started := time.Now()
	from, to, err := queryDateRange(b.workDate)
	if err != nil {
		// 反解时已校验过考勤日格式，走到这里说明解析口径不一致，按永久错误移出。
		logger.Warningf(ctx, "linapro-attend：归属批次考勤日非法，整批移出 app_id=%s 人数=%d：%v",
			b.appID, len(b.userIDs), err)
		s.dropAll(b.items, result, settle)
		return
	}
	queried, err := s.lark.QueryUserTasks(ctx, b.appID, b.userIDs, from, to)
	if err != nil {
		if bizerr.Is(err, larksvc.CodeAppNotConfigured) {
			logger.Warningf(ctx, "linapro-attend：飞书应用 %s 已不在配置中，整批 %d 人的待归属标记移出（考勤日 %s）",
				b.appID, len(b.userIDs), b.workDate)
			s.dropAll(b.items, result, settle)
			return
		}
		logger.Warningf(ctx, "linapro-attend：调用 user_tasks 失败 app_id=%s 考勤日=%s 人数=%d 耗时=%s：%v",
			b.appID, b.workDate, len(b.userIDs), time.Since(started), err)
		for _, it := range b.items {
			s.fail(ctx, it, err, result, settle)
		}
		return
	}
	if queried == nil {
		queried = &larkattend.UserTaskQueryResult{}
	}

	rejected := rejectedUserIDs(queried)
	tasksByUser := groupTasksByUser(queried.Tasks)
	subjects := make([]Subject, 0, len(b.items))
	pending := make([]item, 0, len(b.items))
	for _, it := range b.items {
		if reason, ok := rejected[it.marker.LarkUserID]; ok {
			logger.Warningf(ctx, "linapro-attend：飞书判定 user_id %s %s，移出待归属标记（app_id=%s emp_id=%d 考勤日=%s）",
				it.marker.LarkUserID, reason, it.marker.AppID, it.marker.EmpID, it.marker.WorkDate)
			settle.remove = append(settle.remove, it.entry)
			result.Dropped++
			continue
		}
		subjects = append(subjects, Subject{Marker: it.marker, Tasks: tasksByUser[it.marker.LarkUserID]})
		pending = append(pending, it)
	}

	succeeded, failed := s.write(ctx, subjects, pending, result, settle)
	logger.Infof(ctx, "linapro-attend：归属批次 app_id=%s 考勤日=%s 人数=%d 耗时=%s 成功=%d 失败=%d 飞书剔除=%d",
		b.appID, b.workDate, len(b.userIDs), time.Since(started), succeeded, failed, len(b.items)-len(pending))
}

// write 把一批员工交给 DailyWriter，按下标对应的结果分流成功、推迟与移出，返回成功与未成功数。
//
// 移出（ErrSubjectDropped）只发生在「预建判定这个人当天不应有记录」时：继续推迟只会每分钟
// 重复一次注定失败的调用，因此直接丢掉标记并告警（spec「待归属标记与批量归属」）。
func (s *serviceImpl) write(
	ctx context.Context, subjects []Subject, pending []item, result *RoundResult, settle *settlement,
) (succeeded, failed int) {
	if len(subjects) == 0 {
		return 0, 0
	}
	errs := s.writer.RefreshAttribution(ctx, subjects)
	if len(errs) != len(subjects) {
		mismatch := gerror.Newf("每日记录写入返回 %d 个结果，期望 %d 个", len(errs), len(subjects))
		errs = make([]error, len(subjects))
		for i := range errs {
			errs[i] = mismatch
		}
	}
	for i, it := range pending {
		switch {
		case errs[i] == nil:
			settle.remove = append(settle.remove, it.entry)
			result.Succeeded++
			succeeded++
		case errors.Is(errs[i], ErrSubjectDropped):
			logger.Warningf(ctx, "linapro-attend：该员工该考勤日不应有每日记录，移出待归属标记"+
				"（app_id=%s emp_id=%d 考勤日=%s）：%v",
				it.marker.AppID, it.marker.EmpID, it.marker.WorkDate, errs[i])
			settle.remove = append(settle.remove, it.entry)
			result.Dropped++
		default:
			s.fail(ctx, it, errs[i], result, settle)
			failed++
		}
	}
	return succeeded, failed
}

// fail 处理一条可重试的失败：仍在实时范围内则推迟，否则移出并告警交给每日对账。
func (s *serviceImpl) fail(ctx context.Context, it item, cause error, result *RoundResult, settle *settlement) {
	result.Failed++
	if beyondRealtime(it.marker.WorkDate, s.now()) {
		logger.Warningf(ctx, "linapro-attend：待归属标记已超出实时归属范围，放弃重试并交给每日对账"+
			"（app_id=%s emp_id=%d 考勤日=%s）：%v", it.marker.AppID, it.marker.EmpID, it.marker.WorkDate, cause)
		settle.remove = append(settle.remove, it.entry)
		result.Dropped++
		return
	}
	settle.postpone = append(settle.postpone, it.entry)
}

// dropAll 把整批标记记入移出（整批永久错误）。
func (s *serviceImpl) dropAll(items []item, result *RoundResult, settle *settlement) {
	for _, it := range items {
		settle.remove = append(settle.remove, it.entry)
		result.Dropped++
	}
}

// settle 执行条件删除与条件推迟；Redis 失败只记告警，标记原样保留，下一轮会再次读到。
func (s *serviceImpl) settle(ctx context.Context, settle *settlement, result *RoundResult) {
	if removed, err := s.queue.RemoveUnchanged(ctx, settle.remove); err != nil {
		logger.Warningf(ctx, "linapro-attend：待归属标记条件删除失败，下一轮将重复处理 %d 条：%v", len(settle.remove), err)
	} else if kept := len(settle.remove) - removed; kept > 0 {
		logger.Infof(ctx, "linapro-attend：%d 条待归属标记处理期间有新打卡，保留到下一轮", kept)
	}
	if len(settle.postpone) == 0 {
		return
	}
	until := s.now().Add(s.retryDelay)
	postponed, err := s.queue.PostponeUnchanged(ctx, settle.postpone, until)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：待归属标记条件推迟失败，%d 条将在下一轮立即重试：%v", len(settle.postpone), err)
		return
	}
	result.Postponed = postponed
	logger.Warningf(ctx, "linapro-attend：%d 条待归属标记归属失败，推迟 %s 后重试（实际推迟 %d 条）",
		len(settle.postpone), s.retryDelay, postponed)
}

// markRedisDown 在 Redis 由可用转为不可用时记一次告警，持续不可用期间不重复刷日志。
func (s *serviceImpl) markRedisDown(ctx context.Context, err error) {
	if s.redisDown.CompareAndSwap(false, true) {
		logger.Warningf(ctx, "linapro-attend：读取待归属队列失败，归属 worker 降级跳过，直到 Redis 恢复：%v", err)
	}
}

// markRedisUp 在 Redis 恢复时记一次信息。
func (s *serviceImpl) markRedisUp(ctx context.Context) {
	if s.redisDown.CompareAndSwap(true, false) {
		logger.Infof(ctx, "linapro-attend：待归属队列已恢复，归属 worker 继续处理")
	}
}

// rejectedUserIDs 汇总飞书剔除的 user_id 及原因（单人永久错误）。
func rejectedUserIDs(queried *larkattend.UserTaskQueryResult) map[string]string {
	rejected := make(map[string]string, len(queried.InvalidUserIDs)+len(queried.UnauthorizedUserIDs))
	for _, id := range queried.InvalidUserIDs {
		rejected[id] = "无效"
	}
	for _, id := range queried.UnauthorizedUserIDs {
		rejected[id] = "当前应用无数据权限"
	}
	return rejected
}

// groupTasksByUser 把 user_tasks 结果按 user_id 归组。
func groupTasksByUser(tasks []larkattend.UserTask) map[string][]larkattend.UserTask {
	grouped := make(map[string][]larkattend.UserTask, len(tasks))
	for _, task := range tasks {
		grouped[task.UserID] = append(grouped[task.UserID], task)
	}
	return grouped
}
