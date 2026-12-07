// 本文件覆盖周期列表与周期编辑页的读取（任务 7.1 / 7.2 / 7.3 的读取部分）：
//   - mergePrefill 纯函数：预填周六日、剔除已保存日期（含调休补班的周六）、按日期升序；
//   - Open 连真实 PostgreSQL：预填不落库，重复打开结果一致，只看本租户；
//   - ListPeriods 连真实 PostgreSQL：一行一个周期、按周期边界分桶、跨年首尾周期、租户隔离、起始日为 1 的自然月。
package holiday

import (
	"context"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// fakePeriods 是 period.Service 的替身：固定返回配置的起始日，周期计算仍走真实纯函数。
type fakePeriods struct {
	// startDay 是固定返回的起始日。
	startDay int
}

// StartDay 返回固定的起始日。
func (f fakePeriods) StartDay(context.Context, int) int {
	return f.startDay
}

// PeriodOf 按固定起始日计算周期。
func (f fakePeriods) PeriodOf(_ context.Context, _ int, date time.Time) period.Period {
	result, err := period.CalcPeriod(date, f.startDay)
	if err != nil {
		return period.Period{}
	}
	return result
}

// newTestService 构造默认起始日 26 的日历服务，写入步骤用生产实现。
func newTestService() *serviceImpl {
	return &serviceImpl{periods: fakePeriods{startDay: period.DefaultStartDay}, upsert: upsertHolidays}
}

// day 构造一个 UTC 日期。
func day(year int, month time.Month, dayOfMonth int) time.Time {
	return time.Date(year, month, dayOfMonth, 0, 0, 0, 0, time.UTC)
}

// insertHoliday 直接写入一行日历（读取用例不需要走整周期保存）。
func insertHoliday(t *testing.T, ctx context.Context, tenantID int, date string, isWork, isAttendance, isStatutory int, remark string) {
	t.Helper()
	if _, err := dao.Holiday.Ctx(ctx).Data(&do.Holiday{
		TenantId: tenantID, WorkDate: date, IsWork: isWork, IsAttendance: isAttendance,
		IsStatutoryHoliday: isStatutory, Remark: remark,
	}).Insert(); err != nil {
		t.Fatalf("写入日历 %s 失败：%v", date, err)
	}
}

// countHolidays 统计某租户的日历行数。
func countHolidays(t *testing.T, ctx context.Context, tenantID int) int {
	t.Helper()
	count, err := dao.Holiday.Ctx(ctx).Where(dao.Holiday.Columns().TenantId, tenantID).Count()
	if err != nil {
		t.Fatalf("统计日历行数失败：%v", err)
	}
	return count
}

// TestMergePrefill 校验预填周六日并剔除已保存的日期：调休补班的周六只出现一次且保持已保存的内容。
func TestMergePrefill(t *testing.T) {
	current, err := period.CalcNamedPeriod("2026-10", period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算周期失败：%v", err)
	}
	saved := []*Day{
		{WorkDate: day(2026, time.October, 1), IsAttendance: 1, IsStatutoryHoliday: 1, Remark: "国庆", Saved: true},
		{WorkDate: day(2026, time.October, 10), IsWork: 1, IsAttendance: 1, Remark: "国庆补班", Saved: true},
	}
	merged := mergePrefill(current, saved)

	// 2026-09-26 ~ 2026-10-25 共 10 个周六日，加上周四的 10-01，一共 11 行。
	wantDates := []string{
		"2026-09-26", "2026-09-27", "2026-10-01", "2026-10-03", "2026-10-04", "2026-10-10",
		"2026-10-11", "2026-10-17", "2026-10-18", "2026-10-24", "2026-10-25",
	}
	if len(merged) != len(wantDates) {
		t.Fatalf("期望 %d 行，实际 %d 行", len(wantDates), len(merged))
	}
	for i, want := range wantDates {
		got := merged[i]
		if period.FormatDate(got.WorkDate) != want {
			t.Fatalf("第 %d 行期望 %s，实际 %s（应按日期升序）", i, want, period.FormatDate(got.WorkDate))
		}
		switch want {
		case "2026-10-01", "2026-10-10":
			if !got.Saved {
				t.Errorf("%s 已保存，应原样返回 Saved=true", want)
			}
		default:
			if got.Saved || got.IsWork != 0 || got.IsAttendance != 0 || got.IsStatutoryHoliday != 0 || got.Remark != "" {
				t.Errorf("%s 应为预填的普通周末（备注留空），实际 %+v", want, got)
			}
		}
	}
	if merged[5].IsWork != 1 || merged[5].Remark != "国庆补班" {
		t.Errorf("调休补班的周六不应被预填成休息，实际 %+v", merged[5])
	}
}

// TestOpenDoesNotPersistAndIsRepeatable 校验打开编辑页不写库、重复打开结果一致，且只读本租户。
func TestOpenDoesNotPersistAndIsRepeatable(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		other  = testdb.Tenant(t, ctx)
		svc    = newTestService()
	)
	insertHoliday(t, ctx, tenant, "2026-10-10", 1, 1, 0, "国庆补班")
	insertHoliday(t, ctx, other, "2026-10-12", 0, 0, 0, "别的租户")

	first, err := svc.Open(ctx, tenant, "2026-10")
	if err != nil {
		t.Fatalf("打开周期失败：%v", err)
	}
	second, err := svc.Open(ctx, tenant, "2026-10")
	if err != nil {
		t.Fatalf("再次打开周期失败：%v", err)
	}
	if got := countHolidays(t, ctx, tenant); got != 1 {
		t.Fatalf("打开编辑页不应写库，期望 1 行，实际 %d 行", got)
	}
	if period.FormatDate(first.Period.Start) != "2026-09-26" || period.FormatDate(first.Period.End) != "2026-10-25" {
		t.Errorf("周期区间期望 2026-09-26 ~ 2026-10-25，实际 %s ~ %s",
			period.FormatDate(first.Period.Start), period.FormatDate(first.Period.End))
	}
	if len(first.Days) != 10 || len(second.Days) != len(first.Days) {
		t.Fatalf("10 个周六日（其中 10-10 已保存为补班）应得 10 行，实际 %d / %d", len(first.Days), len(second.Days))
	}
	savedCount := 0
	for i, got := range first.Days {
		if *got != *second.Days[i] {
			t.Errorf("第 %d 行两次打开不一致：%+v vs %+v", i, got, second.Days[i])
		}
		if period.FormatDate(got.WorkDate) == "2026-10-12" {
			t.Errorf("不应读到其他租户的日期 2026-10-12")
		}
		if got.Saved {
			savedCount++
		}
	}
	if savedCount != 1 {
		t.Errorf("只有 10-10 已保存，实际已保存 %d 行", savedCount)
	}

	if _, err = svc.Open(ctx, tenant, "2026-1"); !bizerr.Is(err, CodePeriodNameInvalid) {
		t.Errorf("非法周期名应返回 CodePeriodNameInvalid，实际 %v", err)
	}
}

// TestListPeriodsBucketsByPeriod 校验一行一个周期、按周期边界分桶计数、首尾跨年周期与租户隔离。
func TestListPeriodsBucketsByPeriod(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		other  = testdb.Tenant(t, ctx)
		svc    = newTestService()
	)
	// 2026-01 周期从 2025-12-26 开始：上一年的 12-27 属于本年第一个周期。
	insertHoliday(t, ctx, tenant, "2025-12-27", 0, 0, 0, "周末")
	insertHoliday(t, ctx, tenant, "2025-12-25", 0, 0, 0, "上一年 12 月周期，不计入")
	// 2026-10 周期（09-26 ~ 10-25）：首尾两天、一个法定节假日、一个补班。
	insertHoliday(t, ctx, tenant, "2026-09-26", 0, 0, 0, "周末")
	insertHoliday(t, ctx, tenant, "2026-10-01", 0, 1, 1, "国庆")
	insertHoliday(t, ctx, tenant, "2026-10-10", 1, 1, 0, "国庆补班")
	insertHoliday(t, ctx, tenant, "2026-10-25", 0, 0, 0, "周末")
	// 10-26 已经属于 2026-11 周期。
	insertHoliday(t, ctx, tenant, "2026-10-26", 0, 0, 0, "周末")
	// 12-26 属于 2027-01 周期，不在 2026 年的列表里。
	insertHoliday(t, ctx, tenant, "2026-12-26", 0, 0, 0, "周末")
	// 其他租户同一周期的行不计入。
	insertHoliday(t, ctx, other, "2026-10-03", 0, 0, 0, "别的租户")

	list, err := svc.ListPeriods(ctx, tenant, 2026)
	if err != nil {
		t.Fatalf("列出周期失败：%v", err)
	}
	if len(list) != 12 {
		t.Fatalf("一年应有 12 个周期，实际 %d", len(list))
	}
	byName := make(map[string]*PeriodSummary, len(list))
	for i, summary := range list {
		want := time.Date(2026, time.Month(i+1), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
		if summary.Period.Name != want {
			t.Fatalf("第 %d 个周期期望 %s，实际 %s（应按周期名升序）", i, want, summary.Period.Name)
		}
		byName[summary.Period.Name] = summary
	}
	if got := byName["2026-01"]; got.Days != 1 || period.FormatDate(got.Period.Start) != "2025-12-26" {
		t.Errorf("2026-01 周期应从 2025-12-26 开始并只含 1 天，实际 %+v", got)
	}
	if got := byName["2026-10"]; got.Days != 4 || got.RestDays != 3 || got.WorkDays != 1 || got.StatutoryDays != 1 {
		t.Errorf("2026-10 周期期望 4 天（休 3、补班 1、法定 1），实际 %+v", got)
	}
	if got := byName["2026-11"]; got.Days != 1 {
		t.Errorf("10-26 应计入 2026-11 周期，实际 %+v", got)
	}
	if got := byName["2026-12"]; got.Days != 0 {
		t.Errorf("12-26 属于 2027-01 周期，2026-12 应为 0 天，实际 %+v", got)
	}

	natural := &serviceImpl{periods: fakePeriods{startDay: 1}, upsert: upsertHolidays}
	months, err := natural.ListPeriods(ctx, tenant, 2026)
	if err != nil {
		t.Fatalf("起始日为 1 时列出周期失败：%v", err)
	}
	if got := months[9]; period.FormatDate(got.Period.Start) != "2026-10-01" || got.Days != 4 {
		t.Errorf("起始日为 1 时 2026-10 应为自然月 10-01 ~ 10-31 且含 10-01/10-10/10-25/10-26 共 4 天，实际 %+v", got)
	}

	for _, year := range []int{MinYear - 1, MaxYear + 1} {
		if _, err = svc.ListPeriods(ctx, tenant, year); !bizerr.Is(err, CodeYearInvalid) {
			t.Errorf("年份 %d 应返回 CodeYearInvalid，实际 %v", year, err)
		}
	}
}
