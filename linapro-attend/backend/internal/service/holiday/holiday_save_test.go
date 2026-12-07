// 本文件覆盖整周期覆盖保存（任务 7.3）：连真实 PostgreSQL。
//   - 删除未提交的、插入新增的、只更新内容有变化的行，邻近周期与其他租户不受影响，created_at 不被覆盖；
//   - 首次打开 → 保存预填 → 再打开与保存的一致、全部已保存，重复保存不产生写入；
//   - 校验失败整体拒绝、不写库；
//   - 事务内已执行删除后写入失败，整个周期回滚到保存前（真实数据库报错，不是替身返回错误）。
package holiday

import (
	"context"
	"strings"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// loadByDate 读出某租户全部日历行，按日期索引。
func loadByDate(t *testing.T, ctx context.Context, tenantID int) map[string]*entity.Holiday {
	t.Helper()
	var rows []*entity.Holiday
	if err := dao.Holiday.Ctx(ctx).Where(dao.Holiday.Columns().TenantId, tenantID).Scan(&rows); err != nil {
		t.Fatalf("读取日历失败：%v", err)
	}
	out := make(map[string]*entity.Holiday, len(rows))
	for _, row := range rows {
		out[period.FormatDate(row.WorkDate)] = row
	}
	return out
}

// daysOf 把编辑页明细原样转成提交行（模拟前端不做修改直接保存）。
func daysOf(detail *PeriodDays) []Day {
	out := make([]Day, 0, len(detail.Days))
	for _, item := range detail.Days {
		out = append(out, *item)
	}
	return out
}

// TestSaveOverwritesWholePeriod 校验整周期覆盖：删、增、改各一行，未变的行不写，周期外与其他租户不动。
func TestSaveOverwritesWholePeriod(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		other  = testdb.Tenant(t, ctx)
		svc    = newTestService()
	)
	insertHoliday(t, ctx, tenant, "2026-10-01", 0, 1, 1, "国庆")  // 保持不变
	insertHoliday(t, ctx, tenant, "2026-10-03", 0, 0, 0, "周末")  // 改成补班
	insertHoliday(t, ctx, tenant, "2026-10-04", 0, 0, 0, "周末")  // 不提交 → 删除
	insertHoliday(t, ctx, tenant, "2026-09-25", 0, 0, 1, "中秋")  // 上一周期，不受影响
	insertHoliday(t, ctx, tenant, "2026-10-26", 0, 0, 0, "周末")  // 下一周期，不受影响
	insertHoliday(t, ctx, other, "2026-10-04", 0, 0, 0, "别的租户") // 同一天、其他租户，不受影响
	before := loadByDate(t, ctx, tenant)
	// 让「内容没变不写」可观测：updated_at 精度到微秒，等一下再保存。
	time.Sleep(20 * time.Millisecond)

	result, err := svc.Save(ctx, tenant, "2026-10", []Day{
		{WorkDate: day(2026, time.October, 1), IsAttendance: 1, IsStatutoryHoliday: 1, Remark: "国庆"},
		{WorkDate: day(2026, time.October, 3), IsWork: 1, IsAttendance: 1, Remark: "  调休上班  "},
		{WorkDate: day(2026, time.October, 2), IsAttendance: 1, IsStatutoryHoliday: 1, Remark: "国庆"},
	})
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if result.Inserted != 1 || result.Updated != 1 || result.Deleted != 1 {
		t.Fatalf("期望插入 1、更新 1、删除 1，实际 %+v", result)
	}

	after := loadByDate(t, ctx, tenant)
	if len(after) != 5 {
		t.Fatalf("保存后本租户应剩 5 行（周期内 3 行 + 周期外 2 行），实际 %d", len(after))
	}
	if _, found := after["2026-10-04"]; found {
		t.Error("未提交的 2026-10-04 应被删除")
	}
	if got := after["2026-10-02"]; got == nil || got.IsStatutoryHoliday != 1 || got.IsAttendance != 1 || got.IsWork != 0 {
		t.Errorf("新增的 2026-10-02 应为法定节假日，实际 %+v", got)
	}
	changed := after["2026-10-03"]
	if changed.IsWork != 1 || changed.IsAttendance != 1 || changed.Remark != "调休上班" {
		t.Errorf("2026-10-03 应更新为补班且备注去掉首尾空白，实际 %+v", changed)
	}
	if !changed.CreatedAt.Equal(*before["2026-10-03"].CreatedAt) {
		t.Errorf("更新不应改写 created_at：%v → %v", before["2026-10-03"].CreatedAt, changed.CreatedAt)
	}
	if !changed.UpdatedAt.After(*before["2026-10-03"].UpdatedAt) {
		t.Errorf("更新应刷新 updated_at：%v → %v", before["2026-10-03"].UpdatedAt, changed.UpdatedAt)
	}
	if !after["2026-10-01"].UpdatedAt.Equal(*before["2026-10-01"].UpdatedAt) {
		t.Errorf("内容没变的 2026-10-01 不应被写入：updated_at %v → %v",
			before["2026-10-01"].UpdatedAt, after["2026-10-01"].UpdatedAt)
	}
	for _, date := range []string{"2026-09-25", "2026-10-26"} {
		if after[date] == nil {
			t.Errorf("周期外的 %s 不应被删除", date)
		}
	}
	if got := loadByDate(t, ctx, other); got["2026-10-04"] == nil {
		t.Error("其他租户的 2026-10-04 不应被删除")
	}

	// 提交空列表表示清空该周期，周期外的行仍保留。
	cleared, err := svc.Save(ctx, tenant, "2026-10", nil)
	if err != nil || cleared.Deleted != 3 || cleared.Inserted != 0 || cleared.Updated != 0 {
		t.Fatalf("清空周期期望删除 3 行，实际 %+v %v", cleared, err)
	}
	if got := countHolidays(t, ctx, tenant); got != 2 {
		t.Errorf("清空周期后应只剩周期外的 2 行，实际 %d", got)
	}
}

// TestSaveThenReopenNoDuplicates 校验首次打开保存预填后，重复打开与保存的一致、不重复插入，重复保存无写入。
func TestSaveThenReopenNoDuplicates(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService()
	)
	first, err := svc.Open(ctx, tenant, "2026-10")
	if err != nil {
		t.Fatalf("首次打开失败：%v", err)
	}
	if len(first.Days) != 10 {
		t.Fatalf("未配置的周期应预填 10 个周六日，实际 %d", len(first.Days))
	}
	// HR 把 10-10 改成补班后保存。
	submit := daysOf(first)
	for i := range submit {
		if period.FormatDate(submit[i].WorkDate) == "2026-10-10" {
			submit[i].IsWork, submit[i].IsAttendance, submit[i].Remark = 1, 1, "国庆补班"
		}
	}
	saved, err := svc.Save(ctx, tenant, "2026-10", submit)
	if err != nil || saved.Inserted != 10 || saved.Updated != 0 || saved.Deleted != 0 {
		t.Fatalf("首次保存应插入 10 行，实际 %+v %v", saved, err)
	}

	reopened, err := svc.Open(ctx, tenant, "2026-10")
	if err != nil {
		t.Fatalf("再次打开失败：%v", err)
	}
	if len(reopened.Days) != 10 {
		t.Fatalf("再次打开不应重复出现已保存的日期，期望 10 行，实际 %d", len(reopened.Days))
	}
	for _, got := range reopened.Days {
		if !got.Saved {
			t.Errorf("再次打开时 %s 应为已保存", period.FormatDate(got.WorkDate))
		}
		if period.FormatDate(got.WorkDate) == "2026-10-10" && (got.IsWork != 1 || got.Remark != "国庆补班") {
			t.Errorf("10-10 应保持保存时的补班内容，实际 %+v", got)
		}
	}

	again, err := svc.Save(ctx, tenant, "2026-10", daysOf(reopened))
	if err != nil || again.Inserted != 0 || again.Updated != 0 || again.Deleted != 0 {
		t.Fatalf("内容不变重复保存不应产生写入，实际 %+v %v", again, err)
	}
	if got := countHolidays(t, ctx, tenant); got != 10 {
		t.Errorf("重复保存后仍应是 10 行，实际 %d", got)
	}
}

// TestSaveRejectsInvalidDays 校验任一行不合法整体拒绝、不写库。
func TestSaveRejectsInvalidDays(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService()
		valid  = Day{WorkDate: day(2026, time.October, 3), Remark: "周末"}
	)
	insertHoliday(t, ctx, tenant, "2026-10-04", 0, 0, 0, "周末")
	cases := []struct {
		name string
		days []Day
		code *bizerr.Code
	}{
		{"早于周期起始日", []Day{valid, {WorkDate: day(2026, time.September, 25)}}, CodeDateOutOfPeriod},
		{"晚于周期结束日", []Day{valid, {WorkDate: day(2026, time.October, 26)}}, CodeDateOutOfPeriod},
		{"日期重复", []Day{valid, valid}, CodeDateDuplicated},
		{"标记不是 0/1", []Day{valid, {WorkDate: day(2026, time.October, 11), IsAttendance: 2}}, CodeFlagInvalid},
		{"法定节假日又上班", []Day{valid, {WorkDate: day(2026, time.October, 1), IsWork: 1, IsStatutoryHoliday: 1}}, CodeStatutoryMustRest},
		{"备注超长", []Day{valid, {WorkDate: day(2026, time.October, 11), Remark: strings.Repeat("节", MaxRemarkLength+1)}}, CodeRemarkTooLong},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Save(ctx, tenant, "2026-10", tc.days); !bizerr.Is(err, tc.code) {
				t.Fatalf("期望 %s，实际 %v", tc.code.RuntimeCode(), err)
			}
			rows := loadByDate(t, ctx, tenant)
			if len(rows) != 1 || rows["2026-10-04"] == nil {
				t.Fatalf("校验失败不应写库，期望仍只有 2026-10-04，实际 %d 行", len(rows))
			}
		})
	}
	// 行数超过上限整体拒绝。
	many := make([]Day, 0, MaxPeriodDays+1)
	for i := 0; i <= MaxPeriodDays; i++ {
		many = append(many, Day{WorkDate: day(2026, time.October, 1+i%25)})
	}
	if _, err := svc.Save(ctx, tenant, "2026-10", many); !bizerr.Is(err, CodeTooManyDays) {
		t.Errorf("超过 %d 行应返回 CodeTooManyDays，实际 %v", MaxPeriodDays, err)
	}
	// 备注恰好 255 个字可以保存。
	if _, err := svc.Save(ctx, tenant, "2026-10", []Day{
		{WorkDate: day(2026, time.October, 11), Remark: strings.Repeat("节", MaxRemarkLength)},
	}); err != nil {
		t.Fatalf("255 字的备注应允许保存：%v", err)
	}
	if _, err := svc.Save(ctx, tenant, "2026-13", nil); !bizerr.Is(err, CodePeriodNameInvalid) {
		t.Errorf("非法周期名应返回 CodePeriodNameInvalid，实际 %v", err)
	}
}

// TestSaveRollsBackWhenWriteFails 校验删除已执行、写入时数据库报错，整个周期回滚到保存前。
//
// 写入步骤换成「把第一行备注改成 300 字再走生产写入」：数据库按 VARCHAR(255) 拒绝，错误来自真实 SQL。
func TestSaveRollsBackWhenWriteFails(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		calls  int
		svc    = &serviceImpl{
			periods: fakePeriods{startDay: period.DefaultStartDay},
			upsert: func(ctx context.Context, rows []*do.Holiday) error {
				calls++
				rows[0].Remark = strings.Repeat("x", 300)
				return upsertHolidays(ctx, rows)
			},
		}
	)
	insertHoliday(t, ctx, tenant, "2026-10-03", 0, 0, 0, "周末")
	insertHoliday(t, ctx, tenant, "2026-10-04", 0, 0, 0, "周末")
	before := loadByDate(t, ctx, tenant)

	// 提交只含 10-03（改备注）与新增的 10-10：10-04 会先被删除，随后写入失败。
	_, err := svc.Save(ctx, tenant, "2026-10", []Day{
		{WorkDate: day(2026, time.October, 3), Remark: "改了"},
		{WorkDate: day(2026, time.October, 10), IsWork: 1, IsAttendance: 1, Remark: "补班"},
	})
	if err == nil {
		t.Fatal("写入失败时 Save 应返回错误")
	}
	if calls != 1 {
		t.Fatalf("写入步骤应被调用 1 次（删除之后），实际 %d", calls)
	}
	after := loadByDate(t, ctx, tenant)
	if len(after) != 2 || after["2026-10-04"] == nil || after["2026-10-10"] != nil {
		t.Fatalf("事务应整体回滚：10-04 未被删除、10-10 未被插入，实际 %d 行", len(after))
	}
	if after["2026-10-03"].Remark != "周末" || !after["2026-10-03"].UpdatedAt.Equal(*before["2026-10-03"].UpdatedAt) {
		t.Errorf("回滚后 10-03 应保持原样，实际 %+v", after["2026-10-03"])
	}
}

// TestPlanSave 校验比较逻辑：先新增后更新、各自按日期升序，未变的行不进写入，未提交的进删除。
func TestPlanSave(t *testing.T) {
	existing := []*entity.Holiday{
		{WorkDate: day(2026, time.October, 4), Remark: "周末"},
		{WorkDate: day(2026, time.October, 3), Remark: "周末"},
		{WorkDate: day(2026, time.October, 1), IsAttendance: 1, IsStatutoryHoliday: 1, Remark: "国庆"},
	}
	submitted := map[string]normalizedDay{
		"2026-10-11": {remark: "周末"},
		"2026-10-03": {isWork: 1, isAttendance: 1, remark: "补班"},
		"2026-10-10": {remark: "周末"},
		"2026-10-01": {isAttendance: 1, isStatutory: 1, remark: "国庆"},
	}
	plan := planSave(7, existing, submitted)
	if len(plan.deletes) != 1 || plan.deletes[0] != "2026-10-04" {
		t.Errorf("应只删除 2026-10-04，实际 %v", plan.deletes)
	}
	if plan.inserted != 2 || len(plan.upserts) != 3 {
		t.Fatalf("应新增 2 行、更新 1 行，实际新增 %d、写入 %d", plan.inserted, len(plan.upserts))
	}
	wantOrder := []string{"2026-10-10", "2026-10-11", "2026-10-03"}
	for i, want := range wantOrder {
		if plan.upserts[i].WorkDate != want || plan.upserts[i].TenantId != 7 {
			t.Errorf("第 %d 行写入期望 %s（租户 7），实际 %v（租户 %v）", i, want, plan.upserts[i].WorkDate, plan.upserts[i].TenantId)
		}
	}
}
