// 本文件实现周期编辑页的整周期覆盖保存（design D7）。
//
// 校验在事务外完成，全部通过才开事务；事务内固定 3 条语句，与提交的行数无关：
//  1. 带行锁读出该周期现有行（SELECT ... FOR UPDATE），同一周期的并发保存在这里排队；
//  2. 一条 DELETE 删除未出现在提交列表里的日期（硬删：表没有 deleted_at，见组件说明）；
//  3. 一条 INSERT ... ON CONFLICT (tenant_id, work_date) DO UPDATE 写入新增行与内容有变化的行。
//
// 内容没变的行不进第 3 步，updated_at 保持不变。created_at / updated_at 由 GoFrame 在写入时自动填充，
// 冲突更新只覆盖业务列与 updated_at，created_at 保持首次插入的时间。任一步失败整个事务回滚。
package holiday

import (
	"context"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// holidayUpsertSet 是冲突时覆盖的列：四个业务列与 updated_at。
var holidayUpsertSet = upsertColumnSet(
	dao.Holiday.Columns().IsWork,
	dao.Holiday.Columns().IsAttendance,
	dao.Holiday.Columns().IsStatutoryHoliday,
	dao.Holiday.Columns().Remark,
	dao.Holiday.Columns().UpdatedAt,
)

// upsertColumnSet 把列名拼成「"列"=EXCLUDED."列"」的冲突更新列表。
func upsertColumnSet(columns ...string) string {
	parts := make([]string, 0, len(columns))
	for _, column := range columns {
		parts = append(parts, `"`+column+`"=EXCLUDED."`+column+`"`)
	}
	return strings.Join(parts, ", ")
}

// Save 以 days 整周期覆盖该周期的日历。
func (s *serviceImpl) Save(ctx context.Context, tenantID int, periodName string, days []Day) (*SaveResult, error) {
	current, err := s.namedPeriod(ctx, tenantID, periodName)
	if err != nil {
		return nil, err
	}
	submitted, err := normalizeDays(current, days)
	if err != nil {
		return nil, err
	}
	result := &SaveResult{}
	err = dao.Holiday.Transaction(ctx, func(ctx context.Context, _ gdb.TX) error {
		existing, err := lockPeriodRows(ctx, tenantID, current)
		if err != nil {
			return err
		}
		plan := planSave(tenantID, existing, submitted)
		if err = deleteDates(ctx, tenantID, plan.deletes); err != nil {
			return err
		}
		if err = s.upsert(ctx, plan.upserts); err != nil {
			return err
		}
		result.Inserted, result.Updated, result.Deleted = plan.inserted, len(plan.upserts)-plan.inserted, len(plan.deletes)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// normalizedDay 是校验后的一行（以 YYYY-MM-DD 为键存放），备注已去掉首尾空白。
type normalizedDay struct {
	// isWork、isAttendance、isStatutory 是三个 0 / 1 标记。
	isWork       int
	isAttendance int
	isStatutory  int
	// remark 是备注。
	remark string
}

// normalizeDays 校验提交的行并按日期索引；任何一行不合法都整体拒绝，不开事务。
func normalizeDays(current period.Period, days []Day) (map[string]normalizedDay, error) {
	if len(days) > MaxPeriodDays {
		return nil, bizerr.NewCode(CodeTooManyDays,
			bizerr.P("max", MaxPeriodDays), bizerr.P("count", len(days)))
	}
	var (
		start = period.FormatDate(current.Start)
		end   = period.FormatDate(current.End)
		out   = make(map[string]normalizedDay, len(days))
	)
	for _, day := range days {
		date := period.FormatDate(day.WorkDate)
		// YYYY-MM-DD 可以直接按字符串比较大小。
		if date < start || date > end {
			return nil, bizerr.NewCode(CodeDateOutOfPeriod, bizerr.P("date", date),
				bizerr.P("name", current.Name), bizerr.P("start", start), bizerr.P("end", end))
		}
		if _, dup := out[date]; dup {
			return nil, bizerr.NewCode(CodeDateDuplicated, bizerr.P("date", date))
		}
		for _, flag := range []struct {
			field string
			value int
		}{
			{"是否上班", day.IsWork},
			{"计入应出勤", day.IsAttendance},
			{"法定节假日", day.IsStatutoryHoliday},
		} {
			if flag.value != flagNo && flag.value != flagYes {
				return nil, bizerr.NewCode(CodeFlagInvalid, bizerr.P("date", date), bizerr.P("field", flag.field))
			}
		}
		if day.IsStatutoryHoliday == flagYes && day.IsWork == flagYes {
			return nil, bizerr.NewCode(CodeStatutoryMustRest, bizerr.P("date", date))
		}
		remark := strings.TrimSpace(day.Remark)
		if utf8.RuneCountInString(remark) > MaxRemarkLength {
			return nil, bizerr.NewCode(CodeRemarkTooLong, bizerr.P("date", date), bizerr.P("max", MaxRemarkLength))
		}
		out[date] = normalizedDay{
			isWork:       day.IsWork,
			isAttendance: day.IsAttendance,
			isStatutory:  day.IsStatutoryHoliday,
			remark:       remark,
		}
	}
	return out, nil
}

// savePlan 是一次整周期覆盖要做的写入。
type savePlan struct {
	// deletes 是要删除的日期（YYYY-MM-DD）。
	deletes []string
	// upserts 是要插入或更新的行；前 inserted 行之外的都是更新。
	upserts []*do.Holiday
	// inserted 是 upserts 里新增行的个数。
	inserted int
}

// planSave 比较现有行与提交的行，算出删除、插入与更新；纯函数，便于单测覆盖各种组合。
//
// upserts 先放新增行、再放更新行，各自按日期升序，保证同一输入得到同一条 SQL。
func planSave(tenantID int, existing []*entity.Holiday, submitted map[string]normalizedDay) savePlan {
	var (
		plan       savePlan
		updates    []*do.Holiday
		existingBy = make(map[string]*entity.Holiday, len(existing))
	)
	for _, row := range existing {
		existingBy[period.FormatDate(row.WorkDate)] = row
	}
	for _, row := range existing {
		date := period.FormatDate(row.WorkDate)
		if _, keep := submitted[date]; !keep {
			plan.deletes = append(plan.deletes, date)
		}
	}
	for _, date := range sortedDates(submitted) {
		day := submitted[date]
		old, found := existingBy[date]
		if found && old.IsWork == day.isWork && old.IsAttendance == day.isAttendance &&
			old.IsStatutoryHoliday == day.isStatutory && old.Remark == day.remark {
			continue
		}
		row := &do.Holiday{
			TenantId:           tenantID,
			WorkDate:           date,
			IsWork:             day.isWork,
			IsAttendance:       day.isAttendance,
			IsStatutoryHoliday: day.isStatutory,
			Remark:             day.remark,
		}
		if found {
			updates = append(updates, row)
			continue
		}
		plan.upserts = append(plan.upserts, row)
	}
	plan.inserted = len(plan.upserts)
	plan.upserts = append(plan.upserts, updates...)
	return plan
}

// sortedDates 返回提交行的日期，按日期升序（YYYY-MM-DD 字符串序即日期序）。
func sortedDates(submitted map[string]normalizedDay) []string {
	dates := make([]string, 0, len(submitted))
	for date := range submitted {
		dates = append(dates, date)
	}
	sort.Strings(dates)
	return dates
}

// lockPeriodRows 在事务内带行锁读出该周期现有行。
func lockPeriodRows(ctx context.Context, tenantID int, current period.Period) ([]*entity.Holiday, error) {
	var (
		cols = dao.Holiday.Columns()
		rows []*entity.Holiday
	)
	if err := dao.Holiday.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		WhereGTE(cols.WorkDate, period.FormatDate(current.Start)).
		WhereLTE(cols.WorkDate, period.FormatDate(current.End)).
		OrderAsc(cols.WorkDate).
		LockUpdate().
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取节假日日历失败")
	}
	return rows, nil
}

// deleteDates 一条语句删除该租户的若干日期；没有要删的日期时不发语句。
func deleteDates(ctx context.Context, tenantID int, dates []string) error {
	if len(dates) == 0 {
		return nil
	}
	cols := dao.Holiday.Columns()
	if _, err := dao.Holiday.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		WhereIn(cols.WorkDate, dates).
		Delete(); err != nil {
		return gerror.Wrap(err, "删除节假日日历失败")
	}
	return nil
}

// upsertHolidays 一条 INSERT ... ON CONFLICT DO UPDATE 写入新增与改动的行；没有行时不发语句。
func upsertHolidays(ctx context.Context, rows []*do.Holiday) error {
	if len(rows) == 0 {
		return nil
	}
	cols := dao.Holiday.Columns()
	if _, err := dao.Holiday.Ctx(ctx).
		OnConflict(cols.TenantId, cols.WorkDate).
		OnDuplicate(gdb.Raw(holidayUpsertSet)).
		Save(rows); err != nil {
		return gerror.Wrap(err, "写入节假日日历失败")
	}
	return nil
}
