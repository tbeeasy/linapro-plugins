// 本文件实现日历与飞书排班的一致性校验（任务 7.4，design D7）：只列差异，不改日历也不改排班。
//
// 飞书排班不实时调接口，取自每日考勤记录的 schedule_status：预建（00:05）、排班刷新（:15 / :45）与
// 每日对账都按飞书 user_daily_shifts 写入它，按考勤组区分固定班制与排班制只需关联考勤组镜像。
// 一次分组聚合查询完成，返回行数最多「周期天数 × 2」，与员工人数无关：
//
//	SELECT d.work_date, d.schedule_status, COUNT(1)
//	FROM daily d JOIN "group" g ON g.app_id = d.app_id AND g.group_id = d.group_id
//	WHERE d.tenant_id = ? AND d.work_date BETWEEN ? AND ? AND g.group_type = 0 AND d.schedule_status IN (1, 2)
//	GROUP BY d.work_date, d.schedule_status
//
// 走每日记录的 (tenant_id, work_date, status) 索引做租户与日期范围过滤，考勤组镜像按 (app_id, group_id)
// 唯一键关联。考勤组镜像不过滤 deleted_at（Unscoped）：历史日期的考勤组之后在飞书被删除，不影响按
// 当时的排班核对，这与「按 id 取详情不过滤 deleted_at」（design D16）一致。
// 日历只读一次（同 Open 的周期区间查询），两边都按 YYYY-MM-DD 对齐。
package holiday

import (
	"context"
	"sort"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// 关联查询里两张表的别名。
const (
	// dailyAlias 是每日记录表的别名。
	dailyAlias = "d"
	// groupAlias 是考勤组镜像表的别名。
	groupAlias = "g"
)

// scheduleCountRow 是分组聚合的一行：某天某种排班状态的人数。
type scheduleCountRow struct {
	// WorkDate 是考勤日。
	WorkDate time.Time `orm:"work_date"`
	// ScheduleStatus 是排班状态。
	ScheduleStatus int `orm:"schedule_status"`
	// Members 是人数。
	Members int `orm:"members"`
}

// dayCounts 是某天固定班制成员的排班人数。
type dayCounts struct {
	// shift 是有班次的人数。
	shift int
	// rest 是休息的人数。
	rest int
}

// Check 列出该周期里日历与飞书排班不一致的日期。
func (s *serviceImpl) Check(ctx context.Context, tenantID int, periodName string) (*CheckResult, error) {
	current, err := s.namedPeriod(ctx, tenantID, periodName)
	if err != nil {
		return nil, err
	}
	calendar, err := loadPeriodRows(ctx, tenantID, current)
	if err != nil {
		return nil, err
	}
	counts, err := loadScheduleCounts(ctx, tenantID, current)
	if err != nil {
		return nil, err
	}
	return compareSchedules(current, calendar, counts), nil
}

// loadScheduleCounts 一次分组聚合查询，返回周期内每天固定班制成员的排班人数（键为 YYYY-MM-DD）。
//
// 排班状态与考勤组类型统一引用 internal/docenum：只统计「有班次 / 休息」两种状态，并按固定班制
// （docenum.GroupTypeFixed）限定考勤组，排班制不参与核对。
func loadScheduleCounts(ctx context.Context, tenantID int, current period.Period) (map[string]*dayCounts, error) {
	var (
		dailyCols = dao.Daily.Columns()
		groupCols = dao.Group.Columns()
		dailyCol  = func(column string) string { return dailyAlias + "." + column }
		groupCol  = func(column string) string { return groupAlias + "." + column }
		rows      []scheduleCountRow
	)
	err := dao.Daily.Ctx(ctx).
		As(dailyAlias).
		Unscoped().
		InnerJoin(dao.Group.Table(), groupAlias,
			groupCol(groupCols.AppId)+" = "+dailyCol(dailyCols.AppId)+" AND "+
				groupCol(groupCols.GroupId)+" = "+dailyCol(dailyCols.GroupId)).
		Fields(dailyCol(dailyCols.WorkDate), dailyCol(dailyCols.ScheduleStatus), "COUNT(1) AS members").
		Where(dailyCol(dailyCols.TenantId), tenantID).
		WhereGTE(dailyCol(dailyCols.WorkDate), period.FormatDate(current.Start)).
		WhereLTE(dailyCol(dailyCols.WorkDate), period.FormatDate(current.End)).
		WhereIn(dailyCol(dailyCols.ScheduleStatus), []int{int(docenum.ScheduleShifted), int(docenum.ScheduleRest)}).
		Where(groupCol(groupCols.GroupType), int(docenum.GroupTypeFixed)).
		Group(dailyCol(dailyCols.WorkDate), dailyCol(dailyCols.ScheduleStatus)).
		Scan(&rows)
	if err != nil {
		return nil, gerror.Wrap(err, "统计固定班制成员的飞书排班失败")
	}
	out := make(map[string]*dayCounts, len(rows))
	for _, row := range rows {
		date := period.FormatDate(period.DateOf(row.WorkDate))
		counts, ok := out[date]
		if !ok {
			counts = &dayCounts{}
			out[date] = counts
		}
		switch docenum.ScheduleStatus(row.ScheduleStatus) {
		case docenum.ScheduleShifted:
			counts.shift += row.Members
		case docenum.ScheduleRest:
			counts.rest += row.Members
		}
	}
	return out, nil
}

// compareSchedules 逐日比较日历与排班人数；纯函数，便于单测覆盖各种组合。
//
// 日历口径：有例外行时看 is_work，没有例外行就是正常工作日（上班）。只核对有排班人数的日期。
func compareSchedules(current period.Period, calendar []*entity.Holiday, counts map[string]*dayCounts) *CheckResult {
	result := &CheckResult{
		Period:      current,
		CheckedDays: len(counts),
		WorkButRest: []*Mismatch{},
		RestButWork: []*Mismatch{},
	}
	calendarBy := make(map[string]*entity.Holiday, len(calendar))
	for _, row := range calendar {
		calendarBy[period.FormatDate(period.DateOf(row.WorkDate))] = row
	}
	dates := make([]string, 0, len(counts))
	for date := range counts {
		dates = append(dates, date)
	}
	sort.Strings(dates)
	for _, date := range dates {
		var (
			day       = counts[date]
			row, isIn = calendarBy[date]
			mismatch  = &Mismatch{InCalendar: isIn, ShiftMembers: day.shift, RestMembers: day.rest}
		)
		workDate, err := time.Parse(time.DateOnly, date)
		if err != nil {
			continue
		}
		mismatch.WorkDate = workDate
		if isIn {
			mismatch.Remark = row.Remark
		}
		calendarWork := !isIn || row.IsWork == flagYes
		switch {
		case calendarWork && day.rest > 0:
			result.WorkButRest = append(result.WorkButRest, mismatch)
		case !calendarWork && day.shift > 0:
			result.RestButWork = append(result.RestButWork, mismatch)
		}
	}
	return result
}
