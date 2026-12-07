// 本文件覆盖日历与飞书排班的一致性校验（任务 7.4 / 7.6）：纯函数比较各种组合，并连真实 PostgreSQL
// 验证分组聚合只统计固定班制、本租户、周期内的每日记录，且不修改日历。
package holiday

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// TestCompareSchedules 覆盖日历口径（无例外行=上班、is_work=1 补班、is_work=0 休息）与两类差异。
func TestCompareSchedules(t *testing.T) {
	current, err := period.CalcNamedPeriod("2026-10", period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算周期失败：%v", err)
	}
	calendar := []*entity.Holiday{
		{WorkDate: day(2026, time.October, 10), IsWork: flagYes, IsAttendance: flagYes, Remark: "国庆补班"},
		{WorkDate: day(2026, time.October, 11), IsWork: flagNo, Remark: "周末"},
		{WorkDate: day(2026, time.October, 1), IsWork: flagNo, IsStatutoryHoliday: flagYes, IsAttendance: flagYes, Remark: "国庆"},
	}
	counts := map[string]*dayCounts{
		"2026-10-09": {shift: 5},          // 无例外行、全员上班：一致
		"2026-10-12": {shift: 4, rest: 1}, // 无例外行、有人休息：日历上班但排班休息
		"2026-10-10": {shift: 2, rest: 3}, // 补班日有人休息：日历上班但排班休息
		"2026-10-11": {shift: 1, rest: 4}, // 周末有人上班：日历休息但排班上班
		"2026-10-01": {rest: 5},           // 法定节假日全员休息：一致
	}
	result := compareSchedules(current, calendar, counts)
	if result.CheckedDays != 5 {
		t.Errorf("可核对天数期望 5，实际 %d", result.CheckedDays)
	}
	if len(result.WorkButRest) != 2 ||
		period.FormatDate(result.WorkButRest[0].WorkDate) != "2026-10-10" ||
		period.FormatDate(result.WorkButRest[1].WorkDate) != "2026-10-12" {
		t.Fatalf("日历上班但排班休息应为 10-10、10-12（按日期升序），实际 %+v", result.WorkButRest)
	}
	if first := result.WorkButRest[0]; !first.InCalendar || first.Remark != "国庆补班" || first.RestMembers != 3 || first.ShiftMembers != 2 {
		t.Errorf("10-10 应带日历备注与人数，实际 %+v", first)
	}
	if second := result.WorkButRest[1]; second.InCalendar || second.Remark != "" || second.RestMembers != 1 {
		t.Errorf("10-12 不在日历里，应按默认工作日判定，实际 %+v", second)
	}
	if len(result.RestButWork) != 1 || period.FormatDate(result.RestButWork[0].WorkDate) != "2026-10-11" ||
		result.RestButWork[0].ShiftMembers != 1 {
		t.Fatalf("日历休息但排班上班应只有 10-11，实际 %+v", result.RestButWork)
	}
}

// TestCompareSchedulesEmpty 校验没有每日记录时结果为空数组（不是 nil），可核对天数为 0。
func TestCompareSchedulesEmpty(t *testing.T) {
	current, err := period.CalcNamedPeriod("2026-12", period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算周期失败：%v", err)
	}
	result := compareSchedules(current, nil, map[string]*dayCounts{})
	if result.CheckedDays != 0 || result.WorkButRest == nil || result.RestButWork == nil ||
		len(result.WorkButRest) != 0 || len(result.RestButWork) != 0 {
		t.Fatalf("空数据应得到空结果，实际 %+v", result)
	}
}

// insertGroup 写入一个考勤组镜像（镜像表不分租户，用随机 app_id 隔离），用例结束硬删。
func insertGroup(t *testing.T, ctx context.Context, appID, groupID string, groupType docenum.GroupType) {
	t.Helper()
	if _, err := dao.Group.Ctx(ctx).Data(&do.Group{AppId: appID, GroupId: groupID, GroupType: int(groupType)}).Insert(); err != nil {
		t.Fatalf("写入考勤组 %s 失败：%v", groupID, err)
	}
	t.Cleanup(func() {
		if _, err := dao.Group.DB().Exec(ctx, "DELETE FROM "+dao.Group.Table()+" WHERE app_id = $1", appID); err != nil {
			t.Errorf("清理考勤组镜像失败：%v", err)
		}
	})
}

// insertDaily 写入一条每日记录，只填一致性校验用到的列；租户清理由 testdb.Tenant 负责。
func insertDaily(t *testing.T, ctx context.Context, tenantID int, appID, groupID string, empID int64, date string, schedule docenum.ScheduleStatus) {
	t.Helper()
	if _, err := dao.Daily.Ctx(ctx).Data(&do.Daily{
		TenantId: tenantID, AppId: appID, GroupId: groupID, EmpId: empID, WorkDate: date, ScheduleStatus: int(schedule),
	}).Insert(); err != nil {
		t.Fatalf("写入每日记录 %d/%s 失败：%v", empID, date, err)
	}
}

// randomAppID 生成用例专属的 app_id，避免与真实镜像或并发用例冲突。
func randomAppID(t *testing.T) string {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成测试 app_id 失败：%v", err)
	}
	return "test_" + hex.EncodeToString(buf[:])
}

// TestCheckAgainstDailyRecords 用真实库验证：只统计本租户、周期内、固定班制考勤组的有班次 / 休息记录，
// 排班制、未排班、其他租户、周期外的记录都不计入；校验前后日历不变。
func TestCheckAgainstDailyRecords(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		other  = testdb.Tenant(t, ctx)
		appID  = randomAppID(t)
		svc    = newTestService()
	)
	insertGroup(t, ctx, appID, "fixed", docenum.GroupTypeFixed)
	insertGroup(t, ctx, appID, "scheduled", docenum.GroupTypeScheduled)

	// 日历：10-10 补班、10-11 周末。
	insertHoliday(t, ctx, tenant, "2026-10-10", flagYes, flagYes, flagNo, "国庆补班")
	insertHoliday(t, ctx, tenant, "2026-10-11", flagNo, flagNo, flagNo, "周末")

	// 10-10 补班：固定班制 1 人休息 → 日历上班但排班休息。
	insertDaily(t, ctx, tenant, appID, "fixed", 1, "2026-10-10", docenum.ScheduleShifted)
	insertDaily(t, ctx, tenant, appID, "fixed", 2, "2026-10-10", docenum.ScheduleRest)
	// 10-11 周末：固定班制 1 人有班次 → 日历休息但排班上班。
	insertDaily(t, ctx, tenant, appID, "fixed", 1, "2026-10-11", docenum.ScheduleRest)
	insertDaily(t, ctx, tenant, appID, "fixed", 2, "2026-10-11", docenum.ScheduleShifted)
	// 10-12 正常工作日全员有班次：一致；排班制的人休息不计入。
	insertDaily(t, ctx, tenant, appID, "fixed", 1, "2026-10-12", docenum.ScheduleShifted)
	insertDaily(t, ctx, tenant, appID, "scheduled", 3, "2026-10-12", docenum.ScheduleRest)
	// 10-13 只有未排班记录：不计入可核对天数。
	insertDaily(t, ctx, tenant, appID, "fixed", 1, "2026-10-13", 3)
	// 其他租户与周期外的差异都不应出现。
	insertDaily(t, ctx, other, appID, "fixed", 9, "2026-10-14", docenum.ScheduleRest)
	insertDaily(t, ctx, tenant, appID, "fixed", 1, "2026-10-26", docenum.ScheduleRest)

	before := loadByDate(t, ctx, tenant)
	result, err := svc.Check(ctx, tenant, "2026-10")
	if err != nil {
		t.Fatalf("一致性校验失败：%v", err)
	}
	if result.CheckedDays != 3 {
		t.Errorf("可核对天数期望 3（10-10、10-11、10-12），实际 %d", result.CheckedDays)
	}
	if len(result.WorkButRest) != 1 || period.FormatDate(result.WorkButRest[0].WorkDate) != "2026-10-10" ||
		result.WorkButRest[0].RestMembers != 1 || result.WorkButRest[0].ShiftMembers != 1 {
		t.Fatalf("日历上班但排班休息应只有 10-10（1 人休息 1 人上班），实际 %+v", result.WorkButRest)
	}
	if len(result.RestButWork) != 1 || period.FormatDate(result.RestButWork[0].WorkDate) != "2026-10-11" ||
		result.RestButWork[0].ShiftMembers != 1 || result.RestButWork[0].Remark != "周末" {
		t.Fatalf("日历休息但排班上班应只有 10-11，实际 %+v", result.RestButWork)
	}
	after := loadByDate(t, ctx, tenant)
	if len(after) != len(before) {
		t.Fatalf("一致性校验不应改动日历：校验前 %d 行，校验后 %d 行", len(before), len(after))
	}
	for date, row := range before {
		if got := after[date]; got == nil || got.IsWork != row.IsWork || got.Remark != row.Remark {
			t.Errorf("%s 在校验后被改动：%+v → %+v", date, row, got)
		}
	}
}

// TestCheckRejectsInvalidPeriodName 校验周期名格式不对时返回 CodePeriodNameInvalid、不查库。
func TestCheckRejectsInvalidPeriodName(t *testing.T) {
	if _, err := newTestService().Check(context.Background(), 1, "2026/10"); !bizerr.Is(err, CodePeriodNameInvalid) {
		t.Fatalf("周期名格式不对应返回 CodePeriodNameInvalid，实际 %v", err)
	}
}
