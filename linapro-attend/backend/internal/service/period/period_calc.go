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

// CalcNamedPeriod 按周期名（yyyy-MM，取结束月份）计算该周期的起止日期。
//
// 名为 Y-M 的周期一定包含 Y-M-01：起始日 s>1 时周期是上月 s 日至本月 s-1 日，s=1 时就是本月，
// 因此直接复用 CalcPeriod 算 Y-M-01 所在周期，不另写一套边界规则。名称格式不对或起始日越界时返回错误。
func CalcNamedPeriod(name string, startDay int) (Period, error) {
	month, err := time.Parse(periodNameLayout, name)
	if err != nil {
		return Period{}, gerror.Wrapf(err, "考勤周期名 %q 不是 yyyy-MM 格式", name)
	}
	return CalcPeriod(month, startDay)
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

// DateOf 取 date 的年月日，归一到 UTC 零点。
//
// 只认日历日期，不做时区换算：数据库 DATE 列读回来的时区取决于驱动，调用方不应把它当成某个具体时间点。
// 周期计算、日历读取与日历核对都用它把日期对齐到同一口径（design D6 / D7）。
func DateOf(date time.Time) time.Time {
	return time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
}

// FormatDate 把日期格式化为 yyyy-MM-DD，供日志与展示使用。
func FormatDate(value time.Time) string {
	return value.Format(dateLayout)
}
