// 本文件覆盖管理端手动重拉（daytask_repull.go）：
//   - 入参校验：区间超 31 天、开始晚于结束、含未来日期、工号超上限都拒绝，且拒绝时不调飞书、不同步镜像；
//   - 强制刷新只允许当前考勤周期：跨周期拒绝（错误里带周期起止），周期内放行，未勾选时同样的跨周期区间放行；
//   - 强制标记逐条传到「刷新排班快照」，未勾选时一条都不带；
//   - 只处理本租户、指定工号内的成员，未命中的工号原样返回；
//   - 补拉流水只写选中成员的行、区间换算成 [首日 0 点, 末日次日 0 点)，补拉失败仍继续重算并记失败；
//   - 先同步镜像，同步失败的应用列在结果里、照常继续。
//
// 「强制刷新时无条件重写、不强制时只在班次 id 变化时重写」由 daily.RefreshSnapshot 负责，见
// daily_snapshot_test.go；本组件与真实每日记录服务连起来的端到端行为见 daytask_repull_pg_test.go。
package daytask

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"lina-core/pkg/bizerr"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// repullTenant 是手动重拉用例里发起重拉的管理员租户。
const repullTenant = 7

// repullFixture 构造一个应用、一个考勤组、三名成员（两名属于 repullTenant，一名属于别的租户）的被测组件。
func repullFixture(t *testing.T) (*serviceImpl, *fakeLark, *fakeShiftSync, *fakeDaily, *fakeFlowStore) {
	t.Helper()
	var (
		store = &fakeGroupStore{groups: []*entity.Group{groupOf("cli_a", "g1", 0)}}
		lark  = &fakeLark{members: map[string][]string{"g1": {"u1", "u2", "u3"}}}
		sync  = &fakeShiftSync{}
		dly   = &fakeDaily{}
		emps  = map[string]map[string]Employee{"cli_a": {
			"u1": {EmpID: 101, TenantID: repullTenant, EmployeeNo: "HG001"},
			"u2": {EmpID: 102, TenantID: 8, EmployeeNo: "HG002"},
			"u3": {EmpID: 103, TenantID: repullTenant, EmployeeNo: "HG003"},
		}}
	)
	svc, _ := testService(t, store, lark, sync, dly, emps)
	flows := &fakeFlowStore{}
	svc.flows = flows
	return svc, lark, sync, dly, flows
}

// TestRepullValidatesInput 校验各类非法入参都返回对应业务错误，且没有同步镜像、没有调飞书。
func TestRepullValidatesInput(t *testing.T) {
	tooMany := make([]string, RepullMaxEmployees+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("HG%04d", i)
	}
	cases := []struct {
		name string
		in   RepullInput
		want *bizerr.Code
	}{
		{
			name: "区间 32 天超过上限",
			in:   RepullInput{From: testToday.AddDate(0, 0, -RepullMaxDays), To: testToday},
			want: CodeRepullRangeTooLong,
		},
		{
			name: "开始晚于结束",
			in:   RepullInput{From: testToday, To: testToday.AddDate(0, 0, -1)},
			want: CodeRepullRangeInvalid,
		},
		{
			name: "结束日期晚于今天",
			in:   RepullInput{From: testToday, To: testToday.AddDate(0, 0, 1)},
			want: CodeRepullFutureDate,
		},
		{
			name: "工号超过上限",
			in:   RepullInput{From: testToday, To: testToday, EmployeeNos: tooMany},
			want: CodeRepullTooManyEmployees,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, lark, sync, _, _ := repullFixture(t)
			tc.in.TenantID = repullTenant
			result, err := svc.Repull(context.Background(), tc.in)
			if !bizerr.Is(err, tc.want) {
				t.Fatalf("应返回 %s，实际 result=%+v err=%v", tc.want.RuntimeCode(), result, err)
			}
			if sync.runs != 0 || len(lark.memberCalls) != 0 || len(lark.flowCalls) != 0 {
				t.Fatalf("校验失败时不应同步镜像或调飞书：同步=%d 成员=%d 流水=%d",
					sync.runs, len(lark.memberCalls), len(lark.flowCalls))
			}
		})
	}
}

// TestRepullAcceptsExactlyMaxDays 校验恰好 31 天（含两端）的区间放行，且一次请求覆盖全部天数。
func TestRepullAcceptsExactlyMaxDays(t *testing.T) {
	svc, lark, _, dly, _ := repullFixture(t)
	from := testToday.AddDate(0, 0, -(RepullMaxDays - 1))
	result, err := svc.Repull(context.Background(), RepullInput{TenantID: repullTenant, From: from, To: testToday})
	if err != nil {
		t.Fatalf("31 天应放行：%v", err)
	}
	if len(lark.shiftCalls) != 1 || lark.shiftCalls[0].from != dayOf(from) || lark.shiftCalls[0].to != dayOf(testToday) {
		t.Fatalf("排班应一次请求覆盖 31 天，实际 %+v", lark.shiftCalls)
	}
	// 2 名本租户成员 × 31 天。
	if got := len(dly.snapshotInputs[0]); got != 2*RepullMaxDays {
		t.Fatalf("刷新快照入参应为 %d 条，实际 %d 条", 2*RepullMaxDays, got)
	}
	if !result.From.Equal(from) || !result.To.Equal(testToday) {
		t.Fatalf("结果区间不符：%s ~ %s", result.From, result.To)
	}
}

// TestRepullForceOnlyWithinCurrentPeriod 校验强制刷新只允许区间全部落在当前考勤周期内（2026-11-26 ~ 12-25）。
func TestRepullForceOnlyWithinCurrentPeriod(t *testing.T) {
	var (
		periodStart = time.Date(2026, 11, 26, 0, 0, 0, 0, time.Local)
		crossFrom   = periodStart.AddDate(0, 0, -1)
	)
	t.Run("跨周期强制刷新被拒绝", func(t *testing.T) {
		svc, lark, sync, _, _ := repullFixture(t)
		periods := defaultPeriod(t)
		svc.periods = periods
		_, err := svc.Repull(context.Background(), RepullInput{
			TenantID: repullTenant, From: crossFrom, To: testToday, Force: true,
		})
		if !bizerr.Is(err, CodeRepullForceOutsidePeriod) {
			t.Fatalf("跨周期强制刷新应被拒绝，实际 %v", err)
		}
		if !strings.Contains(err.Error(), "2026-11-26") || !strings.Contains(err.Error(), "2026-12-25") {
			t.Fatalf("错误应写明当前周期起止，实际 %q", err.Error())
		}
		if len(periods.tenants) != 1 || periods.tenants[0] != repullTenant {
			t.Fatalf("应按发起人的租户取周期，实际 %v", periods.tenants)
		}
		if sync.runs != 0 || len(lark.memberCalls) != 0 {
			t.Fatalf("拒绝时不应同步镜像或调飞书")
		}
	})
	t.Run("周期内强制刷新放行", func(t *testing.T) {
		svc, _, _, dly, _ := repullFixture(t)
		if _, err := svc.Repull(context.Background(), RepullInput{
			TenantID: repullTenant, From: periodStart, To: testToday, Force: true,
		}); err != nil {
			t.Fatalf("周期内强制刷新应放行：%v", err)
		}
		if len(dly.snapshotInputs) != 1 || len(dly.snapshotInputs[0]) == 0 {
			t.Fatalf("应调用刷新快照")
		}
		for _, in := range dly.snapshotInputs[0] {
			if !in.Force {
				t.Fatalf("勾选强制刷新时每条入参都应带 Force，实际 %+v", in)
			}
			if in.OnlyIfWindowOpen {
				t.Fatalf("手动重拉不应限制只刷新窗口未关的记录：%+v", in)
			}
		}
	})
	t.Run("未勾选时跨周期照常执行且不强制", func(t *testing.T) {
		svc, _, _, dly, _ := repullFixture(t)
		periods := defaultPeriod(t)
		svc.periods = periods
		if _, err := svc.Repull(context.Background(), RepullInput{
			TenantID: repullTenant, From: crossFrom, To: testToday,
		}); err != nil {
			t.Fatalf("未勾选强制刷新时跨周期应放行：%v", err)
		}
		if len(periods.tenants) != 0 {
			t.Fatalf("未勾选强制刷新时不需要取周期，实际查了 %v", periods.tenants)
		}
		for _, in := range dly.snapshotInputs[0] {
			if in.Force {
				t.Fatalf("未勾选时入参不应带 Force：%+v", in)
			}
		}
	})
	t.Run("周期计算失败时拒绝强制刷新", func(t *testing.T) {
		svc, _, _, _, _ := repullFixture(t)
		svc.periods = &fakePeriod{}
		if _, err := svc.Repull(context.Background(), RepullInput{
			TenantID: repullTenant, From: testToday, To: testToday, Force: true,
		}); !bizerr.Is(err, CodeRepullForceOutsidePeriod) {
			t.Fatalf("周期为零值时应拒绝强制刷新，实际 %v", err)
		}
	})
}

// TestRepullOnlyTouchesTenantAndSelectedEmployees 校验只处理本租户、指定工号内的成员，未命中的工号原样返回。
func TestRepullOnlyTouchesTenantAndSelectedEmployees(t *testing.T) {
	svc, lark, _, dly, _ := repullFixture(t)
	result, err := svc.Repull(context.Background(), RepullInput{
		TenantID: repullTenant, From: testToday, To: testToday,
		// HG002 属于别的租户，HG404 不存在，HG001 重复且带空白。
		EmployeeNos: []string{" HG001 ", "HG002", "HG404", "HG001"},
	})
	if err != nil {
		t.Fatalf("重拉失败：%v", err)
	}
	if result.Members != 1 {
		t.Fatalf("只应处理 HG001 一人，实际 %d 人", result.Members)
	}
	if len(lark.flowCalls) != 1 || len(lark.flowCalls[0].userIDs) != 1 || lark.flowCalls[0].userIDs[0] != "u1" {
		t.Fatalf("补拉流水只应带 u1，实际 %+v", lark.flowCalls)
	}
	for _, in := range dly.snapshotInputs[0] {
		if in.TenantID != repullTenant || in.EmpID != 101 {
			t.Fatalf("刷新快照只应涉及本租户的 HG001，实际 %+v", in)
		}
	}
	if want := []string{"HG002", "HG404"}; strings.Join(result.NotFoundEmployeeNos, ",") != strings.Join(want, ",") {
		t.Fatalf("未命中工号应为 %v，实际 %v", want, result.NotFoundEmployeeNos)
	}
}

// TestRepullAllMembersOfTenant 校验不指定工号时处理本租户全部需打卡成员、别的租户一个都不碰。
func TestRepullAllMembersOfTenant(t *testing.T) {
	svc, lark, _, _, _ := repullFixture(t)
	result, err := svc.Repull(context.Background(), RepullInput{TenantID: repullTenant, From: testToday, To: testToday})
	if err != nil {
		t.Fatalf("重拉失败：%v", err)
	}
	if result.Members != 2 || len(result.NotFoundEmployeeNos) != 0 {
		t.Fatalf("应处理本租户 2 人、没有未命中工号，实际 %+v", result)
	}
	if got := strings.Join(lark.flowCalls[0].userIDs, ","); got != "u1,u3" {
		t.Fatalf("补拉流水应只带本租户的 u1、u3，实际 %s", got)
	}
}

// TestRepullInsertsFetchedFlows 校验补拉区间换算、只写选中成员的流水，并把行数计入结果。
func TestRepullInsertsFetchedFlows(t *testing.T) {
	svc, lark, _, _, flows := repullFixture(t)
	from := testToday.AddDate(0, 0, -2)
	checkAt := from.Add(9 * time.Hour)
	lark.flows = []larkattend.UserFlow{
		{UserID: "u1", RecordID: "r1", CheckTime: unixText(checkAt), IsField: true, LocationName: "外勤点"},
		{UserID: "u3", RecordID: "r3", CheckTime: unixText(checkAt.Add(time.Hour))},
		{UserID: "u9", RecordID: "r9", CheckTime: unixText(checkAt)}, // 解析不到员工：不写
		{UserID: "u1", RecordID: "", CheckTime: unixText(checkAt)},   // 没有 record_id：不写
		{UserID: "u1", RecordID: "rx", CheckTime: "bad"},             // 打卡时间非法：不写
	}
	result, err := svc.Repull(context.Background(), RepullInput{TenantID: repullTenant, From: from, To: testToday})
	if err != nil {
		t.Fatalf("重拉失败：%v", err)
	}
	call := lark.flowCalls[0]
	if call.from != from.Unix() || call.to != testToday.AddDate(0, 0, 1).Unix() {
		t.Fatalf("补拉区间应为 [首日 0 点, 末日次日 0 点)，实际 %d~%d", call.from, call.to)
	}
	if len(flows.inserted) != 1 || len(flows.inserted[0]) != 2 {
		t.Fatalf("应一次写入 2 条流水，实际 %+v", flows.inserted)
	}
	first := flows.inserted[0][0]
	if first.RecordId != "r1" || first.TenantId != repullTenant || first.EmpId != int64(101) || first.IsField != 1 {
		t.Fatalf("流水行字段不符：%+v", first)
	}
	if result.FetchedFlows != 2 || result.InsertedFlows != 2 {
		t.Fatalf("补拉与新写入都应为 2，实际 %+v", result)
	}
}

// TestRepullFlowFailureStillRefreshes 校验补拉流水失败时记失败、但这批照常重拉排班与打卡结果并重算。
func TestRepullFlowFailureStillRefreshes(t *testing.T) {
	svc, lark, _, dly, _ := repullFixture(t)
	lark.flowFailures = retryTimes + 1
	result, err := svc.Repull(context.Background(), RepullInput{TenantID: repullTenant, From: testToday, To: testToday})
	if err != nil {
		t.Fatalf("部分失败不应让请求失败：%v", err)
	}
	if len(lark.flowCalls) != retryTimes+1 {
		t.Fatalf("流水接口应重试 %d 次，实际调用 %d 次", retryTimes, len(lark.flowCalls))
	}
	if len(dly.snapshotInputs) != 1 || len(lark.taskCalls) != 1 {
		t.Fatalf("补拉失败后仍应刷新快照与归属：快照=%d user_tasks=%d", len(dly.snapshotInputs), len(lark.taskCalls))
	}
	if len(result.Failures) != 1 || result.Failures[0].AppID != "cli_a" ||
		!strings.Contains(result.Failures[0].Reason, "打卡流水") {
		t.Fatalf("应记下 cli_a 补拉流水失败，实际 %+v", result.Failures)
	}
}

// TestRepullSyncsMirrorFirst 校验重拉先同步一次镜像，同步失败的应用列在结果里、照常继续。
func TestRepullSyncsMirrorFirst(t *testing.T) {
	svc, lark, sync, _, _ := repullFixture(t)
	sync.runValue = &shiftsync.RunResult{Apps: []shiftsync.AppResult{
		{AppID: "cli_a", Err: errors.New("飞书考勤组接口不可用")},
		{AppID: "cli_b"},
	}}
	result, err := svc.Repull(context.Background(), RepullInput{TenantID: repullTenant, From: testToday, To: testToday})
	if err != nil {
		t.Fatalf("镜像同步失败不应让请求失败：%v", err)
	}
	if sync.runs != 1 {
		t.Fatalf("应同步一次镜像，实际 %d 次", sync.runs)
	}
	if len(result.MirrorFailedApps) != 1 || result.MirrorFailedApps[0] != "cli_a" {
		t.Fatalf("同步失败的应用应为 cli_a，实际 %v", result.MirrorFailedApps)
	}
	if len(lark.flowCalls) != 1 {
		t.Fatalf("镜像同步失败后应用现有镜像继续重拉")
	}
}

// TestWithinPeriod 校验周期判断只比较日期：本地零点与 UTC 零点的周期边界互不影响，两端都含。
func TestWithinPeriod(t *testing.T) {
	current, err := period.CalcPeriod(testNow, period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算周期失败：%v", err)
	}
	var (
		start = time.Date(2026, 11, 26, 0, 0, 0, 0, time.Local)
		end   = time.Date(2026, 12, 25, 0, 0, 0, 0, time.Local)
	)
	if !withinPeriod(start, end, current) {
		t.Fatalf("周期首尾两天都应算在周期内")
	}
	if withinPeriod(start.AddDate(0, 0, -1), end, current) || withinPeriod(start, end.AddDate(0, 0, 1), current) {
		t.Fatalf("越过周期首尾任一天都应判为不在周期内")
	}
}

// unixText 把时间转成飞书流水使用的秒级时间戳字符串。
func unixText(at time.Time) string {
	return strconv.FormatInt(at.Unix(), 10)
}
