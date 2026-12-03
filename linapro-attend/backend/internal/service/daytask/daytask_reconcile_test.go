// 本文件覆盖每日对账任务（design D3「身份未解析的补救」、D22，任务 8.4 / 8.4a）的编排口径：
// 回填只按应用批量解析一次、目录不可用时跳过；8 天一次拉取、每批 ≤50 人；只补建今天；
// 刷新归属只给有记录且飞书返回了当天结果的人员 × 考勤日；某个应用失败只对该应用告警、其余照常。
package daytask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// reconcileFrom 是 testNow 对应的回看起点：今天往前 7 天（2026-11-20）。
var reconcileFrom = testToday.AddDate(0, 0, -reconcileLookbackDays)

// taskOf 构造一条 user_tasks 结果。
func taskOf(userID string, day time.Time, inRecordID string) larkattend.UserTask {
	return larkattend.UserTask{
		UserID:  userID,
		Day:     dayOf(day),
		GroupID: "7642",
		ShiftID: "1001",
		Tasks:   []larkattend.UserTaskResult{{CheckInRecordID: inRecordID}},
	}
}

// outcomesOf 返回 n 个相同的刷新快照结果。
func outcomesOf(n int, outcome daily.SnapshotOutcome) []daily.SnapshotOutcome {
	outcomes := make([]daily.SnapshotOutcome, n)
	for i := range outcomes {
		outcomes[i] = outcome
	}
	return outcomes
}

// TestReconcileFetchesEightDaysInOneRequest 校验一批人只发一次排班与一次 user_tasks 请求，
// 区间为最近 7 天 + 今天；每人每天一条刷新入参，且不强制刷新、不限窗口未关（快照不追溯由 daily 按
// 班次 id 判断，对账必须把 Force 留空）。
func TestReconcileFetchesEightDaysInOneRequest(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if len(lark.shiftCalls) != 1 || len(lark.taskCalls) != 1 {
		t.Fatalf("一批人应只各请求一次排班与打卡结果，实际 排班=%d 打卡结果=%d", len(lark.shiftCalls), len(lark.taskCalls))
	}
	for name, call := range map[string]shiftCall{"排班": lark.shiftCalls[0], "打卡结果": lark.taskCalls[0]} {
		if call.from != 20261120 || call.to != 20261127 {
			t.Fatalf("%s区间应为 20261120~20261127，实际 %d~%d", name, call.from, call.to)
		}
	}
	if len(dailySvc.snapshotInputs) != 1 || len(dailySvc.snapshotInputs[0]) != 8 {
		t.Fatalf("应为 8 个考勤日各生成一条刷新入参，实际 %+v", dailySvc.snapshotInputs)
	}
	for i, input := range dailySvc.snapshotInputs[0] {
		if want := reconcileFrom.AddDate(0, 0, i); !input.WorkDate.Equal(want) {
			t.Fatalf("第 %d 条入参考勤日应为 %s，实际 %s", i, want.Format(time.DateOnly), input.WorkDate.Format(time.DateOnly))
		}
		if input.Force || input.OnlyIfWindowOpen {
			t.Fatalf("对账不应强制刷新、也不应只刷新窗口未关的记录：%+v", input)
		}
	}
	if len(store.types) != 0 {
		t.Fatalf("对账应枚举全部考勤组，不按组类型筛选，实际 %+v", store.types)
	}
	if result.Unchanged != 8 || len(alert.kinds) != 0 {
		t.Fatalf("统计或告警不符：result=%+v alerts=%v", result, alert.kinds)
	}
}

// TestReconcileSplitsBatchesOfFifty 校验 51 名需打卡成员拆成 50 + 1 两批，每批各请求一次。
func TestReconcileSplitsBatchesOfFifty(t *testing.T) {
	var (
		userIDs = make([]string, 0, 51)
		emps    = map[string]map[string]Employee{"app-a": {}}
	)
	for i := range 51 {
		userID := fmt.Sprintf("u%02d", i)
		userIDs = append(userIDs, userID)
		emps["app-a"][userID] = Employee{EmpID: int64(100 + i), TenantID: 1}
	}
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": userIDs}}
		dailySvc = &fakeDaily{}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	if _, err := svc.Reconcile(context.Background()); err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if len(lark.shiftCalls) != 2 || len(lark.taskCalls) != 2 {
		t.Fatalf("51 人应拆成两批，实际 排班=%d 打卡结果=%d", len(lark.shiftCalls), len(lark.taskCalls))
	}
	if len(lark.shiftCalls[0].userIDs) != 50 || len(lark.shiftCalls[1].userIDs) != 1 {
		t.Fatalf("批大小应为 50 + 1，实际 %d + %d", len(lark.shiftCalls[0].userIDs), len(lark.shiftCalls[1].userIDs))
	}
	if len(lark.taskCalls[0].userIDs) != 50 || len(lark.taskCalls[1].userIDs) != 1 {
		t.Fatalf("打卡结果批大小应为 50 + 1，实际 %d + %d", len(lark.taskCalls[0].userIDs), len(lark.taskCalls[1].userIDs))
	}
}

// TestReconcilePrebuildsTodayOnly 校验 8 天都缺记录时只补建今天；过去 7 天只计数、不新建，也不刷新归属。
func TestReconcilePrebuildsTodayOnly(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{snapshotOutcomes: outcomesOf(8, daily.SnapshotMissing)}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	lark.shifts = []larkattend.UserDailyShift{shiftRow("u1", "7642", "1001", testToday)}
	for _, day := range reconcileDays(reconcileFrom, testToday) {
		lark.tasks = append(lark.tasks, taskOf("u1", day, "r-"+day.Format("0102")))
	}
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if len(dailySvc.prebuildInputs) != 1 || len(dailySvc.prebuildInputs[0]) != 1 {
		t.Fatalf("应只补建一条记录，实际 %+v", dailySvc.prebuildInputs)
	}
	if prebuilt := dailySvc.prebuildInputs[0][0]; !prebuilt.WorkDate.Equal(testToday) || prebuilt.ShiftID != "1001" {
		t.Fatalf("补建应是今天、按今天的排班，实际 %+v", prebuilt)
	}
	if result.MissingPast != 7 || result.Prebuilt != 1 {
		t.Fatalf("应记过去缺记录 7 天、补建 1 条，实际 %+v", result)
	}
	if len(dailySvc.attributionSubjects) != 1 || len(dailySvc.attributionSubjects[0]) != 1 {
		t.Fatalf("只有今天补建后有记录，刷新归属应只有 1 个入参，实际 %+v", dailySvc.attributionSubjects)
	}
	if subject := dailySvc.attributionSubjects[0][0]; subject.Marker.WorkDate != testToday.Format(pendingq.WorkDateLayout) {
		t.Fatalf("刷新归属应只针对今天，实际 %+v", subject.Marker)
	}
}

// TestReconcileSkipsPrebuildSkippedToday 校验今天补建被预建拒绝（默认班次 "9" 等）时不刷新归属。
func TestReconcileSkipsPrebuildSkippedToday(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{
			snapshotOutcomes: append(outcomesOf(7, daily.SnapshotUnchanged), daily.SnapshotMissing),
			prebuildOutcomes: []daily.PrebuildOutcome{daily.PrebuildSkipped},
		}
		emps = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	lark.tasks = []larkattend.UserTask{taskOf("u1", testToday, "r-today")}
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if result.Prebuilt != 0 || result.Skipped != 1 {
		t.Fatalf("预建拒绝应计为跳过，实际 %+v", result)
	}
	if len(dailySvc.attributionSubjects) != 0 {
		t.Fatalf("今天没建出记录、过去几天飞书没返回结果，不应刷新归属，实际 %+v", dailySvc.attributionSubjects)
	}
}

// TestReconcileAttributesOnlyDaysWithTasks 校验刷新归属只给飞书返回了结果的考勤日，每个入参只带当天那一条结果。
func TestReconcileAttributesOnlyDaysWithTasks(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 7}}}
		withTask = []time.Time{reconcileFrom, reconcileFrom.AddDate(0, 0, 3), testToday.AddDate(0, 0, -1)}
	)
	for _, day := range withTask {
		lark.tasks = append(lark.tasks, taskOf("u1", day, "r-"+day.Format("0102")))
	}
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if len(dailySvc.attributionSubjects) != 1 || len(dailySvc.attributionSubjects[0]) != len(withTask) {
		t.Fatalf("应只为 %d 个有结果的考勤日刷新归属，实际 %+v", len(withTask), dailySvc.attributionSubjects)
	}
	for i, subject := range dailySvc.attributionSubjects[0] {
		want := withTask[i]
		if subject.Marker.WorkDate != want.Format(pendingq.WorkDateLayout) {
			t.Fatalf("第 %d 个入参考勤日应为 %s，实际 %+v", i, want.Format(time.DateOnly), subject.Marker)
		}
		if subject.Marker.EmpID != 91 || subject.Marker.TenantID != 7 || subject.Marker.LarkUserID != "u1" {
			t.Fatalf("标记应带员工、租户与飞书 user_id，实际 %+v", subject.Marker)
		}
		if len(subject.Tasks) != 1 || subject.Tasks[0].Day != dayOf(want) {
			t.Fatalf("每个入参只应带当天的结果，实际 %+v", subject.Tasks)
		}
	}
	if result.Attributed != len(withTask) {
		t.Fatalf("应记刷新归属 %d 条，实际 %+v", len(withTask), result)
	}
}

// TestReconcileAppFailureAlertsOnlyThatApp 校验一个应用的成员接口一直失败时，只对该应用告警并返回错误，
// 另一个应用照常对账。
func TestReconcileAppFailureAlertsOnlyThatApp(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7642", 0), groupOf("app-b", "8800", 0),
		}}
		lark = &fakeLark{
			members:        map[string][]string{"7642": {"u1"}, "8800": {"u2"}},
			memberFailures: map[string]int{"7642": 99},
		}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{
			"app-a": {"u1": {EmpID: 91, TenantID: 1}},
			"app-b": {"u2": {EmpID: 92, TenantID: 2}},
		}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err == nil {
		t.Fatal("有应用没对完时应返回错误，让宿主把这一轮记为失败")
	}
	if len(result.FailedApps) != 1 || result.FailedApps[0] != "app-a" {
		t.Fatalf("失败应用应只有 app-a，实际 %+v", result.FailedApps)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindReconcileFailed {
		t.Fatalf("应发一条每日对账失败告警，实际 %v", alert.kinds)
	}
	if !strings.Contains(alert.details[0], "app-a") || strings.Contains(alert.details[0], "app-b") {
		t.Fatalf("告警应只点名 app-a，实际 %q", alert.details[0])
	}
	if len(dailySvc.snapshotInputs) != 1 || dailySvc.snapshotInputs[0][0].AppID != "app-b" {
		t.Fatalf("app-b 应照常对账，实际 %+v", dailySvc.snapshotInputs)
	}
}

// TestReconcileWriteFailureDoesNotStopOtherApps 校验写库失败（如等行锁超时）只跳过这一批：告警并返回错误，
// 其余应用照常对账。
func TestReconcileWriteFailureDoesNotStopOtherApps(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7642", 0), groupOf("app-b", "8800", 0),
		}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}, "8800": {"u2"}}}
		dailySvc = &fakeDaily{snapshotErr: errors.New("等待每日考勤记录行锁超过 5s")}
		emps     = map[string]map[string]Employee{
			"app-a": {"u1": {EmpID: 91, TenantID: 1}},
			"app-b": {"u2": {EmpID: 92, TenantID: 2}},
		}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Reconcile(context.Background())
	if err == nil {
		t.Fatal("写库失败时应返回错误")
	}
	if len(dailySvc.snapshotInputs) != 2 {
		t.Fatalf("app-a 写库失败后 app-b 仍应对账，实际 %d 次刷新", len(dailySvc.snapshotInputs))
	}
	if len(result.FailedApps) != 2 || len(alert.kinds) != 1 {
		t.Fatalf("两个应用都失败时应合并成一条告警，实际 失败应用=%v 告警=%v", result.FailedApps, alert.kinds)
	}
}

// TestReconcileBackfillResolvesOncePerApp 校验回填按应用批量解析一次（无 N+1）、只回填解析到的人、
// 回看起点是今天往前 7 天。
func TestReconcileBackfillResolvesOncePerApp(t *testing.T) {
	var (
		flows = &fakeFlowStore{
			users:    []flowUser{{"app-a", "u1"}, {"app-a", "u2"}, {"app-a", "u3"}, {"app-b", "u9"}},
			affected: 2,
		}
		resolveCalls []string
	)
	svc, alert := testService(t, &fakeGroupStore{}, &fakeLark{}, &fakeShiftSync{}, nil, nil)
	svc.flows = flows
	svc.users = func(_ context.Context, appID string, userIDs []string) (map[string]Employee, error) {
		resolveCalls = append(resolveCalls, appID+":"+strings.Join(userIDs, ","))
		resolved := map[string]Employee{}
		for _, userID := range userIDs {
			if userID != "u2" {
				resolved[userID] = Employee{EmpID: 500, TenantID: 3}
			}
		}
		return resolved, nil
	}
	result, err := svc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}
	if flows.lists != 1 || !flows.sinces[0].Equal(reconcileFrom) {
		t.Fatalf("应只查一次未解析流水、起点为 %s，实际 次数=%d 起点=%v", reconcileFrom.Format(time.DateOnly), flows.lists, flows.sinces)
	}
	if want := []string{"app-a:u1,u2,u3", "app-b:u9"}; strings.Join(resolveCalls, "|") != strings.Join(want, "|") {
		t.Fatalf("每个应用应只批量解析一次，期望 %v，实际 %v", want, resolveCalls)
	}
	if len(flows.backfills) != 3 {
		t.Fatalf("应只回填解析到的 3 人，实际 %+v", flows.backfills)
	}
	for _, call := range flows.backfills {
		if call.user.larkUserID == "u2" || call.emp.EmpID != 500 || !call.since.Equal(reconcileFrom) {
			t.Fatalf("回填入参不符：%+v", call)
		}
	}
	if result.BackfilledFlows != 6 || len(alert.kinds) != 0 {
		t.Fatalf("应累计回填 6 行且不告警，实际 %+v 告警=%v", result, alert.kinds)
	}
}

// TestReconcileBackfillSkipsWhenDirectoryUnavailable 校验员工目录不可用时跳过该应用的回填（不发 UPDATE，
// 即使解析接口同时带回了部分结果也不用），另一个应用照常回填，对账其余步骤照常。
func TestReconcileBackfillSkipsWhenDirectoryUnavailable(t *testing.T) {
	var (
		flows    = &fakeFlowStore{users: []flowUser{{"app-a", "u1"}, {"app-b", "u9"}}, affected: 1}
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)
	svc.flows = flows
	svc.users = func(_ context.Context, appID string, _ []string) (map[string]Employee, error) {
		if appID == "app-b" {
			return map[string]Employee{"u9": {EmpID: 900, TenantID: 9}}, nil
		}
		// 出错时带回的结果不可信，调用方必须整体跳过。
		return map[string]Employee{"u1": {EmpID: 91, TenantID: 1}},
			errors.New("linapro-attend：员工服务未绑定，无法把飞书 user_id 解析为员工")
	}
	result, err := svc.Reconcile(context.Background())
	if len(flows.backfills) != 1 || flows.backfills[0].user.appID != "app-b" || result.BackfilledFlows != 1 {
		t.Fatalf("目录不可用的 app-a 不应回填、app-b 应照常回填，实际 %+v", flows.backfills)
	}
	if !store.queried {
		t.Fatal("跳过回填后仍应继续对账")
	}
	// 目录不可用时成员身份也解析不了，该应用记为没对完（与回填跳过无关）。
	if err == nil || len(result.FailedApps) != 1 {
		t.Fatalf("成员身份解析失败应记该应用没对完，实际 err=%v 失败应用=%v", err, result.FailedApps)
	}
}

// TestReconcileBackfillUpdateFailureAlerts 校验回填 UPDATE 失败时记该应用没对完，后面的对账照常。
func TestReconcileBackfillUpdateFailureAlerts(t *testing.T) {
	var (
		flows    = &fakeFlowStore{users: []flowUser{{"app-a", "u1"}}, backfillErr: errors.New("数据库不可用")}
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	svc.flows = flows
	result, err := svc.Reconcile(context.Background())
	if err == nil || len(result.FailedApps) != 1 || len(alert.kinds) != 1 {
		t.Fatalf("回填失败应告警并返回错误，实际 err=%v 失败应用=%v 告警=%v", err, result.FailedApps, alert.kinds)
	}
	if len(dailySvc.snapshotInputs) != 1 {
		t.Fatalf("回填失败不应影响后面的对账，实际 %d 次刷新", len(dailySvc.snapshotInputs))
	}
}
