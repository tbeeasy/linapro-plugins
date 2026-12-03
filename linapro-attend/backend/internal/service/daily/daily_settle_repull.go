// 本文件实现窗口关闭结算的重拉前置步骤（任务 5.8，design D22「窗口关闭结算的口径」第 2、3、5 条）：
// 结算之前先把这批候选的排班与 user_tasks 从飞书重拉一遍，用最新的班次快照与打卡归属覆盖本地，
// 再交给结算步骤收尾。
//
// 为什么要重拉：窗口关闭本身不产生打卡事件，归属 worker 失败过的卡、HR 当天改过的排班都不会
// 自己进到本地；不重拉就会「先记缺卡、再改回来」。
//
// 与四个共用函数的关系：这里只负责取数、分批与分流失败，不自己写每日记录——重写排班快照调
// 「刷新排班快照」（RefreshSnapshot），重写上下班卡调「刷新归属」（RefreshAttribution），
// 由它们各自的事务与行锁保证并发正确（design D22「行锁」「谁可以改哪些列」）。
// 飞书调用与身份解析全部在行锁事务之外先做完。
//
// 分批：按（应用, 考勤日）分组，组内每批 ≤50 人（与归属 worker、每日对账同一口径），
// 一批对应一次 user_daily_shifts 与一次 user_tasks。不同考勤日不混进同一批，因为一次调用
// 只能带一个日期区间。
//
// 失败口径（2026-11-26 用户确认）：
//   - SDK 退避用尽仍是限流 / 服务繁忙 / 内部错误（都是瞬时故障）→ 这一批本轮既不重拉也不结算，
//     保持待处理、下一轮再试；
//   - 其他错误 → 告警并跳过这批的重拉，直接结算（判错的结果由每日对账纠正）。
package daily

import (
	"context"
	"errors"
	"fmt"
	"time"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// settleBatchSize 是重拉时一批的人数上限（design D22「批大小固定为 50 人」）。
const settleBatchSize = 50

// 飞书的瞬时故障码，取值与 larkattend 内部退避重试的三个可重试码一致。
//
// 走到这里说明客户端已经按 2/4/8 秒退避重试过并全部失败，飞书侧仍在限流或抖动；
// 与服务繁忙、内部错误同等处理：这批留到下一轮，不按「重拉失败就照常结算」处理。
const (
	feishuCodeRateLimited    = 99991400
	feishuCodeServiceTooBusy = 99991401
	feishuCodeInternalError  = 999999
)

// settleRepull 是一轮重拉的结果。
type settleRepull struct {
	// deferred 是本轮因飞书瞬时故障没能重拉的记录键：本轮不结算，保持待处理留给下一轮。
	deferred map[dailyKey]struct{}
	// requeried 是实际重拉过的记录数（有飞书 user_id、且所处批次取数成功的记录）。
	requeried int
}

// deferRow 把一条记录标记为本轮不结算。
func (r *settleRepull) deferRow(key dailyKey) {
	if r.deferred == nil {
		r.deferred = make(map[dailyKey]struct{})
	}
	r.deferred[key] = struct{}{}
}

// isDeferred 报告该记录本轮是否因瞬时故障被留到下一轮。
func (r *settleRepull) isDeferred(key dailyKey) bool {
	if r == nil || r.deferred == nil {
		return false
	}
	_, ok := r.deferred[key]
	return ok
}

// settleBatch 是一次飞书重拉的批次：同一应用、同一考勤日的一组记录（≤50 条）。
type settleBatch struct {
	// appID 是飞书应用 app_id，决定用哪份凭据、哪个班次镜像。
	appID string
	// workDate 是考勤日（本地时区当天 0 点），决定 user_tasks 与排班的日期区间。
	workDate time.Time
	// rows 是这一批的每日记录，条数不超过 settleBatchSize。
	rows []*entity.Daily
}

// repullForSettle 在结算前重拉一批候选的排班与打卡归属，返回本轮需要留到下一轮的记录。
//
// 任何取数或写入失败都只影响对应的批次：不会让整轮结算失败，也不会让整批记录停在待处理
// （限流那一类除外）。未装配飞书能力时直接返回空结果，由调用方照常结算。
func (s *serviceImpl) repullForSettle(ctx context.Context, candidates []*entity.Daily) *settleRepull {
	out := &settleRepull{deferred: make(map[dailyKey]struct{})}
	if s.lark == nil || s.users == nil {
		// 没装配飞书能力（裁剪部署或测试替身）：跳过重拉，直接结算。
		return out
	}
	users, err := s.resolveSettleLarkUserIDs(ctx, candidates)
	if err != nil {
		s.alertRepullFailed(ctx, "-", "-", len(candidates), err)
		return out
	}
	for _, batch := range groupSettleBatches(candidates) {
		s.repullSettleBatch(ctx, batch, users, out)
	}
	return out
}

// resolveSettleLarkUserIDs 按应用把候选记录的员工解析为飞书 user_id，每个应用只解析一次。
//
// 每日记录只带内部 EmpID，而 user_tasks 与排班查询都要飞书 user_id；解析不了的人（不在该企业、
// 目录里没有 user_id、工号碰撞）不参与重拉，直接进入结算。
func (s *serviceImpl) resolveSettleLarkUserIDs(
	ctx context.Context, candidates []*entity.Daily,
) (map[string]map[int64]string, error) {
	var (
		appIDs = make([]string, 0, 2)
		byApp  = make(map[string][]int64, 2)
	)
	for _, row := range candidates {
		if _, seen := byApp[row.AppId]; !seen {
			appIDs = append(appIDs, row.AppId)
		}
		byApp[row.AppId] = append(byApp[row.AppId], row.EmpId)
	}
	resolved := make(map[string]map[int64]string, len(appIDs))
	for _, appID := range appIDs {
		users, err := s.users(ctx, appID, byApp[appID])
		if err != nil {
			return nil, err
		}
		resolved[appID] = users
	}
	return resolved, nil
}

// groupSettleBatches 把候选记录按（应用, 考勤日）分组，组内按 settleBatchSize 切批。
//
// 分组顺序按候选记录的首次出现顺序，便于日志与测试复现；组内顺序沿用候选顺序（已按 id 升序）。
func groupSettleBatches(candidates []*entity.Daily) []settleBatch {
	type batchKey struct {
		appID    string
		workDate string
	}
	var (
		index   = make(map[batchKey]int, len(candidates))
		grouped = make([]settleBatch, 0, len(candidates))
	)
	for _, row := range candidates {
		day := dayStart(row.WorkDate)
		key := batchKey{appID: row.AppId, workDate: day.Format(dateLayout)}
		at, found := index[key]
		if !found {
			grouped = append(grouped, settleBatch{appID: row.AppId, workDate: day})
			at = len(grouped) - 1
			index[key] = at
		}
		grouped[at].rows = append(grouped[at].rows, row)
	}
	batches := make([]settleBatch, 0, len(grouped))
	for _, one := range grouped {
		for start := 0; start < len(one.rows); start += settleBatchSize {
			end := min(start+settleBatchSize, len(one.rows))
			batches = append(batches, settleBatch{
				appID:    one.appID,
				workDate: one.workDate,
				rows:     one.rows[start:end],
			})
		}
	}
	return batches
}

// repullSettleBatch 重拉一批：查排班与 user_tasks，再依次调「刷新排班快照」与「刷新归属」。
func (s *serviceImpl) repullSettleBatch(
	ctx context.Context, batch settleBatch, users map[string]map[int64]string, out *settleRepull,
) {
	var (
		resolved = users[batch.appID]
		rows     = make([]*entity.Daily, 0, len(batch.rows))
		userIDs  = make([]string, 0, len(batch.rows))
		seen     = make(map[string]struct{}, len(batch.rows))
	)
	for _, row := range batch.rows {
		userID := resolved[row.EmpId]
		if userID == "" {
			continue
		}
		rows = append(rows, row)
		if _, dup := seen[userID]; dup {
			continue
		}
		seen[userID] = struct{}{}
		userIDs = append(userIDs, userID)
	}
	if len(userIDs) == 0 {
		logger.Debugf(ctx, "linapro-attend：窗口关闭结算重拉跳过一批，批内 %d 条都解析不到飞书 user_id（app_id=%s 考勤日=%s）",
			len(batch.rows), batch.appID, batch.workDate.Format(dateLayout))
		return
	}

	var (
		from, to = taskDayOf(batch.workDate.AddDate(0, 0, -1)), taskDayOf(batch.workDate)
	)
	shifts, err := s.lark.QueryUserDailyShifts(ctx, batch.appID, userIDs, to, to)
	if err != nil {
		s.handleRepullFailure(ctx, batch, err, out)
		return
	}
	tasks, err := s.lark.QueryUserTasks(ctx, batch.appID, userIDs, from, to)
	if err != nil {
		s.handleRepullFailure(ctx, batch, err, out)
		return
	}

	inputs, subjects := planSettleRepull(batch, rows, resolved, shifts, tasksOf(tasks))
	if _, err = s.RefreshSnapshot(ctx, inputs); err != nil {
		logger.Warningf(ctx, "linapro-attend：窗口关闭结算重写班次快照失败，本批照常结算（app_id=%s 考勤日=%s 人数=%d）：%v",
			batch.appID, batch.workDate.Format(dateLayout), len(inputs), err)
		return
	}
	for at, subjectErr := range s.RefreshAttribution(ctx, subjects) {
		if subjectErr != nil {
			logger.Warningf(ctx, "linapro-attend：窗口关闭结算重写打卡归属失败，本行照常结算"+
				"（app_id=%s emp_id=%d 考勤日=%s）：%v",
				batch.appID, subjects[at].Marker.EmpID, batch.workDate.Format(dateLayout), subjectErr)
		}
	}
	out.requeried += len(rows)
	logger.Debugf(ctx, "linapro-attend：窗口关闭结算重拉一批完成 app_id=%s 考勤日=%s 人数=%d",
		batch.appID, batch.workDate.Format(dateLayout), len(rows))
}

// planSettleRepull 把飞书返回的排班与 user_tasks 装配成两个共用函数的入参。
//
// 排班查不到该人的行时按「未排班」处理（与排班刷新同一口径）：排班制没排班的日子不返回行，
// 固定班制每天都有行。班次变了的那一行会在「刷新排班快照」里重写快照并重算，新窗口还没关时
// 结算步骤会按新窗口把它留在待处理。
func planSettleRepull(
	batch settleBatch,
	rows []*entity.Daily,
	resolved map[int64]string,
	shifts []larkattend.UserDailyShift,
	tasks []larkattend.UserTask,
) ([]SnapshotInput, []attribution.Subject) {
	var (
		shiftByUser = make(map[string]larkattend.UserDailyShift, len(shifts))
		tasksByUser = make(map[string][]larkattend.UserTask, len(tasks))
		inputs      = make([]SnapshotInput, 0, len(rows))
		subjects    = make([]attribution.Subject, 0, len(rows))
	)
	for _, shift := range shifts {
		if _, dup := shiftByUser[shift.UserID]; dup {
			continue
		}
		shiftByUser[shift.UserID] = shift
	}
	for _, task := range tasks {
		tasksByUser[task.UserID] = append(tasksByUser[task.UserID], task)
	}
	for _, row := range rows {
		var (
			userID  = resolved[row.EmpId]
			groupID = row.GroupId
			shiftID = noShiftID
		)
		if shift, found := shiftByUser[userID]; found {
			groupID, shiftID = shift.GroupID, shift.ShiftID
		}
		inputs = append(inputs, SnapshotInput{
			AppID:    batch.appID,
			TenantID: row.TenantId,
			EmpID:    row.EmpId,
			WorkDate: batch.workDate,
			GroupID:  groupID,
			ShiftID:  shiftID,
		})
		subjects = append(subjects, attribution.Subject{
			Marker: pendingq.Marker{
				AppID:      batch.appID,
				TenantID:   row.TenantId,
				EmpID:      row.EmpId,
				LarkUserID: userID,
				WorkDate:   batch.workDate.Format(pendingq.WorkDateLayout),
			},
			Tasks: tasksByUser[userID],
		})
	}
	return inputs, subjects
}

// handleRepullFailure 按失败类型分流：瞬时故障留到下一轮，其他错误告警后跳过重拉直接结算。
func (s *serviceImpl) handleRepullFailure(
	ctx context.Context, batch settleBatch, err error, out *settleRepull,
) {
	var (
		appID = batch.appID
		day   = batch.workDate.Format(dateLayout)
	)
	if isTransientLarkError(err) {
		logger.Warningf(ctx, "linapro-attend：窗口关闭结算重拉遇到飞书限流，本批 %d 条保持待处理、下一轮再试"+
			"（app_id=%s 考勤日=%s）：%v", len(batch.rows), appID, day, err)
		for _, row := range batch.rows {
			out.deferRow(dailyKey{
				tenantID: row.TenantId,
				empID:    row.EmpId,
				workDate: row.WorkDate.Format(dateLayout),
			})
		}
		return
	}
	s.alertRepullFailed(ctx, appID, day, len(batch.rows), err)
}

// alertRepullFailed 记录一条重拉失败的告警，本轮跳过重拉、照常结算。
//
// 告警走插件统一的运维告警出口（未装配时只写 WARN 日志），判错的结果由每日对账纠正。
func (s *serviceImpl) alertRepullFailed(ctx context.Context, appID, day string, count int, cause error) {
	logger.Warningf(ctx, "linapro-attend：窗口关闭结算重拉失败，跳过重拉直接结算（app_id=%s 考勤日=%s 人数=%d）：%v",
		appID, day, count, cause)
	if s.alert == nil {
		return
	}
	s.alert.Notify(ctx, opsalert.KindSettleRepullFailed,
		fmt.Sprintf("app_id=%s 考勤日=%s 人数=%d 原因=%v", appID, day, count, cause))
}

// isTransientLarkError 报告错误是否为飞书瞬时故障（限流、服务繁忙、内部错误）退避用尽后的结果。
func isTransientLarkError(err error) bool {
	var feishu *larkattend.FeishuError
	if !errors.As(err, &feishu) {
		return false
	}
	switch feishu.Code {
	case feishuCodeRateLimited, feishuCodeServiceTooBusy, feishuCodeInternalError:
		return true
	default:
		return false
	}
}

// taskDayOf 把考勤日转成 user_tasks / 排班接口要求的 yyyyMMdd 整数。
func taskDayOf(day time.Time) int {
	return day.Year()*10000 + int(day.Month())*100 + day.Day()
}

// tasksOf 取打卡结果里的考勤日列表；飞书没返回任何结果时为空切片。
func tasksOf(result *larkattend.UserTaskQueryResult) []larkattend.UserTask {
	if result == nil {
		return nil
	}
	return result.Tasks
}
