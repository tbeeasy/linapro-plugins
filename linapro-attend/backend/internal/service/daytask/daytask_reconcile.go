// 本文件实现每日对账任务（design D3「身份未解析的补救」、D22 时间表，任务 8.4 / 8.4a）。
//
// 一轮步骤固定：
//  1. 回填最近 7 天 tenant_id=0 AND emp_id=0 的流水：一次查询按 (app_id, lark_user_id) 去重，
//     每个应用一次批量解析，每人一条带 emp_id=0 条件的 UPDATE；员工目录不可用时跳过这一步；
//  2. 从镜像列出全部考勤组（已标记删除的不算），按应用分组；逐组查需打卡成员，跨组按 user_id 去重；
//  3. 每 50 人一次查最近 7 天 + 今天的排班与 user_tasks（一次请求覆盖 8 天，2026-11-26 实测可行）；
//  4. 逐人逐日调「刷新排班快照」：班次 id 没变就保留原快照（design D5），变了才按当前镜像重写并重算；
//  5. 今天缺记录时调「按人预建」补建；过去几天缺记录只计数、不新建（查不到历史成员身份）；
//  6. 对有记录、且飞书返回了这一天打卡结果的人员 × 考勤日调「刷新归属」，重写上下班卡并重算。
//
// 写库全部走 daily 的共用函数，行锁与列归属由它们保证（design D22「行锁」「谁可以改哪些列」）；
// 飞书调用全部在这些函数之外先做完。
//
// 不做的事：不同步镜像（预建负责，design D16）；不把窗口已关的记录标为已完成（窗口关闭结算负责）。
//
// 失败口径：飞书接口按固定间隔重试 3 次（与预建同口径）；某个应用的任一部分失败只跳过这一部分，
// 同一应用的其他批次与其他应用照常。全部应用对完后，对失败的应用合并发一条告警（larkalert 按种类
// 防抖，逐个应用发会被吞掉），并返回错误让宿主把这一轮记为失败。
package daytask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// reconcileLookbackDays 是每日对账回看的天数：最近 7 天，另加今天（design D3 / D22）。
const reconcileLookbackDays = 7

// reconcileFailures 按应用收集一轮对账中没对完的部分，应用顺序按首次失败的先后。
type reconcileFailures struct {
	// appIDs 是出现过失败的应用，按首次失败的先后排列。
	appIDs []string
	// reasons 是各应用的失败原因。
	reasons map[string][]string
}

// add 记录一个应用的一条失败原因。
func (f *reconcileFailures) add(appID, reason string) {
	if f.reasons == nil {
		f.reasons = make(map[string][]string, 2)
	}
	if _, seen := f.reasons[appID]; !seen {
		f.appIDs = append(f.appIDs, appID)
	}
	f.reasons[appID] = append(f.reasons[appID], reason)
}

// Reconcile 执行一轮每日对账。
func (s *serviceImpl) Reconcile(ctx context.Context) (*ReconcileResult, error) {
	var (
		today    = dayStart(s.now())
		from     = today.AddDate(0, 0, -reconcileLookbackDays)
		result   = &ReconcileResult{}
		failures = &reconcileFailures{}
	)
	s.backfillUnresolvedFlows(ctx, from, result, failures)

	groups, err := s.store.LoadGroups(ctx, nil)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：每日对账读取考勤组镜像失败，本轮只完成了流水回填：%v", err)
		failures.add("全部应用", fmt.Sprintf("读取考勤组镜像失败：%v", err))
		return result, s.reportReconcileFailures(ctx, failures, result)
	}
	result.Groups = len(groups)
	days := reconcileDays(from, today)
	for _, app := range groupByApp(groups) {
		s.reconcileApp(ctx, app, days, today, result, failures)
	}
	logger.Infof(ctx, "linapro-attend：每日对账完成 回填流水=%d 考勤组=%d 需打卡成员=%d 重写快照=%d 快照未变=%d "+
		"跳过=%d 过去缺记录=%d 补建=%d 刷新归属=%d 失败应用=%d", result.BackfilledFlows, result.Groups,
		result.Members, result.Rewritten, result.Unchanged, result.Skipped, result.MissingPast, result.Prebuilt,
		result.Attributed, len(failures.appIDs))
	return result, s.reportReconcileFailures(ctx, failures, result)
}

// backfillUnresolvedFlows 回填 since 之后 tenant_id=0 AND emp_id=0 的流水（design D3「兜底：每日对账前回填」）。
//
// 查询次数固定：列出未解析用户 1 次，每个应用解析 1 次（empcap 两个批量只读接口），每个解析到的人
// 1 条 UPDATE；不逐行查询。员工目录不可用（未绑定或解析报错）时跳过该应用的回填、只记日志：
// 目录恢复后的下一次对账会再扫到这些行。回填后的流水不入队，由本轮后面的 user_tasks 重拉按
// record_id 引用到它们。
func (s *serviceImpl) backfillUnresolvedFlows(
	ctx context.Context, since time.Time, result *ReconcileResult, failures *reconcileFailures,
) {
	users, err := s.flows.ListUnresolvedFlowUsers(ctx, since)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：每日对账读取未解析员工的流水失败，跳过回填：%v", err)
		failures.add("全部应用", fmt.Sprintf("读取 emp_id=0 的流水失败：%v", err))
		return
	}
	if len(users) == 0 {
		return
	}
	appIDs, byApp := groupFlowUsersByApp(users)
	for _, appID := range appIDs {
		userIDs := byApp[appID]
		emps, resolveErr := s.users(ctx, appID, userIDs)
		if resolveErr != nil {
			logger.Warningf(ctx, "linapro-attend：应用 %s 有 %d 名飞书用户的流水未解析员工，员工目录不可用，"+
				"本次跳过回填、等目录恢复后的下一次对账：%v", appID, len(userIDs), resolveErr)
			continue
		}
		var backfilled, unresolved int
		for _, userID := range userIDs {
			emp, found := emps[userID]
			if !found {
				unresolved++
				continue
			}
			affected, updateErr := s.flows.BackfillFlowEmployee(ctx, flowUser{appID: appID, larkUserID: userID}, emp, since)
			if updateErr != nil {
				logger.Errorf(ctx, "linapro-attend：应用 %s 回填 emp_id=0 的流水失败，跳过该应用其余用户：%v",
					appID, updateErr)
				failures.add(appID, fmt.Sprintf("回填 emp_id=0 的流水失败：%v", updateErr))
				break
			}
			backfilled += affected
		}
		result.BackfilledFlows += backfilled
		logger.Infof(ctx, "linapro-attend：应用 %s 回填 emp_id=0 的流水 %d 行，仍解析不到的飞书用户 %d 名",
			appID, backfilled, unresolved)
	}
}

// reconcileApp 对一个应用的各考勤组需打卡成员重拉最近 7 天 + 今天；失败只记到该应用名下。
func (s *serviceImpl) reconcileApp(
	ctx context.Context, app appGroups, days []time.Time, today time.Time,
	result *ReconcileResult, failures *reconcileFailures,
) {
	members, skippedGroups := s.appMembers(ctx, app)
	if skippedGroups > 0 {
		failures.add(app.appID, fmt.Sprintf("%d 个考勤组读取需打卡成员失败，这些组本轮未对账", skippedGroups))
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
		logger.Errorf(ctx, "linapro-attend：应用 %s 解析需打卡成员的员工身份失败，本轮跳过该应用：%v", app.appID, err)
		failures.add(app.appID, fmt.Sprintf("解析员工身份失败：%v", err))
		return
	}
	resolved, unresolved := resolveMembers(members, emps)
	result.Members += len(resolved)
	if unresolved > 0 {
		logger.Warningf(ctx, "linapro-attend：应用 %s 有 %d 名需打卡成员解析不到员工身份，本轮不对账",
			app.appID, unresolved)
	}
	for start := 0; start < len(resolved); start += batchSize {
		end := min(start+batchSize, len(resolved))
		if err = s.reconcileBatch(ctx, app.appID, days, today, resolved[start:end], emps, false, result); err != nil {
			logger.Errorf(ctx, "linapro-attend：应用 %s 对账一批 %d 人失败，跳过这批、继续下一批：%v",
				app.appID, end-start, err)
			failures.add(app.appID, err.Error())
		}
	}
}

// reconcileBatch 对一批人（≤50）重拉排班与打卡结果，刷新快照、补建今天、刷新归属。
//
// 飞书调用每批固定 2 次（排班 1 次、user_tasks 1 次，各覆盖全部考勤日），都在写库之前做完；
// 写库是「刷新排班快照」1 次、今天缺行时「按人预建」1 次、「刷新归属」1 次，各自带事务与行锁。
// 每日对账与手动重拉共用本方法：force 只有手动重拉勾选「强制按当前班次刷新快照」时为 true。
func (s *serviceImpl) reconcileBatch(
	ctx context.Context, appID string, days []time.Time, today time.Time,
	batch []member, emps map[string]Employee, force bool, result *ReconcileResult,
) error {
	userIDs := make([]string, 0, len(batch))
	for _, m := range batch {
		userIDs = append(userIDs, m.userID)
	}
	var (
		dateFrom = dayOf(days[0])
		dateTo   = dayOf(days[len(days)-1])
	)
	shifts, err := withRetry(ctx, s.retryDelay, "最近 7 天的排班", appID,
		func(ctx context.Context) ([]larkattend.UserDailyShift, error) {
			return s.lark.QueryUserDailyShifts(ctx, appID, userIDs, dateFrom, dateTo)
		})
	if err != nil {
		return gerror.Wrapf(err, "查询 %d 人 %d~%d 的排班失败", len(batch), dateFrom, dateTo)
	}
	tasks, err := withRetry(ctx, s.retryDelay, "最近 7 天的打卡结果", appID,
		func(ctx context.Context) (*larkattend.UserTaskQueryResult, error) {
			return s.lark.QueryUserTasks(ctx, appID, userIDs, dateFrom, dateTo)
		})
	if err != nil {
		return gerror.Wrapf(err, "查询 %d 人 %d~%d 的打卡结果失败", len(batch), dateFrom, dateTo)
	}

	items := planReconcile(appID, days, batch, emps, shifts, force)
	if len(items) == 0 {
		return nil
	}
	present, err := s.reconcileSnapshots(ctx, items, today, result)
	if err != nil {
		return err
	}
	var taskList []larkattend.UserTask
	if tasks != nil {
		taskList = tasks.Tasks
	}
	return s.reconcileAttribution(ctx, planReconcileAttribution(items, present, taskIndex(taskList)), result)
}

// reconcileSnapshots 刷新这批单元的班次快照并补建今天缺的记录，返回每个单元此刻有没有记录。
func (s *serviceImpl) reconcileSnapshots(
	ctx context.Context, items []reconcileItem, today time.Time, result *ReconcileResult,
) ([]bool, error) {
	inputs := make([]daily.SnapshotInput, 0, len(items))
	for _, item := range items {
		inputs = append(inputs, item.snapshot)
	}
	outcomes, err := s.daily.RefreshSnapshot(ctx, inputs)
	if err != nil {
		return nil, gerror.Wrap(err, "刷新班次快照失败")
	}
	if len(outcomes) != len(inputs) {
		return nil, gerror.Newf("刷新班次快照返回 %d 个结果，期望 %d 个", len(outcomes), len(inputs))
	}
	var (
		present      = make([]bool, len(items))
		missingToday = make([]int, 0)
	)
	for i, outcome := range outcomes {
		switch outcome {
		case daily.SnapshotMissing:
			if inputs[i].WorkDate.Equal(today) {
				missingToday = append(missingToday, i)
			} else {
				// 过去几天缺记录：查不到当时的成员身份，只更新已有记录、不新建。
				result.MissingPast++
			}
			continue
		case daily.SnapshotRewritten:
			result.Rewritten++
		case daily.SnapshotUnchanged:
			result.Unchanged++
		default:
			result.Skipped++
		}
		present[i] = true
	}
	if len(missingToday) == 0 {
		return present, nil
	}
	prebuildInputs := make([]daily.PrebuildInput, 0, len(missingToday))
	for _, i := range missingToday {
		prebuildInputs = append(prebuildInputs, daily.PrebuildInput{
			AppID:    inputs[i].AppID,
			TenantID: inputs[i].TenantID,
			EmpID:    inputs[i].EmpID,
			WorkDate: today,
			GroupID:  inputs[i].GroupID,
			ShiftID:  inputs[i].ShiftID,
		})
	}
	prebuilt, err := s.daily.Prebuild(ctx, prebuildInputs)
	if err != nil {
		return nil, gerror.Wrap(err, "补建今天缺的每日记录失败")
	}
	if len(prebuilt) != len(prebuildInputs) {
		return nil, gerror.Newf("补建今天缺的每日记录返回 %d 个结果，期望 %d 个", len(prebuilt), len(prebuildInputs))
	}
	for j, outcome := range prebuilt {
		switch outcome {
		case daily.PrebuildCreated:
			result.Prebuilt++
			present[missingToday[j]] = true
		case daily.PrebuildExists:
			// 刷新快照之后、补建之前别的入口刚建好：照常刷新归属。
			present[missingToday[j]] = true
		default:
			// 预建判定这一天不该建（默认班次 "9"、班次补不进镜像），已由预建告警，不刷新归属。
			result.Skipped++
		}
	}
	return present, nil
}

// reconcileAttribution 调「刷新归属」重写上下班卡并重算，统计写入成功的单元。
func (s *serviceImpl) reconcileAttribution(
	ctx context.Context, subjects []attribution.Subject, result *ReconcileResult,
) error {
	if len(subjects) == 0 {
		return nil
	}
	var firstErr error
	for _, err := range s.daily.RefreshAttribution(ctx, subjects) {
		switch {
		case err == nil:
			result.Attributed++
		case errors.Is(err, attribution.ErrSubjectPostponed), errors.Is(err, attribution.ErrSubjectDropped):
			// 只给有记录的单元刷新归属，不会走到补建分支；真出现时下一次对账或打卡会接住。
		case firstErr == nil:
			firstErr = err
		}
	}
	if firstErr != nil {
		return gerror.Wrap(firstErr, "刷新打卡归属失败")
	}
	return nil
}

// reportReconcileFailures 对本轮失败的应用合并发一条告警，并返回错误让宿主把这一轮记为失败。
func (s *serviceImpl) reportReconcileFailures(
	ctx context.Context, failures *reconcileFailures, result *ReconcileResult,
) error {
	if len(failures.appIDs) == 0 {
		return nil
	}
	result.FailedApps = append([]string(nil), failures.appIDs...)
	parts := make([]string, 0, len(failures.appIDs))
	for _, appID := range failures.appIDs {
		parts = append(parts, fmt.Sprintf("应用=%s：%s", appID, strings.Join(failures.reasons[appID], "；")))
	}
	detail := strings.Join(parts, "\n")
	if s.alert != nil {
		s.alert.Notify(ctx, opsalert.KindReconcileFailed, detail)
	}
	return gerror.Newf("每日对账有 %d 个应用没对完：%s", len(failures.appIDs), strings.Join(failures.appIDs, ","))
}
