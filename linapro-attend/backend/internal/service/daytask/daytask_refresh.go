// 本文件实现排班刷新任务（design D22 时间表、任务 8.4c）。
//
// 一轮步骤固定：
//  1. 从镜像列出排班制（group_type=2）考勤组，固定班制不参与；
//  2. 逐组查需打卡成员（member_clock_type=1），跨组按 user_id 去重，解析成员工身份；
//  3. 每 50 人查一次今天与昨天的排班（user_daily_shifts，一次请求覆盖两天）；
//  4. 对两天的每个考勤日调「刷新排班快照」：班次没变不写，下班窗口已关的那天跳过；
//  5. 今天没有记录的人当场补预建（昨天缺行只跳过，不新建）。
//
// 失败口径：本任务任何失败只记日志、等下一轮——下一轮还是同样的数据，重试代价远小于告警噪音；
// 方法本身不返回错误，宿主把这一轮记为成功。
package daytask

import (
	"context"
	"time"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// RefreshShifts 执行一轮排班刷新。
func (s *serviceImpl) RefreshShifts(ctx context.Context) (*RefreshResult, error) {
	var (
		now       = s.now()
		today     = dayStart(now)
		yesterday = today.AddDate(0, 0, -1)
		result    = &RefreshResult{}
	)
	groups, err := s.store.LoadGroups(ctx, []int{int(docenum.GroupTypeScheduled)})
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：排班刷新读取考勤组镜像失败，等下一轮：%v", err)
		return result, nil
	}
	result.Groups = len(groups)
	for _, app := range groupByApp(groups) {
		s.refreshApp(ctx, app, yesterday, today, result)
	}
	logger.Infof(ctx, "linapro-attend：排班刷新完成 考勤组=%d 需打卡成员=%d 重写=%d 未变=%d 窗口已关=%d "+
		"跳过=%d 缺记录=%d 补建=%d", result.Groups, result.Members, result.Rewritten, result.Unchanged,
		result.WindowClosed, result.Skipped, result.Missing, result.Prebuilt)
	return result, nil
}

// refreshApp 为一个应用的排班制考勤组刷新今天与昨天的班次快照。
func (s *serviceImpl) refreshApp(
	ctx context.Context, app appGroups, yesterday, today time.Time, result *RefreshResult,
) {
	members, skippedGroups := s.appMembers(ctx, app)
	if skippedGroups > 0 {
		logger.Warningf(ctx, "linapro-attend：应用 %s 有 %d 个考勤组读取需打卡成员失败，本轮跳过这些组",
			app.appID, skippedGroups)
	}
	if len(members) == 0 {
		return
	}
	userIDs := make([]string, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.userID)
	}
	emps, err := s.users(ctx, app.appID, userIDs)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：应用 %s 解析需打卡成员的员工身份失败，本轮跳过该应用、等下一轮：%v",
			app.appID, err)
		return
	}
	resolved, unresolved := resolveMembers(members, emps)
	result.Members += len(resolved)
	if unresolved > 0 {
		logger.Debugf(ctx, "linapro-attend：应用 %s 有 %d 名需打卡成员解析不到员工身份，本轮跳过",
			app.appID, unresolved)
	}
	for start := 0; start < len(resolved); start += batchSize {
		end := min(start+batchSize, len(resolved))
		s.refreshBatch(ctx, app.appID, yesterday, today, resolved[start:end], emps, result)
	}
}

// refreshBatch 查一批人两天的排班，刷新班次快照并补建当天缺的记录。
//
// 取数失败只跳过这一批：下一轮会重新查同一批人，不会丢数据。
func (s *serviceImpl) refreshBatch(
	ctx context.Context, appID string, yesterday, today time.Time,
	batch []member, emps map[string]Employee, result *RefreshResult,
) {
	userIDs := make([]string, 0, len(batch))
	for _, m := range batch {
		userIDs = append(userIDs, m.userID)
	}
	var (
		from, to = dayOf(yesterday), dayOf(today)
	)
	shifts, err := withRetry(ctx, s.retryDelay, "今天与昨天的排班", appID,
		func(ctx context.Context) ([]larkattend.UserDailyShift, error) {
			return s.lark.QueryUserDailyShifts(ctx, appID, userIDs, from, to)
		})
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：应用 %s 查询今天与昨天的排班失败，本轮跳过这批 %d 人、等下一轮：%v",
			appID, len(batch), err)
		return
	}
	var (
		inputs = planRefresh(appID, yesterday, batch, emps, shifts)
		todays = planRefresh(appID, today, batch, emps, shifts)
	)
	inputs = append(inputs, todays...)
	outcomes, err := s.daily.RefreshSnapshot(ctx, inputs)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：应用 %s 刷新班次快照失败，本轮跳过这批 %d 人、等下一轮：%v",
			appID, len(batch), err)
		return
	}
	if len(outcomes) != len(inputs) {
		logger.Warningf(ctx, "linapro-attend：应用 %s 刷新班次快照返回 %d 个结果，期望 %d 个，本轮不补建",
			appID, len(outcomes), len(inputs))
		return
	}
	countSnapshotOutcomes(outcomes, result)
	s.prebuildMissing(ctx, appID, today, inputs, outcomes, result)
}

// prebuildMissing 为今天没有记录的人调「按人预建」；昨天的缺行只计入统计，不新建。
func (s *serviceImpl) prebuildMissing(
	ctx context.Context, appID string, today time.Time,
	inputs []daily.SnapshotInput, outcomes []daily.SnapshotOutcome, result *RefreshResult,
) {
	missing := make([]daily.PrebuildInput, 0, len(inputs))
	for i, outcome := range outcomes {
		if outcome != daily.SnapshotMissing {
			continue
		}
		result.Missing++
		if !inputs[i].WorkDate.Equal(today) {
			continue
		}
		missing = append(missing, daily.PrebuildInput{
			AppID:    inputs[i].AppID,
			TenantID: inputs[i].TenantID,
			EmpID:    inputs[i].EmpID,
			WorkDate: today,
			GroupID:  inputs[i].GroupID,
			ShiftID:  inputs[i].ShiftID,
		})
	}
	if len(missing) == 0 {
		return
	}
	prebuilt, err := s.daily.Prebuild(ctx, missing)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：应用 %s 补建当天缺的每日记录失败，等下一轮：%v", appID, err)
		return
	}
	for _, outcome := range prebuilt {
		if outcome == daily.PrebuildCreated {
			result.Prebuilt++
		}
	}
}

// countSnapshotOutcomes 把「刷新排班快照」的结果累加进本轮统计。
func countSnapshotOutcomes(outcomes []daily.SnapshotOutcome, result *RefreshResult) {
	for _, outcome := range outcomes {
		switch outcome {
		case daily.SnapshotRewritten:
			result.Rewritten++
		case daily.SnapshotUnchanged:
			result.Unchanged++
		case daily.SnapshotWindowClosed:
			result.WindowClosed++
		case daily.SnapshotMissing:
			// 缺记录单独统计（result.Missing），由补建步骤处理，不算跳过。
		default:
			result.Skipped++
		}
	}
}
