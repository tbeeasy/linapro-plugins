// 本文件实现考勤周期的纯函数计算：只依赖入参日期与起始日，不读库、不读配置。
//
// 计算规则（design D6）：起始日 s，某天 d 落在「不晚于 d 的最近一个起始日」开始的区间，
// 到下一个起始日的前一天结束。
//   - s = 26、d = 2026-11-27 → 2026-11-26 ~ 2026-12-25，周期名 2026-12；
//   - s = 26、d = 2026-11-25 → 2026-10-26 ~ 2026-11-25，周期名 2026-11；
//   - s = 1、d = 2026-11-15 → 2026-11-01 ~ 2026-11-30，退化为自然月。
//
// 越界起始日（小于 1 或大于 28）统一回落默认值 26：大于 28 会让 2 月没有对应日期。
package period

import (
	"time"

	"github.com/gogf/gf/v2/errors/gerror"
)

// 日期与时间格式常量。
const (
	// periodNameLayout 是周期名格式：年-月。
	periodNameLayout = "2006-01"
	// dateLayout 是日期格式，用于错误信息与展示。
	dateLayout = "2006-01-02"
)

// CalcPeriod 计算 date 所在的考勤周期。
//
// startDay 超出 1~28 时按非法值处理并返回错误，由调用方决定回落默认值还是拒绝——
// 纯函数不替调用方吞掉配置错误。
func CalcPeriod(date time.Time, startDay int) (Period, error) {
	if startDay < minStartDay || startDay > maxStartDay {
		return Period{}, gerror.Newf("考勤周期起始日 %d 超出合法范围 %d~%d", startDay, minStartDay, maxStartDay)
	}
	// 统一按日期零点比较，丢弃时分秒与时区影响：周期只关心日历日期。
	day := dateStart(date)
	year, month := day.Year(), day.Month()

	startYear, startMonth := year, month
	if day.Day() < startDay {
		// 还没到这个月的起始日，周期从上一个月的起始日开始。
		startYear, startMonth = previousMonth(year, month)
	}
	start := time.Date(startYear, startMonth, startDay, 0, 0, 0, 0, time.UTC)
	// 结束日是下一个起始日的前一天，因此周期名取结束月份，而不是起始月份。
	end := time.Date(startYear, startMonth, startDay, 0, 0, 0, 0, time.UTC).
		AddDate(0, 1, 0).
		AddDate(0, 0, -1)
	return Period{
		Name:  end.Format(periodNameLayout),
		Start: start,
		End:   end,
	}, nil
}

// previousMonth 返回 year-month 的上一个月，跨年时年份减一。
func previousMonth(year int, month time.Month) (int, time.Month) {
	if month == time.January {
		return year - 1, time.December
	}
	return year, month - 1
}

// dateStart 把时间截断到当天的零点（保持原时区）。
func dateStart(value time.Time) time.Time {
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, value.Location())
}

// FormatDate 把日期格式化为 yyyy-MM-DD，供日志与展示使用。
func FormatDate(value time.Time) string {
	return value.Format(dateLayout)
}
