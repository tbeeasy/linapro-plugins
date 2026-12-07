// 本文件覆盖排班刷新任务（design D22 时间表，任务 8.4c）：只处理排班制考勤组、查今天与昨天、
// 只刷新下班窗口未关的记录（由 daily 判断）、当天缺记录时补预建、任何失败只记日志不返回错误。
package daytask

import (
	"context"
	"errors"
	"testing"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// TestRefreshOnlyProcessesScheduledGroups 校验排班刷新只向镜像要排班制（group_type=2）考勤组。
func TestRefreshOnlyProcessesScheduledGroups(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{}
		emps     = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.RefreshShifts(context.Background())
	if err != nil {
		t.Fatalf("排班刷新不应返回错误：%v", err)
	}
	if !store.queried || len(store.types) != 1 || store.types[0] != int(docenum.GroupTypeScheduled) {
		t.Fatalf("应只查排班制考勤组，实际 %+v", store.types)
	}
	if result.Groups != 1 || result.Members != 1 {
		t.Fatalf("统计不符，实际 %+v", result)
	}
}

// TestRefreshBuildsYesterdayAndTodayInputs 校验一次请求覆盖昨天与今天两天，两个考勤日各生成一条
// 刷新入参，且都带「只刷新下班窗口未关的记录」约束。
func TestRefreshBuildsYesterdayAndTodayInputs(t *testing.T) {
	var (
		yesterday = testToday.AddDate(0, 0, -1)
		store     = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}}
		lark      = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc  = &fakeDaily{}
		emps      = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	lark.shifts = []larkattend.UserDailyShift{
		shiftRow("u1", "7642", "1001", yesterday),
		shiftRow("u1", "7642", "1002", testToday),
	}
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	if _, err := svc.RefreshShifts(context.Background()); err != nil {
		t.Fatalf("排班刷新不应返回错误：%v", err)
	}
	if len(lark.shiftCalls) != 1 {
		t.Fatalf("应一次请求覆盖两天，实际 %d 次", len(lark.shiftCalls))
	}
	if call := lark.shiftCalls[0]; call.from != 20261126 || call.to != 20261127 {
		t.Fatalf("排班日期应为昨天~今天 20261126~20261127，实际 %d~%d", call.from, call.to)
	}
	if len(dailySvc.snapshotInputs) != 1 || len(dailySvc.snapshotInputs[0]) != 2 {
		t.Fatalf("应为两个考勤日各生成一条入参，实际 %+v", dailySvc.snapshotInputs)
	}
	for i, want := range []struct {
		day     int
		shiftID string
	}{{20261126, "1001"}, {20261127, "1002"}} {
		input := dailySvc.snapshotInputs[0][i]
		if input.WorkDate.Day() != want.day%100 || input.ShiftID != want.shiftID {
			t.Fatalf("第 %d 条入参不符：%+v", i, input)
		}
		if !input.OnlyIfWindowOpen {
			t.Fatalf("排班刷新应只刷新下班窗口未关的记录：%+v", input)
		}
	}
	if len(dailySvc.prebuildInputs) != 0 {
		t.Fatalf("两天都有记录时不应补建，实际 %+v", dailySvc.prebuildInputs)
	}
}

// TestRefreshPrebuildsMissingTodayOnly 校验当天缺记录时补预建，昨天缺行只跳过、不新建。
func TestRefreshPrebuildsMissingTodayOnly(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{snapshotOutcomes: []daily.SnapshotOutcome{
			daily.SnapshotMissing, daily.SnapshotMissing,
		}}
		emps = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	lark.shifts = []larkattend.UserDailyShift{shiftRow("u1", "7642", "1002", testToday)}
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.RefreshShifts(context.Background())
	if err != nil {
		t.Fatalf("排班刷新不应返回错误：%v", err)
	}
	if result.Missing != 2 {
		t.Fatalf("应记两个考勤日缺记录，实际 %+v", result)
	}
	if result.Skipped != 0 {
		t.Fatalf("缺记录不应计为跳过，实际 %+v", result)
	}
	if len(dailySvc.prebuildInputs) != 1 || len(dailySvc.prebuildInputs[0]) != 1 {
		t.Fatalf("应只补建当天一条记录，实际 %+v", dailySvc.prebuildInputs)
	}
	prebuilt := dailySvc.prebuildInputs[0][0]
	if !prebuilt.WorkDate.Equal(testToday) || prebuilt.ShiftID != "1002" {
		t.Fatalf("补建应按当天的排班，实际 %+v", prebuilt)
	}
	if result.Prebuilt != 1 {
		t.Fatalf("应记补建 1 条，实际 %+v", result)
	}
}

// TestRefreshCountsOutcomes 校验班次没变、窗口已关与已重写三类结果各自计数，不把未变的算成写入。
func TestRefreshCountsOutcomes(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}}
		lark     = &fakeLark{members: map[string][]string{"7642": {"u1"}}}
		dailySvc = &fakeDaily{snapshotOutcomes: []daily.SnapshotOutcome{
			daily.SnapshotWindowClosed, daily.SnapshotRewritten,
		}}
		emps = map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, emps)
	result, err := svc.RefreshShifts(context.Background())
	if err != nil {
		t.Fatalf("排班刷新不应返回错误：%v", err)
	}
	if result.WindowClosed != 1 || result.Rewritten != 1 || result.Skipped != 0 || result.Unchanged != 0 {
		t.Fatalf("结果计数不符，实际 %+v", result)
	}
}

// TestRefreshNeverReturnsError 校验镜像读取、成员枚举、排班查询、写回任一步失败都只记日志、不返回错误。
func TestRefreshNeverReturnsError(t *testing.T) {
	cases := []struct {
		name  string
		store *fakeGroupStore
		lark  *fakeLark
		daily *fakeDaily
	}{
		{
			name:  "读镜像失败",
			store: &fakeGroupStore{err: errors.New("数据库不可用")},
			lark:  &fakeLark{},
		},
		{
			name:  "成员接口一直失败",
			store: &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}},
			lark: &fakeLark{
				members:        map[string][]string{"7642": {}},
				memberFailures: map[string]int{"7642": 99},
			},
		},
		{
			name:  "排班接口一直失败",
			store: &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}},
			lark: &fakeLark{
				members:       map[string][]string{"7642": {"u1"}},
				shiftFailures: 99,
			},
		},
		{
			name:  "刷新快照失败",
			store: &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7642", 2)}},
			lark:  &fakeLark{members: map[string][]string{"7642": {"u1"}}},
			daily: &fakeDaily{snapshotErr: errors.New("写库失败")},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			emps := map[string]map[string]Employee{"app-a": {"u1": {EmpID: 91, TenantID: 1}}}
			svc, _ := testService(t, one.store, one.lark, &fakeShiftSync{}, one.daily, emps)
			if _, err := svc.RefreshShifts(context.Background()); err != nil {
				t.Fatalf("排班刷新不应返回错误，实际 %v", err)
			}
		})
	}
}
