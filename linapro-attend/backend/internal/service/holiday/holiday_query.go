// 本文件实现周期列表与周期编辑页的读取：日历只按周期区间查询，预填周六日在内存里完成、不写库。
//
// 两个读取入口各只查 1 次库：
//   - ListPeriods 按全年 12 个周期合起来的区间取 (work_date, is_work, is_statutory_holiday) 投影，
//     在内存里按周期分桶计数；
//   - Open 按周期区间取全部列，再补上未保存的周六日。
//
// 两条查询都走 uk_plugin_linapro_attend_holiday_date (tenant_id, work_date) 的范围扫描。
// 日期参数一律以 YYYY-MM-DD 字符串传给数据库，避免 time.Time 带时区导致 DATE 比较差一天。
package holiday

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// 布尔标记的取值。
const (
	// flagNo 表示否。
	flagNo = 0
	// flagYes 表示是。
	flagYes = 1
)

// monthsPerYear 是一年的周期数：周期名取结束月份，一年正好 12 个。
const monthsPerYear = 12

// ListPeriods 按年返回 12 个周期及其例外日期计数。
func (s *serviceImpl) ListPeriods(ctx context.Context, tenantID, year int) ([]*PeriodSummary, error) {
	if year < MinYear || year > MaxYear {
		return nil, bizerr.NewCode(CodeYearInvalid,
			bizerr.P("year", year), bizerr.P("min", MinYear), bizerr.P("max", MaxYear))
	}
	startDay := s.periods.StartDay(ctx, tenantID)
	summaries := make([]*PeriodSummary, 0, monthsPerYear)
	byName := make(map[string]*PeriodSummary, monthsPerYear)
	for month := time.January; month <= time.December; month++ {
		current, err := period.CalcPeriod(time.Date(year, month, 1, 0, 0, 0, 0, time.UTC), startDay)
		if err != nil {
			return nil, gerror.Wrapf(err, "计算 %d-%02d 周期失败", year, month)
		}
		summary := &PeriodSummary{Period: current}
		summaries = append(summaries, summary)
		byName[current.Name] = summary
	}

	var (
		cols = dao.Holiday.Columns()
		rows []*entity.Holiday
	)
	if err := dao.Holiday.Ctx(ctx).
		Fields(cols.WorkDate, cols.IsWork, cols.IsStatutoryHoliday).
		Where(cols.TenantId, tenantID).
		WhereGTE(cols.WorkDate, period.FormatDate(summaries[0].Period.Start)).
		WhereLTE(cols.WorkDate, period.FormatDate(summaries[monthsPerYear-1].Period.End)).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取节假日日历失败")
	}
	for _, row := range rows {
		owner, err := period.CalcPeriod(period.DateOf(row.WorkDate), startDay)
		if err != nil {
			return nil, gerror.Wrapf(err, "计算 %s 所在周期失败", period.FormatDate(row.WorkDate))
		}
		summary, ok := byName[owner.Name]
		if !ok {
			continue
		}
		summary.Days++
		if row.IsWork == flagYes {
			summary.WorkDays++
		} else {
			summary.RestDays++
		}
		if row.IsStatutoryHoliday == flagYes {
			summary.StatutoryDays++
		}
	}
	return summaries, nil
}

// Open 返回周期编辑页的明细（已保存的行加预填的周六日）。
func (s *serviceImpl) Open(ctx context.Context, tenantID int, periodName string) (*PeriodDays, error) {
	current, err := s.namedPeriod(ctx, tenantID, periodName)
	if err != nil {
		return nil, err
	}
	saved, err := loadPeriodRows(ctx, tenantID, current)
	if err != nil {
		return nil, err
	}
	days := make([]*Day, 0, len(saved))
	for _, row := range saved {
		days = append(days, dayOfRow(row))
	}
	return &PeriodDays{Period: current, Days: mergePrefill(current, days)}, nil
}

// namedPeriod 按租户起始日计算周期名对应的周期；周期名不合法时返回 CodePeriodNameInvalid。
func (s *serviceImpl) namedPeriod(ctx context.Context, tenantID int, periodName string) (period.Period, error) {
	current, err := period.CalcNamedPeriod(periodName, s.periods.StartDay(ctx, tenantID))
	if err != nil {
		return period.Period{}, bizerr.WrapCode(err, CodePeriodNameInvalid, bizerr.P("name", periodName))
	}
	return current, nil
}

// loadPeriodRows 读取某租户某周期内已保存的全部行，按日期升序。
func loadPeriodRows(ctx context.Context, tenantID int, current period.Period) ([]*entity.Holiday, error) {
	var (
		cols = dao.Holiday.Columns()
		rows []*entity.Holiday
	)
	if err := dao.Holiday.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		WhereGTE(cols.WorkDate, period.FormatDate(current.Start)).
		WhereLTE(cols.WorkDate, period.FormatDate(current.End)).
		OrderAsc(cols.WorkDate).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取节假日日历失败")
	}
	return rows, nil
}

// mergePrefill 在已保存的行之外补上周期内未保存的周六日，按日期升序返回。
//
// 已保存的日期（无论是休息、法定节假日还是调休补班）一律不再预填：调休补班的周六已经存成
// is_work=1，再预填一行休息就会让同一天出现两行，保存时也会被判为重复。
func mergePrefill(current period.Period, saved []*Day) []*Day {
	savedDates := make(map[string]*Day, len(saved))
	for _, day := range saved {
		savedDates[period.FormatDate(day.WorkDate)] = day
	}
	merged := make([]*Day, 0, len(saved)+10)
	for day := current.Start; !day.After(current.End); day = day.AddDate(0, 0, 1) {
		if existing, ok := savedDates[period.FormatDate(day)]; ok {
			merged = append(merged, existing)
			continue
		}
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			// 预填行是普通周末：不上班、不计入应出勤、不是法定节假日（design D7）；
			// 备注留空，由 HR 按需填写节日名（2026-12-07 FB-3）。
			merged = append(merged, &Day{
				WorkDate:           day,
				IsWork:             flagNo,
				IsAttendance:       flagNo,
				IsStatutoryHoliday: flagNo,
			})
		}
	}
	return merged
}

// dayOfRow 把库里的一行投影成 Day（Saved=true），日期归一到 UTC 零点与周期口径一致。
func dayOfRow(row *entity.Holiday) *Day {
	return &Day{
		WorkDate:           period.DateOf(row.WorkDate),
		IsWork:             row.IsWork,
		IsAttendance:       row.IsAttendance,
		IsStatutoryHoliday: row.IsStatutoryHoliday,
		Remark:             row.Remark,
		Saved:              true,
	}
}
