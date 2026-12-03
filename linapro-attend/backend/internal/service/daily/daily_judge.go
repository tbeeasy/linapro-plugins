// 本文件是本地判定：迟到、严重迟到、按缺卡计、早退、缺卡，以及晚走晚到的放宽计算。
//
// 判定口径（2026-11-23 确认）：
//   - 阈值一律取班次快照，不按 shift_id 回查镜像；
//   - 打卡时间先截到分钟再比较：09:30:59 记为 09:30（晚 0 分钟，正常），09:31:00 记为 09:31（晚 1 分钟）；
//   - 阈值是「严格大于才算」：迟到阈值为 0 表示晚 1 分钟即迟到，晚 0 分钟不算；
//   - 判断顺序按严重程度递进：迟到 → 严重迟到 → 超过「按缺卡计」记缺卡；
//   - 严重迟到、按缺卡计的迟到 / 早退阈值为 0 时视为未启用；
//   - 弹性班次（is_flexible）不参与本地计算：飞书已经按弹性规则处理了打卡时间的归属，快照只保存不判定；
//   - 判定输出的是数字状态（字典 linapro_attend_status，任务 5.9）；单据覆盖不在这里处理，
//     由 judgeRow 先换好基准与窗口再交给本文件判定（design D21）。
//
// 全部是纯函数，不碰数据库与飞书，单元测试直接覆盖。
package daily

import (
	"time"

	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// thresholds 是班次快照里的判定阈值（分钟）。
type thresholds struct {
	// lateAsLate 是迟到阈值：晚到超过它才算迟到。
	lateAsLate int
	// lateAsSeriousLate 是严重迟到阈值；为 0 表示未启用。
	lateAsSeriousLate int
	// lateAsLack 是「按缺卡计」的迟到分钟数；为 0 表示未启用。
	lateAsLack int
	// earlyAsEarly 是早退阈值：早走超过它才算早退。
	earlyAsEarly int
	// earlyAsLack 是「按缺卡计」的早走分钟数；为 0 表示未启用。
	earlyAsLack int
}

// judgeInput 是一次上下班判定的输入。
type judgeInput struct {
	// onTime / offTime 是该端的判定基准：应上班 / 应下班，已叠加晚走晚到，被单据覆盖的一端已换成单据基准。
	onTime, offTime time.Time
	// checkinWindowEnd / checkoutWindowEnd 是打卡窗口结束；上班端被单据覆盖时已按新基准重算。
	checkinWindowEnd, checkoutWindowEnd time.Time
	// checkIn / checkOut 是实际打卡时间；nil 表示没有打卡。
	checkIn, checkOut *time.Time
	// thresholds 是判定阈值。
	thresholds thresholds
	// now 是判定时刻，用于判断打卡窗口是否已关。
	now time.Time
}

// judgement 是一次上下班判定的结果。
type judgement struct {
	// in / out 是上班 / 下班判定状态；statusUndecided 表示该端还没判（窗口未关）。
	in, out checkStatus
	// lateMinutes / earlyMinutes 是迟到的实际分钟数与早走的实际分钟数，仅在判定为迟到 / 早退时给出。
	lateMinutes, earlyMinutes int
	// pending 表示还有端没判完，记录整体置为待处理。
	pending bool
}

// judge 判定上下班两端。
func judge(in judgeInput) judgement {
	var out judgement
	out.in, out.lateMinutes = judgeCheckIn(in)
	out.out, out.earlyMinutes = judgeCheckOut(in)
	out.pending = out.in == statusUndecided || out.out == statusUndecided
	return out
}

// judgeCheckIn 判定上班端，返回状态与迟到分钟数。
//
// 没有上班卡时：打卡窗口还没关就未判定（当天还没结束，先不判缺卡）；窗口关了记缺卡。
func judgeCheckIn(in judgeInput) (checkStatus, int) {
	if in.checkIn == nil {
		if in.now.Before(in.checkinWindowEnd) {
			return statusUndecided, 0
		}
		return statusLack, 0
	}
	late := minutesBetween(in.onTime, *in.checkIn)
	if late <= in.thresholds.lateAsLate {
		return statusNormal, 0
	}
	switch {
	case in.thresholds.lateAsLack > 0 && late > in.thresholds.lateAsLack:
		return statusLack, 0
	case in.thresholds.lateAsSeriousLate > 0 && late > in.thresholds.lateAsSeriousLate:
		return statusSeriousLate, late
	default:
		return statusLate, late
	}
}

// judgeCheckOut 判定下班端，返回状态与早走分钟数。
//
// 没有下班卡时：下班窗口还没关就未判定；窗口关了记缺卡。窗口关闭后没有新打卡触发重算的记录，由缺卡结算任务统一标成缺卡。
func judgeCheckOut(in judgeInput) (checkStatus, int) {
	if in.checkOut == nil {
		if in.now.Before(in.checkoutWindowEnd) {
			return statusUndecided, 0
		}
		return statusLack, 0
	}
	early := minutesBetween(*in.checkOut, in.offTime)
	if early <= in.thresholds.earlyAsEarly {
		return statusNormal, 0
	}
	if in.thresholds.earlyAsLack > 0 && early > in.thresholds.earlyAsLack {
		return statusLack, 0
	}
	return statusEarly, early
}

// checkinWindowEndFor 返回以 base 为基准的上班打卡窗口终点：base + 「按缺卡计」的迟到分钟数；
// 该阈值未启用（0）时开到应下班。
//
// 装配班次快照（base = 应上班）与上班端被单据覆盖后重算窗口（base = 单据基准，design D21）共用这一条口径。
func checkinWindowEndFor(base, shiftOff time.Time, lateAsLack int) time.Time {
	if lateAsLack > 0 {
		return base.Add(time.Duration(lateAsLack) * time.Minute)
	}
	return shiftOff
}

// minutesBetween 返回 later 相对 earlier 的整分钟数（可为负）。
//
// 判定口径是「按分钟比较」（任务 5.3）：两端都先截断到分钟再相减。
// 09:30:59 打卡截成 09:30，记晚 0 分钟（正常）；09:31:00 记晚 1 分钟（迟到）；
// 18:29:59 下班截成 18:29，记早走 1 分钟（早退）。时区偏移都是整分钟，截断不会引入误差。
func minutesBetween(earlier, later time.Time) int {
	return int(later.Truncate(time.Minute).Sub(earlier.Truncate(time.Minute)) / time.Minute)
}

// lateOnAllowance 计算晚走晚到规则给出的放宽分钟数。
//
// 规则（2026-11-23 确认）：前一天的实际下班时间比前一天应下班晚走的分钟数达到某一档
// late_off_minutes 时，当天应上班时间按该档 late_on_minutes 延后；多档都满足时取 late_on_minutes
// 最大的一档。前一天休息、未排班、没有班次快照或没有下班时间时一律不放宽。
func lateOnAllowance(
	rules []shiftsync.LateOffLateOnRule, previousCheckout, previousShiftOff *time.Time,
) int {
	if len(rules) == 0 || previousCheckout == nil || previousShiftOff == nil {
		return 0
	}
	lateOff := minutesBetween(*previousShiftOff, *previousCheckout)
	if lateOff <= 0 {
		return 0
	}
	allowance := 0
	for _, rule := range rules {
		if rule.LateOffMinutes > lateOff || rule.LateOnMinutes <= allowance {
			continue
		}
		allowance = rule.LateOnMinutes
	}
	return allowance
}
