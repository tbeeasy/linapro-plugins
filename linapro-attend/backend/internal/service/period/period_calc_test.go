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
