// 本文件是每日对账的数据库集成测试（真实 PostgreSQL，准备工具见 internal/testdb）：
//   - 回填只改 tenant_id=0 AND emp_id=0 的行，已有员工的行、窗口外的行、别人的行都不动；
//   - 快照不追溯：班次 id 没变时，HR 改了班次定义（同 id）也不重写历史快照；班次 id 变了才重写。
//
// 流水与班次镜像表按随机 app_id 隔离并在用例结束时硬删（镜像没有 tenant_id，design D16）；
// 每日记录按随机租户由 testdb.Tenant 清理。
package daytask

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/gogf/gf/v2/frame/g"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// testAppID 返回本用例专用的随机 app_id，并在用例结束时硬删该应用的流水与班次镜像。
func testAppID(t *testing.T, ctx context.Context) string {
	t.Helper()
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成测试 app_id 失败：%v", err)
	}
	appID := "ut-recon-" + hex.EncodeToString(buf)
	t.Cleanup(func() {
		for _, table := range []string{"plugin_linapro_attend_flow", "plugin_linapro_attend_shift"} {
			if _, err := g.DB().Exec(ctx, "DELETE FROM "+table+" WHERE app_id = $1", appID); err != nil {
				t.Errorf("清理 %s 的测试数据失败：%v", table, err)
			}
		}
	})
	return appID
}

// insertFlow 写一条测试流水。
func insertFlow(t *testing.T, ctx context.Context, appID, recordID, userID string, tenantID int, empID int64, at time.Time) {
	t.Helper()
	if _, err := dao.Flow.Ctx(ctx).Data(&do.Flow{
		TenantId: tenantID, AppId: appID, RecordId: recordID, EmpId: empID, LarkUserId: userID, CheckTime: &at,
	}).Insert(); err != nil {
		t.Fatalf("写入测试流水 %s 失败：%v", recordID, err)
	}
}

// flowOwner 读回一条流水的租户与员工。
func flowOwner(t *testing.T, ctx context.Context, recordID string) (int, int64) {
	t.Helper()
	var row *entity.Flow
	if err := dao.Flow.Ctx(ctx).Where(do.Flow{RecordId: recordID}).Scan(&row); err != nil || row == nil {
		t.Fatalf("读回流水 %s 失败：%v", recordID, err)
	}
	return row.TenantId, row.EmpId
}

// TestFlowBackfillOnlyTouchesUnresolvedRows 校验回填的两条语句只认 tenant_id=0 AND emp_id=0、
// 本人、回看窗口内的流水。
func TestFlowBackfillOnlyTouchesUnresolvedRows(t *testing.T) {
	var (
		ctx      = testdb.Setup(t)
		appID    = testAppID(t, ctx)
		tenantID = testdb.Tenant(t, ctx)
		now      = time.Now()
		since    = dayStart(now).AddDate(0, 0, -reconcileLookbackDays)
		store    = flowStoreDAO{}
	)
	insertFlow(t, ctx, appID, appID+"-r1", "u1", 0, 0, now.Add(-24*time.Hour))         // 应回填
	insertFlow(t, ctx, appID, appID+"-r2", "u1", tenantID, 55, now.Add(-24*time.Hour)) // 已有员工，不动
	insertFlow(t, ctx, appID, appID+"-r3", "u1", 0, 0, since.Add(-time.Hour))          // 回看窗口外，不动
	insertFlow(t, ctx, appID, appID+"-r4", "u2", 0, 0, now.Add(-2*time.Hour))          // 别人，不动
	insertFlow(t, ctx, appID, appID+"-r5", "", 0, 0, now.Add(-2*time.Hour))            // 没有 user_id，不列出

	users, err := store.ListUnresolvedFlowUsers(ctx, since)
	if err != nil {
		t.Fatalf("列出未解析用户失败：%v", err)
	}
	var mine []flowUser
	for _, user := range users {
		if user.appID == appID {
			mine = append(mine, user)
		}
	}
	if len(mine) != 2 || mine[0].larkUserID != "u1" || mine[1].larkUserID != "u2" {
		t.Fatalf("应按 (app_id, user_id) 去重列出 u1、u2，实际 %+v", mine)
	}

	affected, err := store.BackfillFlowEmployee(ctx, flowUser{appID: appID, larkUserID: "u1"},
		Employee{EmpID: 77, TenantID: tenantID}, since)
	if err != nil {
		t.Fatalf("回填失败：%v", err)
	}
	if affected != 1 {
		t.Fatalf("应只改 1 行，实际 %d 行", affected)
	}
	for _, want := range []struct {
		recordID string
		tenantID int
		empID    int64
	}{
		{appID + "-r1", tenantID, 77},
		{appID + "-r2", tenantID, 55},
		{appID + "-r3", 0, 0},
		{appID + "-r4", 0, 0},
	} {
		if gotTenant, gotEmp := flowOwner(t, ctx, want.recordID); gotTenant != want.tenantID || gotEmp != want.empID {
			t.Fatalf("流水 %s 应为 租户=%d 员工=%d，实际 租户=%d 员工=%d",
				want.recordID, want.tenantID, want.empID, gotTenant, gotEmp)
		}
	}
	// 再执行一次结果不变：已回填的行不再满足 emp_id=0。
	if affected, err = store.BackfillFlowEmployee(ctx, flowUser{appID: appID, larkUserID: "u1"},
		Employee{EmpID: 88, TenantID: tenantID}, since); err != nil || affected != 0 {
		t.Fatalf("重复回填应改 0 行，实际 %d 行，err=%v", affected, err)
	}
}

// insertShift 写一条班次镜像。
func insertShift(t *testing.T, ctx context.Context, appID, shiftID string, onMinutes, offMinutes int) {
	t.Helper()
	if _, err := dao.Shift.Ctx(ctx).Data(&do.Shift{
		AppId: appID, ShiftId: shiftID, ShiftName: "班次" + shiftID,
		OnMinutes: onMinutes, OffMinutes: offMinutes, OnAdvanceMinutes: 60, OffDelayMinutes: 60,
	}).Insert(); err != nil {
		t.Fatalf("写入班次镜像 %s 失败：%v", shiftID, err)
	}
}

// loadDaily 读回一名员工某个考勤日的每日记录。
func loadDaily(t *testing.T, ctx context.Context, tenantID int, empID int64, day time.Time) *entity.Daily {
	t.Helper()
	var row *entity.Daily
	if err := dao.Daily.Ctx(ctx).
		Where(do.Daily{TenantId: tenantID, EmpId: empID}).
		Where(dao.Daily.Columns().WorkDate, day.Format(time.DateOnly)).
		Scan(&row); err != nil {
		t.Fatalf("读回每日记录失败：%v", err)
	}
	return row
}

// TestReconcileDoesNotRewriteSnapshotForSameShiftID 用真实的每日记录服务跑一轮对账：
//   - 昨天排的是 2001，预建后 HR 把 2001 的上班时间从 09:30 改到 10:00（同 id）→ 对账不重写快照，仍是 09:30；
//   - 前天预建时是 2001，对账时飞书说那天改成了 2002（11:00 上班）→ 按 2002 重写快照。
func TestReconcileDoesNotRewriteSnapshotForSameShiftID(t *testing.T) {
	var (
		ctx       = testdb.Setup(t)
		appID     = testAppID(t, ctx)
		tenantID  = testdb.Tenant(t, ctx)
		empID     = int64(tenantID)
		today     = dayStart(time.Now())
		yesterday = today.AddDate(0, 0, -1)
		dayBefore = today.AddDate(0, 0, -2)
		realDaily = daily.New(nil, nil, nil, nil)
	)
	insertShift(t, ctx, appID, "2001", 9*60+30, 18*60+30)
	insertShift(t, ctx, appID, "2002", 11*60, 20*60)
	if _, err := realDaily.Prebuild(ctx, []daily.PrebuildInput{
		{AppID: appID, TenantID: tenantID, EmpID: empID, WorkDate: yesterday, GroupID: "g1", ShiftID: "2001"},
		{AppID: appID, TenantID: tenantID, EmpID: empID, WorkDate: dayBefore, GroupID: "g1", ShiftID: "2001"},
	}); err != nil {
		t.Fatalf("预建测试记录失败：%v", err)
	}
	// HR 在飞书改了 2001 的定义（班次 id 不变，实测编辑后 id 不变），镜像随之更新。
	if _, err := dao.Shift.Ctx(ctx).
		Data(&do.Shift{OnMinutes: 10 * 60}).
		Where(do.Shift{AppId: appID, ShiftId: "2001"}).
		Update(); err != nil {
		t.Fatalf("修改班次镜像失败：%v", err)
	}

	var (
		store = &fakeGroupStore{groups: []*entity.Group{groupOf(appID, "g1", 0)}}
		lark  = &fakeLark{
			members: map[string][]string{"g1": {"u1"}},
			shifts: []larkattend.UserDailyShift{
				shiftRow("u1", "g1", "2001", yesterday),
				shiftRow("u1", "g1", "2002", dayBefore),
			},
		}
		users = func(context.Context, string, []string) (map[string]Employee, error) {
			return map[string]Employee{"u1": {EmpID: empID, TenantID: tenantID}}, nil
		}
		alert = &fakeAlert{}
		svc   = newService(lark, &fakeShiftSync{}, realDaily, users, &fakePeriod{}, alert, store)
	)
	svc.flows = &fakeFlowStore{}
	svc.retryDelay = 0
	result, err := svc.Reconcile(ctx)
	if err != nil {
		t.Fatalf("每日对账不应返回错误：%v", err)
	}

	kept := loadDaily(t, ctx, tenantID, empID, yesterday)
	if kept == nil || kept.ShiftOnTime == nil {
		t.Fatalf("昨天的记录应还在且有快照：%+v", kept)
	}
	if want := yesterday.Add(9*time.Hour + 30*time.Minute); !kept.ShiftOnTime.Equal(want) {
		t.Fatalf("班次 id 没变时不应按新定义重写快照：应上班应仍为 %s，实际 %s",
			want.Format(time.DateTime), kept.ShiftOnTime.In(time.Local).Format(time.DateTime))
	}
	rewritten := loadDaily(t, ctx, tenantID, empID, dayBefore)
	if rewritten == nil || rewritten.ShiftId != "2002" || rewritten.ShiftOnTime == nil ||
		!rewritten.ShiftOnTime.Equal(dayBefore.Add(11*time.Hour)) {
		t.Fatalf("班次 id 变了应按新班次重写快照，实际 %+v", rewritten)
	}
	if result.Rewritten != 1 || result.MissingPast != reconcileLookbackDays-2 || result.Prebuilt != 1 {
		t.Fatalf("统计不符（应重写 1、过去缺 %d 天、补建今天 1 条），实际 %+v", reconcileLookbackDays-2, result)
	}
}
