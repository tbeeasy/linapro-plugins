// 本文件是台账的纯计算：数量按「分」比较、剩余额度、调休有效期。
//
// 数量列是 NUMERIC(8,2)，读进来是 float64。直接比较浮点会出现 0.1+0.2≠0.3 这类误差，
// 所以一律换算成「百分之一单位」的整数再比较（天与小时都只到两位小数）。
package ledger

import (
	"math"
	"time"
)

// cents 把数量换算成百分之一单位的整数，用于比较与累加。
func cents(amount float64) int64 {
	return int64(math.Round(amount * 100))
}

// remaining 返回可用数量：发放 − 已用 − 预占（预占不含本单时由调用方先减掉）。
func remaining(granted, used, reserved float64) float64 {
	return float64(cents(granted)-cents(used)-cents(reserved)) / 100
}

// enough 报告可用数量是否不少于需要的数量。
func enough(available, need float64) bool {
	return cents(available) >= cents(need)
}

// dateOf 返回某个时刻在本地时区的日期（当天 0 点），用于与 DATE 列比较。
func dateOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// compGrantPeriod 返回加班调休额度的有效期：加班日次日起 180 天（含首尾）。
//
// valid_from = 加班日 + 1；expire_at = 加班日 + 180，即从 valid_from 起数第 180 天。
func compGrantPeriod(otDate time.Time) (validFrom, expireAt time.Time) {
	day := dateOf(otDate)
	return day.AddDate(0, 0, 1), day.AddDate(0, 0, compGrantValidDays)
}
