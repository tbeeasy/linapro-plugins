// 本文件覆盖考勤周期纯函数的边界：月末、跨年、起始日不是 26、起始日为 1 的自然月退化。
package period

import (
	"testing"
	"time"
)

// date 构造一个 UTC 日期，避免测试受运行环境时区影响。
func date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// TestCalcPeriodDefaultStartDay 覆盖默认起始日 26 的月末与周期名口径。
func TestCalcPeriodDefaultStartDay(t *testing.T) {
	cases := []struct {
		name      string
		day       time.Time
		startDay  int
		wantName  string
		wantStart time.Time
		wantEnd   time.Time
	}{
		{
			name:      "周期内的一天属于结束月份",
			day:       date(2026, time.November, 27),
			startDay:  DefaultStartDay,
			wantName:  "2026-12",
			wantStart: date(2026, time.November, 26),
			wantEnd:   date(2026, time.December, 25),
		},
		{
			name:      "起始日当天属于新周期",
			day:       date(2026, time.November, 26),
			startDay:  DefaultStartDay,
			wantName:  "2026-12",
			wantStart: date(2026, time.November, 26),
			wantEnd:   date(2026, time.December, 25),
		},
		{
			name:      "起始日前一天属于上一周期",
			day:       date(2026, time.November, 25),
			startDay:  DefaultStartDay,
			wantName:  "2026-11",
			wantStart: date(2026, time.October, 26),
			wantEnd:   date(2026, time.November, 25),
		},
		{
			name:      "跨年时起始日在上一年 12 月",
			day:       date(2027, time.January, 5),
			startDay:  DefaultStartDay,
			wantName:  "2027-01",
			wantStart: date(2026, time.December, 26),
			wantEnd:   date(2027, time.January, 25),
		},
		{
			name:      "跨年边界：1 月 26 日进入新周期",
			day:       date(2027, time.January, 26),
			startDay:  DefaultStartDay,
			wantName:  "2027-02",
			wantStart: date(2027, time.January, 26),
			wantEnd:   date(2027, time.February, 25),
		},
		{
			name:      "2 月起始日 26 在平年仍可表示",
			day:       date(2026, time.March, 1),
			startDay:  DefaultStartDay,
			wantName:  "2026-03",
			wantStart: date(2026, time.February, 26),
			wantEnd:   date(2026, time.March, 25),
		},
		{
			name:      "起始日为 1 退化为自然月",
			day:       date(2026, time.November, 15),
			startDay:  1,
			wantName:  "2026-11",
			wantStart: date(2026, time.November, 1),
			wantEnd:   date(2026, time.November, 30),
		},
		{
			name:      "自然月的 2 月（平年 28 天）",
			day:       date(2026, time.February, 10),
			startDay:  1,
			wantName:  "2026-02",
			wantStart: date(2026, time.February, 1),
			wantEnd:   date(2026, time.February, 28),
		},
		{
			name:      "起始日为 15 时月中切换",
			day:       date(2026, time.November, 14),
			startDay:  15,
			wantName:  "2026-11",
			wantStart: date(2026, time.October, 15),
			wantEnd:   date(2026, time.November, 14),
		},
		{
			name:      "起始日为 28 覆盖 2 月",
			day:       date(2026, time.March, 3),
			startDay:  28,
			wantName:  "2026-03",
			wantStart: date(2026, time.February, 28),
			wantEnd:   date(2026, time.March, 27),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CalcPeriod(tc.day, tc.startDay)
			if err != nil {
				t.Fatalf("CalcPeriod 返回错误：%v", err)
			}
			if got.Name != tc.wantName {
				t.Errorf("周期名期望 %s，实际 %s", tc.wantName, got.Name)
			}
			if !got.Start.Equal(tc.wantStart) {
				t.Errorf("起始日期望 %s，实际 %s", FormatDate(tc.wantStart), FormatDate(got.Start))
			}
			if !got.End.Equal(tc.wantEnd) {
				t.Errorf("结束日期望 %s，实际 %s", FormatDate(tc.wantEnd), FormatDate(got.End))
			}
		})
	}
}

// TestCalcPeriodRejectsInvalidStartDay 校验越界起始日返回错误而不是静默回落。
func TestCalcPeriodRejectsInvalidStartDay(t *testing.T) {
	for _, startDay := range []int{0, -1, 29, 31} {
		if _, err := CalcPeriod(date(2026, time.November, 27), startDay); err == nil {
			t.Errorf("起始日 %d 应被判为非法", startDay)
		}
	}
}

// TestCalcPeriodIgnoresTimeOfDay 校验同一天的不同时刻得到同一周期。
func TestCalcPeriodIgnoresTimeOfDay(t *testing.T) {
	morning := time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC)
	evening := time.Date(2026, time.November, 27, 23, 59, 59, 0, time.UTC)
	first, err := CalcPeriod(morning, DefaultStartDay)
	if err != nil {
		t.Fatalf("CalcPeriod 返回错误：%v", err)
	}
	second, err := CalcPeriod(evening, DefaultStartDay)
	if err != nil {
		t.Fatalf("CalcPeriod 返回错误：%v", err)
	}
	if first != second {
		t.Errorf("同一天不同时刻应属于同一周期：%+v vs %+v", first, second)
	}
}

// TestCalcNamedPeriod 校验按周期名反算起止日期，与「周期名取结束月份」口径互逆。
func TestCalcNamedPeriod(t *testing.T) {
	cases := []struct {
		name      string
		period    string
		startDay  int
		wantStart time.Time
		wantEnd   time.Time
	}{
		{"默认起始日", "2026-10", DefaultStartDay, date(2026, time.September, 26), date(2026, time.October, 25)},
		{"跨年周期", "2027-01", DefaultStartDay, date(2026, time.December, 26), date(2027, time.January, 25)},
		{"起始日为 1 退化为自然月", "2026-02", 1, date(2026, time.February, 1), date(2026, time.February, 28)},
		{"起始日为 15", "2026-11", 15, date(2026, time.October, 15), date(2026, time.November, 14)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CalcNamedPeriod(tc.period, tc.startDay)
			if err != nil {
				t.Fatalf("CalcNamedPeriod 返回错误：%v", err)
			}
			if got.Name != tc.period || !got.Start.Equal(tc.wantStart) || !got.End.Equal(tc.wantEnd) {
				t.Errorf("期望 %s %s~%s，实际 %s %s~%s", tc.period, FormatDate(tc.wantStart), FormatDate(tc.wantEnd),
					got.Name, FormatDate(got.Start), FormatDate(got.End))
			}
		})
	}
	for _, bad := range []string{"", "2026-13", "2026-1", "2026/10", "2026-10-01"} {
		if _, err := CalcNamedPeriod(bad, DefaultStartDay); err == nil {
			t.Errorf("非法周期名 %q 应返回错误", bad)
		}
	}
	if _, err := CalcNamedPeriod("2026-10", 29); err == nil {
		t.Error("起始日越界应返回错误")
	}
}

// TestDateOf 校验 DateOf 只取年月日并归一到 UTC 零点，不做时区换算。
func TestDateOf(t *testing.T) {
	var (
		utcWithClock = time.Date(2026, time.November, 27, 23, 59, 59, 123456789, time.UTC)
		shanghai     = time.FixedZone("CST", 8*3600)
		newYork      = time.FixedZone("EST", -5*3600)
	)
	cases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{"带时分秒纳秒", utcWithClock, date(2026, time.November, 27)},
		// 东八区本地时间是 12-01 08:30，按该时区的年月日取，不做换算。
		{"带非 UTC 时区（东八区）", time.Date(2026, time.December, 1, 8, 30, 0, 0, shanghai), date(2026, time.December, 1)},
		// 西五区本地时间仍是 11-30，若按 UTC 换算会变成 12-01，这里必须保持本地年月日。
		{"带非 UTC 时区（西五区）", time.Date(2026, time.November, 30, 23, 30, 0, 0, newYork), date(2026, time.November, 30)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DateOf(tc.in)
			if !got.Equal(tc.want) {
				t.Errorf("期望 %s，实际 %s", tc.want.Format(time.RFC3339), got.Format(time.RFC3339))
			}
			if got.Location() != time.UTC {
				t.Errorf("时区应为 UTC，实际 %s", got.Location())
			}
			if h, m, s := got.Clock(); h != 0 || m != 0 || s != 0 {
				t.Errorf("时分秒应为 0，实际 %02d:%02d:%02d", h, m, s)
			}
			if got.Nanosecond() != 0 {
				t.Errorf("纳秒应为 0，实际 %d", got.Nanosecond())
			}
		})
	}
}
