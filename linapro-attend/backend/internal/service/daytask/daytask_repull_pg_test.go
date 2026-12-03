// 本文件是管理端手动重拉的数据库集成测试（真实 PostgreSQL，准备工具见 internal/testdb）：
//   - 补拉流水按 record_id 幂等：重复写入只新增没有的行，已有的行（含事件落库带的工号）一字不改；
//   - 强制刷新与真实每日记录服务连起来：班次 id 没变、HR 改了班次定义时，不勾选保留原快照，
//     勾选强制刷新按当前定义重写快照。
//
// 流水与班次镜像按随机 app_id 隔离并在用例结束时硬删（testAppID），每日记录按随机租户由 testdb.Tenant 清理。
package daytask

import (
	"context"
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// TestInsertFlowsIgnoreIsIdempotent 校验补拉流水的写入按 record_id 幂等。
func TestInsertFlowsIgnoreIsIdempotent(t *testing.T) {
	var (
		ctx      = testdb.Setup(t)
		appID    = testAppID(t, ctx)
		tenantID = testdb.Tenant(t, ctx)
		at       = time.Now().Add(-time.Hour)
		store    = flowStoreDAO{}
	)
	// 事件先落了 r1，带着只有事件才有的工号。
	if _, err := dao.Flow.Ctx(ctx).Data(&do.Flow{
		TenantId: tenantID, AppId: appID, RecordId: appID + "-r1", EmpId: 1, LarkUserId: "u1",
		EmployeeNo: "HG001", CheckTime: &at,
	}).Insert(); err != nil {
		t.Fatalf("写入事件流水失败：%v", err)
	}
	row := func(recordID string) *do.Flow {
		return daily.FlowRow(appID, tenantID, 1, "u1", &larkattend.UserFlow{
			RecordID: recordID, CheckTime: unixText(at), LocationName: "补拉",
		})
	}

	inserted, err := store.InsertFlowsIgnore(ctx, []*do.Flow{row(appID + "-r1"), row(appID + "-r2")})
	if err != nil {
		t.Fatalf("第一次补拉写入失败：%v", err)
	}
	if inserted != 1 {
		t.Fatalf("r1 已存在，第一次只应新写入 r2 一行，实际 %d", inserted)
	}
	inserted, err = store.InsertFlowsIgnore(ctx, []*do.Flow{row(appID + "-r1"), row(appID + "-r2"), row(appID + "-r3")})
	if err != nil {
		t.Fatalf("第二次补拉写入失败：%v", err)
	}
	if inserted != 1 {
		t.Fatalf("第二次只应新写入 r3 一行，实际 %d", inserted)
	}
	if inserted, err = store.InsertFlowsIgnore(ctx, nil); err != nil || inserted != 0 {
		t.Fatalf("空入参应直接返回 0，实际 %d err=%v", inserted, err)
	}

	var rows []*entity.Flow
	if err = dao.Flow.Ctx(ctx).Where(do.Flow{AppId: appID}).OrderAsc(dao.Flow.Columns().RecordId).Scan(&rows); err != nil {
		t.Fatalf("读回流水失败：%v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("应共有 3 条流水，实际 %d 条", len(rows))
	}
	if rows[0].EmployeeNo != "HG001" || rows[0].LocationName != "" {
		t.Fatalf("已有的 r1 不应被补拉覆盖，实际 工号=%q 地址=%q", rows[0].EmployeeNo, rows[0].LocationName)
	}
	if rows[1].LocationName != "补拉" || rows[1].TenantId != tenantID {
		t.Fatalf("r2 应按补拉内容写入，实际 %+v", rows[1])
	}
}

// TestRepullForceRewritesSnapshotOfSameShiftID 用真实每日记录服务验证强制刷新的语义：
// 今天预建时 2001 是 09:30 上班，随后 HR 把 2001 改到 10:00（班次 id 不变）——
// 不勾选强制刷新时保留 09:30；勾选后按当前定义重写为 10:00。
func TestRepullForceRewritesSnapshotOfSameShiftID(t *testing.T) {
	var (
		ctx       = testdb.Setup(t)
		appID     = testAppID(t, ctx)
		tenantID  = testdb.Tenant(t, ctx)
		empID     = int64(tenantID)
		now       = time.Now()
		today     = dayStart(now)
		realDaily = daily.New(nil, nil, nil, nil)
	)
	insertShift(t, ctx, appID, "2001", 9*60+30, 18*60+30)
	if _, err := realDaily.Prebuild(ctx, []daily.PrebuildInput{
		{AppID: appID, TenantID: tenantID, EmpID: empID, WorkDate: today, GroupID: "g1", ShiftID: "2001"},
	}); err != nil {
		t.Fatalf("预建测试记录失败：%v", err)
	}
	if _, err := dao.Shift.Ctx(ctx).
		Data(&do.Shift{OnMinutes: 10 * 60}).
		Where(do.Shift{AppId: appID, ShiftId: "2001"}).
		Update(); err != nil {
		t.Fatalf("修改班次镜像失败：%v", err)
	}
	current, err := period.CalcPeriod(now, period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算当前周期失败：%v", err)
	}

	newRepull := func() *serviceImpl {
		var (
			store = &fakeGroupStore{groups: []*entity.Group{groupOf(appID, "g1", 0)}}
			lark  = &fakeLark{
				members: map[string][]string{"g1": {"u1"}},
				shifts:  []larkattend.UserDailyShift{shiftRow("u1", "g1", "2001", today)},
			}
			users = func(context.Context, string, []string) (map[string]Employee, error) {
				return map[string]Employee{"u1": {EmpID: empID, TenantID: tenantID, EmployeeNo: "HG001"}}, nil
			}
			svc = newService(lark, &fakeShiftSync{}, realDaily, users, &fakePeriod{current: current}, &fakeAlert{}, store)
		)
		svc.flows = flowStoreDAO{}
		svc.retryDelay = 0
		return svc
	}
	onTime := func() time.Time {
		row := loadDaily(t, ctx, tenantID, empID, today)
		if row == nil || row.ShiftOnTime == nil {
			t.Fatalf("今天的记录应还在且有快照：%+v", row)
		}
		return row.ShiftOnTime.In(time.Local)
	}

	result, err := newRepull().Repull(ctx, RepullInput{TenantID: tenantID, From: today, To: today})
	if err != nil {
		t.Fatalf("不勾选强制刷新的重拉失败：%v", err)
	}
	if want := today.Add(9*time.Hour + 30*time.Minute); !onTime().Equal(want) || result.Unchanged != 1 || result.Rewritten != 0 {
		t.Fatalf("不勾选时班次 id 没变应保留原快照 09:30，实际 %s，统计 %+v", onTime().Format(time.DateTime), result)
	}

	result, err = newRepull().Repull(ctx, RepullInput{TenantID: tenantID, From: today, To: today, Force: true})
	if err != nil {
		t.Fatalf("勾选强制刷新的重拉失败：%v", err)
	}
	if want := today.Add(10 * time.Hour); !onTime().Equal(want) || result.Rewritten != 1 {
		t.Fatalf("勾选强制刷新应按当前定义重写为 10:00，实际 %s，统计 %+v", onTime().Format(time.DateTime), result)
	}
}
