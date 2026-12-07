// 本文件覆盖窗口关闭结算（任务 5.8）的编排层：扫描条件、结算前重拉的分批与失败分流、
// 加锁后二次判断、批量更新、空命中与错误传播。
//
// 扫描条件「下班打卡窗口已关闭」的 SQL 语义、以及「重拉把缺的卡补上后不再判缺卡」这类
// 端到端结果由 daily_settle_pg_test.go 连真实数据库验证；行锁语义（两个写入方并发写同一天）
// 由 daily_lock_pg_test.go 验证。
package daily

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
)

// settleTestDay 是结算用例的考勤日。
var settleTestDay = time.Date(2026, 11, 19, 0, 0, 0, 0, time.Local)

// settleTestCandidate 构造一条候选与它在库里的最新行；closed 是下班打卡窗口终点。
//
// 记录带上默认的班次 id 与考勤组：重拉时飞书返回同一个班次就不会重写快照，
// 需要验证「班次变了」的用例自己改最新行的 ShiftId。
func settleTestCandidate(id int64, empID int64, status processStatus, closed time.Time) (*entity.Daily, *entity.Daily) {
	candidate := &entity.Daily{
		Id: id, TenantId: testTenant, EmpId: empID, WorkDate: settleTestDay,
		ScheduleStatus: int(docenum.ScheduleShifted), GroupId: settleTestGroupID, ShiftId: settleTestShiftID,
		Status: int(processPending), CheckoutWindowEnd: &closed,
	}
	latest := *candidate
	latest.Status = int(status)
	return candidate, &latest
}

// 结算用例的默认考勤组与班次：重拉返回同一个班次，快照保持不变。
const (
	settleTestGroupID = "g-settle"
	settleTestShiftID = "shift-settle"
)

// settleTestShifts 为给定员工构造「排班没变」的飞书返回。
func settleTestShifts(empIDs ...int64) []larkattend.UserDailyShift {
	shifts := make([]larkattend.UserDailyShift, 0, len(empIDs))
	for _, empID := range empIDs {
		shifts = append(shifts, larkattend.UserDailyShift{
			UserID:  "u" + strconv.FormatInt(empID, 10),
			GroupID: settleTestGroupID,
			ShiftID: settleTestShiftID,
		})
	}
	return shifts
}

// TestSettleUndecidedMarksCandidates 校验一轮只有 1 次扫描 + 1 次加锁 + 1 次批量更新，
// 扫描下界就是当前时刻（窗口关闭即结算，不另给宽限）。
func TestSettleUndecidedMarksCandidates(t *testing.T) {
	var (
		now               = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		first, firstRow   = settleTestCandidate(11, 501, processPending, now.Add(-time.Hour))
		second, secondRow = settleTestCandidate(12, 502, processPending, now.Add(-time.Hour))
		store             = &fakeStore{
			settleCandidates: []*entity.Daily{first, second},
			dailies:          dailyRowsMap(firstRow, secondRow),
		}
	)
	result, err := newTestService(store, now).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("缺卡结算失败：%v", err)
	}
	if result.Scanned != 2 || result.Marked != 2 {
		t.Fatalf("应扫描并标记 2 条，实际 %+v", result)
	}
	if store.listSettleCalls != 1 || store.txCalls != 1 || store.lockCalls != 1 || store.markSettleCalls != 1 {
		t.Fatalf("一轮应 1 次扫描 + 1 个事务 + 1 次加锁 + 1 次更新，实际 扫描=%d 事务=%d 加锁=%d 更新=%d",
			store.listSettleCalls, store.txCalls, store.lockCalls, store.markSettleCalls)
	}
	if !store.settleClosedBefore.Equal(now) {
		t.Fatalf("扫描下界应为当前时刻 %v，实际 %v", now, store.settleClosedBefore)
	}
	if len(store.markedIDs) != 2 || store.markedIDs[0] != 11 || store.markedIDs[1] != 12 {
		t.Fatalf("应按候选顺序批量标记，实际 %+v", store.markedIDs)
	}
}

// TestSettleUndecidedRechecksAfterLock 校验加锁后按最新行再判断一次：
// 扫描之后已被归属 worker 写完（已完成）的行、下班窗口被排班刷新改到还没关的行，本轮都不结算。
func TestSettleUndecidedRechecksAfterLock(t *testing.T) {
	var (
		now                       = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		done, doneRow             = settleTestCandidate(21, 601, processDone, now.Add(-time.Hour))
		reopened, reopenedRow     = settleTestCandidate(22, 602, processPending, now.Add(time.Hour))
		settleable, settleableRow = settleTestCandidate(23, 603, processPending, now.Add(-time.Minute))
		store                     = &fakeStore{
			settleCandidates: []*entity.Daily{done, reopened, settleable},
			dailies:          dailyRowsMap(doneRow, reopenedRow, settleableRow),
		}
	)
	result, err := newTestService(store, now).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("缺卡结算失败：%v", err)
	}
	if result.Scanned != 3 || result.Marked != 1 {
		t.Fatalf("只应结算加锁后仍待处理且窗口已关的那 1 条，实际 %+v", result)
	}
	if len(store.markedIDs) != 1 || store.markedIDs[0] != 23 {
		t.Fatalf("只应标记 23，实际 %+v", store.markedIDs)
	}
}

// TestSettleUndecidedNoCandidates 校验没有候选时不发起事务与更新。
func TestSettleUndecidedNoCandidates(t *testing.T) {
	store := &fakeStore{}
	result, err := newTestService(store, time.Now()).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("缺卡结算失败：%v", err)
	}
	if result.Scanned != 0 || result.Marked != 0 || store.txCalls != 0 || store.markSettleCalls != 0 {
		t.Fatalf("没有候选时不应开事务、不应更新：%+v 事务=%d 更新次数=%d",
			result, store.txCalls, store.markSettleCalls)
	}
}

// TestSettleUndecidedPropagatesError 校验查询失败时返回错误，由宿主任务日志记录。
func TestSettleUndecidedPropagatesError(t *testing.T) {
	var (
		wantErr = errors.New("数据库不可用")
		store   = &fakeStore{settleErr: wantErr}
	)
	if _, err := newTestService(store, time.Now()).SettleUndecided(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("应返回查询错误，实际 %v", err)
	}
}

// fakeTaskSource 是窗口关闭结算重拉用的飞书查询替身：按应用返回预置排班与打卡结果，或预置错误。
type fakeTaskSource struct {
	// shifts / tasks 是飞书返回的排班与打卡结果。
	shifts []larkattend.UserDailyShift
	tasks  []larkattend.UserTask
	// err 非空时两次查询都返回它，用来构造限流与其他失败。
	err error

	shiftCalls int
	taskCalls  int
	shiftUsers []string
	taskUsers  []string
	taskFrom   int
	taskTo     int
}

// QueryUserDailyShifts 记录入参并返回预置排班。
func (f *fakeTaskSource) QueryUserDailyShifts(
	_ context.Context, _ string, userIDs []string, _, _ int,
) ([]larkattend.UserDailyShift, error) {
	f.shiftCalls++
	f.shiftUsers = append(f.shiftUsers, userIDs...)
	if f.err != nil {
		return nil, f.err
	}
	return f.shifts, nil
}

// QueryUserTasks 记录入参与日期区间并返回预置打卡结果。
func (f *fakeTaskSource) QueryUserTasks(
	_ context.Context, _ string, userIDs []string, dateFrom, dateTo int,
) (*larkattend.UserTaskQueryResult, error) {
	f.taskCalls++
	f.taskUsers = append(f.taskUsers, userIDs...)
	f.taskFrom, f.taskTo = dateFrom, dateTo
	if f.err != nil {
		return nil, f.err
	}
	return &larkattend.UserTaskQueryResult{Tasks: f.tasks}, nil
}

// fakeAlert 记录发出的运维告警。
type fakeAlert struct {
	kinds   []opsalert.Kind
	details []string
}

// Notify 记录一条告警。
func (f *fakeAlert) Notify(_ context.Context, kind opsalert.Kind, detail string) {
	f.kinds = append(f.kinds, kind)
	f.details = append(f.details, detail)
}

// settleTestUsers 把 EmpID 解析成 "u<emp>" 形式的飞书 user_id，模拟身份映射。
func settleTestUsers(_ context.Context, _ string, empIDs []int64) (map[int64]string, error) {
	users := make(map[int64]string, len(empIDs))
	for _, empID := range empIDs {
		users[empID] = "u" + strconv.FormatInt(empID, 10)
	}
	return users, nil
}

// settleTestService 构造带飞书替身与时钟的结算实现体；alert 为 nil 时退化为只写日志。
func settleTestService(
	store *fakeStore, now time.Time, lark taskSource, alert opsalert.Service,
) *serviceImpl {
	svc := newService(store, nil, lark, settleTestUsers, alert)
	svc.now = func() time.Time { return now }
	return svc
}

// TestSettleRepullsBeforeSettling 校验结算前先重拉：一次排班查询 + 一次 user_tasks（区间是考勤日前一天
// 到考勤日），再依次调「刷新排班快照」与「刷新归属」，最后才结算。
func TestSettleRepullsBeforeSettling(t *testing.T) {
	var (
		now               = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		first, firstRow   = settleTestCandidate(31, 701, processPending, now.Add(-time.Hour))
		second, secondRow = settleTestCandidate(32, 702, processPending, now.Add(-time.Hour))
		lark              = &fakeTaskSource{
			shifts: settleTestShifts(701, 702),
			tasks: []larkattend.UserTask{{
				UserID: "u701", Day: 20261119,
				Tasks: []larkattend.UserTaskResult{{CheckInRecordID: "in-701", CheckOutRecordID: "out-701"}},
			}},
		}
		store = &fakeStore{
			settleCandidates: []*entity.Daily{first, second},
			dailies:          dailyRowsMap(firstRow, secondRow),
		}
	)
	result, err := settleTestService(store, now, lark, nil).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算失败：%v", err)
	}
	if lark.shiftCalls != 1 || lark.taskCalls != 1 {
		t.Fatalf("同应用同考勤日应各查一次排班与 user_tasks，实际 排班=%d 打卡=%d",
			lark.shiftCalls, lark.taskCalls)
	}
	if len(lark.shiftUsers) != 2 || len(lark.taskUsers) != 2 {
		t.Fatalf("重拉应带上批内全部人的飞书 user_id，实际 排班=%v 打卡=%v", lark.shiftUsers, lark.taskUsers)
	}
	if lark.taskFrom != 20261118 || lark.taskTo != 20261119 {
		t.Fatalf("user_tasks 区间应为考勤日前一天到考勤日，实际 %d~%d", lark.taskFrom, lark.taskTo)
	}
	if store.snapshotCalls != 0 || store.attributionCalls != 1 {
		t.Fatalf("排班没变时不应重写快照，但归属要写一次，实际 快照=%d 归属=%d",
			store.snapshotCalls, store.attributionCalls)
	}
	if result.Requeried != 2 || result.Deferred != 0 {
		t.Fatalf("应重拉 2 条、无留待下一轮，实际 %+v", result)
	}
	if result.Marked != 2 || len(store.markedIDs) != 2 {
		t.Fatalf("重拉后仍没打卡的应照常结算 2 条，实际 %+v 标记=%v", result, store.markedIDs)
	}
}

// TestSettleRepullBatchesByFifty 校验重拉按每批 ≤50 人切分：60 条候选拆成 2 批，
// 每批各查一次排班与 user_tasks。
func TestSettleRepullBatchesByFifty(t *testing.T) {
	var (
		now        = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		candidates = make([]*entity.Daily, 0, 60)
		rows       = make([]*entity.Daily, 0, 60)
		empIDs     = make([]int64, 0, 60)
	)
	for i := int64(0); i < 60; i++ {
		candidate, row := settleTestCandidate(100+i, 5000+i, processPending, now.Add(-time.Hour))
		candidates = append(candidates, candidate)
		rows = append(rows, row)
		empIDs = append(empIDs, 5000+i)
	}
	var (
		lark  = &fakeTaskSource{shifts: settleTestShifts(empIDs...)}
		store = &fakeStore{settleCandidates: candidates, dailies: dailyRowsMap(rows...)}
	)
	result, err := settleTestService(store, now, lark, nil).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算失败：%v", err)
	}
	if lark.shiftCalls != 2 || lark.taskCalls != 2 {
		t.Fatalf("60 人应拆成 2 批（每批 ≤50），实际 排班=%d 打卡=%d", lark.shiftCalls, lark.taskCalls)
	}
	if result.Requeried != 60 || result.Marked != 60 {
		t.Fatalf("应重拉并结算 60 条，实际 %+v", result)
	}
}

// TestSettleDefersRateLimitedBatches 校验飞书限流（退避用尽）时这批既不重拉也不结算，
// 保持待处理留给下一轮。
func TestSettleDefersRateLimitedBatches(t *testing.T) {
	var (
		now            = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		candidate, row = settleTestCandidate(41, 801, processPending, now.Add(-time.Hour))
		alert          = &fakeAlert{}
		lark           = &fakeTaskSource{err: &larkattend.FeishuError{Action: "attendance.user_tasks.query", Code: feishuCodeRateLimited}}
		store          = &fakeStore{settleCandidates: []*entity.Daily{candidate}, dailies: dailyRowsMap(row)}
	)
	result, err := settleTestService(store, now, lark, alert).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算不应返回错误：%v", err)
	}
	if result.Deferred != 1 || result.Marked != 0 {
		t.Fatalf("限流时这一条应留到下一轮、不结算，实际 %+v", result)
	}
	if store.markSettleCalls != 0 || store.txCalls != 0 {
		t.Fatalf("限流时不应开结算事务，实际 事务=%d 更新=%d", store.txCalls, store.markSettleCalls)
	}
	if len(alert.kinds) != 0 {
		t.Fatalf("限流属于可重试失败，不应发告警，实际 %v", alert.kinds)
	}
}

// TestSettleAlertsAndSettlesOnOtherErrors 校验非限流失败：记一条告警后跳过重拉、照常结算。
func TestSettleAlertsAndSettlesOnOtherErrors(t *testing.T) {
	var (
		now            = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		candidate, row = settleTestCandidate(51, 901, processPending, now.Add(-time.Hour))
		alert          = &fakeAlert{}
		lark           = &fakeTaskSource{err: &larkattend.FeishuError{Action: "attendance.user_daily_shifts.query", Code: 20002, Msg: "参数错误"}}
		store          = &fakeStore{settleCandidates: []*entity.Daily{candidate}, dailies: dailyRowsMap(row)}
	)
	result, err := settleTestService(store, now, lark, alert).SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算不应返回错误：%v", err)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindSettleRepullFailed {
		t.Fatalf("非限流失败应发一条重拉失败告警，实际 %v", alert.kinds)
	}
	if result.Deferred != 0 || result.Marked != 1 || len(store.markedIDs) != 1 {
		t.Fatalf("应跳过重拉直接结算 1 条，实际 %+v 标记=%v", result, store.markedIDs)
	}
}

// TestSettleSkipsRepullWithoutLarkUserIDs 校验解析不到飞书 user_id 的记录不参与重拉，直接结算。
func TestSettleSkipsRepullWithoutLarkUserIDs(t *testing.T) {
	var (
		now            = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		candidate, row = settleTestCandidate(61, 1001, processPending, now.Add(-time.Hour))
		lark           = &fakeTaskSource{}
		store          = &fakeStore{settleCandidates: []*entity.Daily{candidate}, dailies: dailyRowsMap(row)}
	)
	svc := newService(store, nil, lark, func(context.Context, string, []int64) (map[int64]string, error) {
		return map[int64]string{}, nil
	}, nil)
	svc.now = func() time.Time { return now }
	result, err := svc.SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算失败：%v", err)
	}
	if lark.shiftCalls != 0 || lark.taskCalls != 0 {
		t.Fatalf("解析不到 user_id 时不应调飞书，实际 排班=%d 打卡=%d", lark.shiftCalls, lark.taskCalls)
	}
	if result.Marked != 1 {
		t.Fatalf("应照常结算 1 条，实际 %+v", result)
	}
}

// TestSettleAlertsWhenResolverFails 校验身份解析失败：告警后跳过整轮重拉、照常结算。
func TestSettleAlertsWhenResolverFails(t *testing.T) {
	var (
		now            = time.Date(2026, 11, 20, 20, 0, 0, 0, time.Local)
		candidate, row = settleTestCandidate(71, 1101, processPending, now.Add(-time.Hour))
		alert          = &fakeAlert{}
		lark           = &fakeTaskSource{}
		store          = &fakeStore{settleCandidates: []*entity.Daily{candidate}, dailies: dailyRowsMap(row)}
	)
	svc := newService(store, nil, lark, func(context.Context, string, []int64) (map[int64]string, error) {
		return nil, errors.New("员工目录不可用")
	}, alert)
	svc.now = func() time.Time { return now }
	result, err := svc.SettleUndecided(context.Background())
	if err != nil {
		t.Fatalf("窗口关闭结算失败：%v", err)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindSettleRepullFailed {
		t.Fatalf("解析失败应发一条重拉失败告警，实际 %v", alert.kinds)
	}
	if lark.shiftCalls != 0 || lark.taskCalls != 0 {
		t.Fatalf("解析失败时不应调飞书，实际 排班=%d 打卡=%d", lark.shiftCalls, lark.taskCalls)
	}
	if result.Marked != 1 {
		t.Fatalf("应照常结算 1 条，实际 %+v", result)
	}
}
