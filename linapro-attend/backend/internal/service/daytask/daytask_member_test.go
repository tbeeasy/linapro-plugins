// 本文件覆盖入职事件的单人预建（任务 8.4e）：需打卡成员按当天排班单人预建、不是需打卡成员不建、
// 只枚举事件所属应用、已有记录原样报告、考勤组读取失败或排班查询失败时告警且不建、写库失败返回错误。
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

// memberInput 返回一名入职员工的预建入参。
func memberInput(appID, userID string) MemberInput {
	return MemberInput{AppID: appID, LarkUserID: userID, Employee: Employee{EmpID: 901, TenantID: 3, EmployeeNo: "HG009999"}}
}

// TestPrebuildMemberCreatesTodayRow 校验需打卡成员按单人当天排班预建，入参带同步结果里的租户与 EmpID。
func TestPrebuildMemberCreatesTodayRow(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7647", 0),
			groupOf("app-a", "7700", 2),
		}}
		lark = &fakeLark{members: map[string][]string{
			"7647": {"u1", "u2"},
			"7700": {"u-new"},
		}}
		dailySvc = &fakeDaily{}
	)
	lark.shifts = []larkattend.UserDailyShift{shiftRow("u-new", "7700", "1001", testToday)}
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("入职预建不应失败：%v", err)
	}
	if !result.Member || result.Outcome != daily.PrebuildCreated {
		t.Fatalf("应是需打卡成员并新建，实际 %+v", result)
	}
	for _, call := range lark.memberCalls {
		if call.clockType != larkattend.MemberClockTypeNeedPunch {
			t.Fatalf("应按需打卡类型枚举成员，实际 %+v", call)
		}
	}
	if len(lark.shiftCalls) != 1 {
		t.Fatalf("应只查一次排班，实际 %d 次", len(lark.shiftCalls))
	}
	if call := lark.shiftCalls[0]; len(call.userIDs) != 1 || call.userIDs[0] != "u-new" ||
		call.from != 20261127 || call.to != 20261127 {
		t.Fatalf("排班应只查这一个人的当天，实际 %+v", call)
	}
	if len(dailySvc.prebuildInputs) != 1 || len(dailySvc.prebuildInputs[0]) != 1 {
		t.Fatalf("应一次预建一个人，实际 %+v", dailySvc.prebuildInputs)
	}
	want := daily.PrebuildInput{
		AppID: "app-a", TenantID: 3, EmpID: 901, WorkDate: testToday, GroupID: "7700", ShiftID: "1001",
	}
	if got := dailySvc.prebuildInputs[0][0]; got != want {
		t.Fatalf("预建入参不符，期望 %+v，实际 %+v", want, got)
	}
	if len(alert.kinds) != 0 {
		t.Fatalf("正常预建不应告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildMemberSkipsNonMember 校验不在任何考勤组需打卡成员里的员工不建、不查排班、不告警。
func TestPrebuildMemberSkipsNonMember(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}}}
		dailySvc = &fakeDaily{}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("不是需打卡成员不应报错：%v", err)
	}
	if result.Member || result.Outcome != daily.PrebuildSkipped {
		t.Fatalf("不是需打卡成员应不建，实际 %+v", result)
	}
	if len(lark.shiftCalls) != 0 || len(dailySvc.prebuildInputs) != 0 || len(alert.kinds) != 0 {
		t.Fatalf("不是需打卡成员不应查排班、预建或告警：排班 %d 次、预建 %d 次、告警 %+v",
			len(lark.shiftCalls), len(dailySvc.prebuildInputs), alert.kinds)
	}
}

// TestPrebuildMemberOnlyEnumeratesEventApp 校验只枚举事件所属应用的考勤组：另一个应用里同名 user_id 不算成员。
func TestPrebuildMemberOnlyEnumeratesEventApp(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7647", 0),
			groupOf("app-b", "8800", 0),
		}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u1"}, "8800": {"u-new"}}}
		dailySvc = &fakeDaily{}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("入职预建不应失败：%v", err)
	}
	if result.Member || len(dailySvc.prebuildInputs) != 0 {
		t.Fatalf("另一个应用的成员不应算数，实际 %+v，预建 %+v", result, dailySvc.prebuildInputs)
	}
	for _, call := range lark.memberCalls {
		if call.appID != "app-a" {
			t.Fatalf("只应枚举事件所属应用的考勤组，实际查了 %+v", call)
		}
	}
}

// TestPrebuildMemberReportsExistingRow 校验当天已有记录时原样报告 Exists（由「按人预建」的 DO NOTHING 保证不覆盖）。
func TestPrebuildMemberReportsExistingRow(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u-new"}}}
		dailySvc = &fakeDaily{prebuildOutcomes: []daily.PrebuildOutcome{daily.PrebuildExists}}
	)
	svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("入职预建不应失败：%v", err)
	}
	if !result.Member || result.Outcome != daily.PrebuildExists {
		t.Fatalf("已有记录应报告 Exists，实际 %+v", result)
	}
	if len(dailySvc.snapshotInputs) != 0 || len(dailySvc.attributionSubjects) != 0 {
		t.Fatal("入职预建只能走「按人预建」，不得调用改写快照或归属的入口")
	}
}

// TestPrebuildMemberAlertsWhenGroupUnreadable 校验有考勤组读取失败且其余组里没有这个人时，本次不建并告警。
func TestPrebuildMemberAlertsWhenGroupUnreadable(t *testing.T) {
	var (
		store = &fakeGroupStore{groups: []*entity.Group{
			groupOf("app-a", "7647", 0),
			groupOf("app-a", "7700", 2),
		}}
		lark = &fakeLark{
			members:        map[string][]string{"7647": {"u1"}, "7700": {"u-new"}},
			memberFailures: map[string]int{"7700": retryTimes + 1},
		}
		dailySvc = &fakeDaily{}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("考勤组读取失败不应返回错误：%v", err)
	}
	if result.Member || len(dailySvc.prebuildInputs) != 0 {
		t.Fatalf("无法确认是否需打卡时不应预建，实际 %+v", result)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("应发一条预建跳过告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildMemberAlertsWhenShiftQueryFails 校验排班查询重试用尽时本次不建并告警，不返回错误。
func TestPrebuildMemberAlertsWhenShiftQueryFails(t *testing.T) {
	var (
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
		lark     = &fakeLark{members: map[string][]string{"7647": {"u-new"}}, shiftFailures: retryTimes + 1}
		dailySvc = &fakeDaily{}
	)
	svc, alert := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)

	result, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new"))
	if err != nil {
		t.Fatalf("排班查询失败不应返回错误：%v", err)
	}
	if !result.Member || result.Outcome != daily.PrebuildSkipped || len(dailySvc.prebuildInputs) != 0 {
		t.Fatalf("排班查询失败应跳过不建，实际 %+v", result)
	}
	if len(lark.shiftCalls) != retryTimes+1 {
		t.Fatalf("排班应首次加重试共 %d 次，实际 %d 次", retryTimes+1, len(lark.shiftCalls))
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("应发一条预建跳过告警，实际 %+v", alert.kinds)
	}
}

// TestPrebuildMemberReturnsStoreErrors 校验读镜像与写库失败都返回错误，由调用方告警。
func TestPrebuildMemberReturnsStoreErrors(t *testing.T) {
	t.Run("读镜像失败", func(t *testing.T) {
		store := &fakeGroupStore{err: errors.New("数据库连接被拒绝")}
		svc, _ := testService(t, store, &fakeLark{}, &fakeShiftSync{}, &fakeDaily{}, nil)
		if _, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new")); err == nil {
			t.Fatal("读镜像失败应返回错误")
		}
	})
	t.Run("写库失败", func(t *testing.T) {
		var (
			store    = &fakeGroupStore{groups: []*entity.Group{groupOf("app-a", "7647", 0)}}
			lark     = &fakeLark{members: map[string][]string{"7647": {"u-new"}}}
			dailySvc = &fakeDaily{prebuildErr: errors.New("写入每日记录失败")}
		)
		svc, _ := testService(t, store, lark, &fakeShiftSync{}, dailySvc, nil)
		if _, err := svc.PrebuildMember(context.Background(), memberInput("app-a", "u-new")); err == nil {
			t.Fatal("写库失败应返回错误")
		}
	})
}
