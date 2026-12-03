// 本文件覆盖考勤日预建任务（design D22 ①，任务 8.4b）：三种排班状态照建、已有记录不覆盖、
// 不在组与无需打卡的成员不建、接口失败按固定间隔重试后告警并跳过、镜像同步失败继续用现有镜像。
package daytask

import (
	"context"
	"errors"
	"testing"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// TestPrebuildCreatesRowsForThreeScheduleStates 校验预建把有班次、休息日、未排班三种排班原样交给 daily，
// 并且按需打卡类型枚举成员、按当天日期查排班。
func TestPrebuildCreatesRowsForThreeScheduleStates(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1", "u2", "u3"}}}
		sync     = &fakeShiftSync{}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {
			"u1": {EmpID: 11, TenantID: 1},
			"u2": {EmpID: 12, TenantID: 1},
			"u3": {EmpID: 13, TenantID: 1},
		}}
	)
	lark.shifts = []larkattend.UserDailyShift{
		shiftRow("u1", "7647", "1001", testToday),
		shiftRow("u2", "7647", "0", testToday),
	}
	svc, alert := testService(t, store, lark, sync, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if result.Groups != 1 || result.Members != 3 || result.Created != 3 {
		t.Fatalf("统计不符，实际 %+v", result)
	}
	if sync.runs != 1 {
		t.Fatalf("预建前应先同步一次镜像，实际 %d 次", sync.runs)
	}
	if len(lark.memberCalls) != 1 || lark.memberCalls[0].clockType != larkattend.MemberClockTypeNeedPunch {
		t.Fatalf("应按需打卡类型枚举考勤组成员，实际 %+v", lark.memberCalls)
	}
	if len(lark.shiftCalls) != 1 {
		t.Fatalf("应查一次当天排班，实际 %d 次", len(lark.shiftCalls))
	}
	if call := lark.shiftCalls[0]; call.from != 20261127 || call.to != 20261127 {
		t.Fatalf("排班日期应为当天 20261127，实际 %d~%d", call.from, call.to)
	}
	if len(dailySvc.prebuildInputs) != 1 || len(dailySvc.prebuildInputs[0]) != 3 {
		t.Fatalf("应一次预建三个人，实际 %+v", dailySvc.prebuildInputs)
	}
	want := map[int64]string{11: "1001", 12: "0", 13: ""}
	for _, input := range dailySvc.prebuildInputs[0] {
		if shiftID, found := want[input.EmpID]; !found || input.ShiftID != shiftID {
			t.Fatalf("员工 %d 的排班应为 %q，实际 %q", input.EmpID, shiftID, input.ShiftID)
		}
		if input.GroupID != "7647" || !input.WorkDate.Equal(testToday) || input.AppID != "app-a" {
			t.Fatalf("预建入参不符：%+v", input)
		}
	}
	if len(alert.kinds) != 0 {
		t.Fatalf("正常预建不应告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildNeverOverwritesExistingRow 校验预建只调「按人预建」，不调用任何改写快照的入口。
//
// 「已有记录不动」由 daily 的 INSERT ... ON CONFLICT DO NOTHING 保证；本组件只负责不绕过它
// （预建结果里已存在的行照常计数，不另行修补）。
func TestPrebuildNeverOverwritesExistingRow(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1", "u2"}}}
		dailySvc = &fakeDaily{prebuildOutcomes: []daily.PrebuildOutcome{daily.PrebuildExists, daily.PrebuildCreated}}
		emps     = map[string]map[string]Employee{"app-a": {
			"u1": {EmpID: 21, TenantID: 1},
			"u2": {EmpID: 22, TenantID: 1},
		}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if result.Existing != 1 || result.Created != 1 {
		t.Fatalf("已有记录应计为已存在，实际 %+v", result)
	}
	if len(dailySvc.snapshotInputs) != 0 {
		t.Fatalf("预建不应调用刷新快照，实际 %d 次", len(dailySvc.snapshotInputs))
	}
}

// TestPrebuildSkipsMembersNotInGroupOrNotNeedPunch 校验只为需打卡成员建记录：list_user 没返回的人
// （不在考勤组、无需打卡）不会出现在预建入参里。
func TestPrebuildSkipsMembersNotInGroupOrNotNeedPunch(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7647", 0),
			groupOf("app-a", "7648", 0),
		}}
		// 两个组各只有一名需打卡成员；无需打卡的 u3 与不在任何组的 u4 不会被返回。
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}, "7648": {"u2"}}}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {
			"u1": {EmpID: 31, TenantID: 1},
			"u2": {EmpID: 32, TenantID: 1},
			"u3": {EmpID: 33, TenantID: 1},
			"u4": {EmpID: 34, TenantID: 1},
		}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if result.Members != 2 {
		t.Fatalf("只需打卡的两名成员入参，实际 %d 人", result.Members)
	}
	if len(dailySvc.prebuildInputs[0]) != 2 {
		t.Fatalf("应只建两条记录，实际 %+v", dailySvc.prebuildInputs[0])
	}
	for _, input := range dailySvc.prebuildInputs[0] {
		if input.EmpID == 33 || input.EmpID == 34 {
			t.Fatalf("无需打卡或不在组的人不应建记录：%+v", input)
		}
	}
}

// TestPrebuildRetriesFailedInterface 校验单个接口失败按固定间隔重试，重试成功则照常预建、不告警。
func TestPrebuildRetriesFailedInterface(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark  = &fakeLark{
			members:        map[string][]string{"7647": {"u1"}},
			memberFailures: map[string]int{"7647": 2},
		}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 41, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("重试成功后预建不应失败：%v", err)
	}
	if len(lark.memberCalls) != 3 {
		t.Fatalf("首次失败后应重试两次，共调用 3 次，实际 %d 次", len(lark.memberCalls))
	}
	if result.Created != 1 {
		t.Fatalf("重试成功后应照常建记录，实际 %+v", result)
	}
	if len(alert.kinds) != 0 {
		t.Fatalf("重试成功后不应告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildAlertsAndSkipsWhenRetriesExhausted 校验接口重试用尽后告警并跳过该部分，其余部分照常。
func TestPrebuildAlertsAndSkipsWhenRetriesExhausted(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7647", 0),
			groupOf("app-a", "7648", 0),
		}}
		lark = &fakeLark{
			members:        map[string][]string{"7647": {}, "7648": {"u2"}},
			memberFailures: map[string]int{"7647": 99},
		}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u2": {EmpID: 52, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("单个组失败不应让任务失败：%v", err)
	}
	failedCalls := 0
	for _, call := range lark.memberCalls {
		if call.groupID == "7647" {
			failedCalls++
		}
	}
	if failedCalls != 1+retryTimes {
		t.Fatalf("失败的组应重试 %d 次，共 %d 次调用，实际 %d 次",
			retryTimes, 1+retryTimes, failedCalls)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("重试用尽应发一条预建跳过告警，实际 %+v", alert.kinds)
	}
	if result.Created != 1 {
		t.Fatalf("另一个组应照常预建，实际 %+v", result)
	}
}

// TestPrebuildAlertsWhenScheduleQueryFails 校验排班查询重试用尽时告警并跳过这一批，不预建。
func TestPrebuildAlertsWhenScheduleQueryFails(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}}, shiftFailures: retryTimes + 1}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 61, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	if _, err := svc.Prebuild(context.Background()); err != nil {
		t.Fatalf("排班接口失败不应让任务失败：%v", err)
	}
	if len(lark.shiftCalls) != 1+retryTimes {
		t.Fatalf("排班接口应重试 %d 次，共 %d 次调用，实际 %d 次",
			retryTimes, 1+retryTimes, len(lark.shiftCalls))
	}
	if len(dailySvc.prebuildInputs) != 0 {
		t.Fatalf("取不到排班时不应预建，实际 %+v", dailySvc.prebuildInputs)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("排班接口重试用尽应告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildContinuesWithMirrorWhenSyncFails 校验镜像同步失败时告警、但仍用现有镜像继续预建。
func TestPrebuildContinuesWithMirrorWhenSyncFails(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}}}
		sync     = &fakeShiftSync{runErr: errors.New("飞书不可用")}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 71, TenantID: 1}}}
	)
	svc, alert := testService(t, store, lark, sync, dailySvc, emps)
	result, err := svc.Prebuild(context.Background())
	if err != nil {
		t.Fatalf("镜像同步失败不应让任务失败：%v", err)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("镜像同步失败应告警，实际 %+v", alert.kinds)
	}
	if result.Created != 1 {
		t.Fatalf("应继续用现有镜像预建，实际 %+v", result)
	}
}

// TestPrebuildReturnsErrorWhenWriteFails 校验数据库写入失败让任务失败（由宿主记为任务失败）。
func TestPrebuildReturnsErrorWhenWriteFails(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}}}
		dailySvc = &fakeDaily{prebuildErr: errors.New("数据库不可用")}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 81, TenantID: 1}}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	if _, err := svc.Prebuild(context.Background()); err == nil {
		t.Fatal("写库失败时预建应返回错误")
	}
}
