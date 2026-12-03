// 本文件实现请假与弹性调休单据对判定的覆盖（任务 5.5 / 5.9，design D21）。
//
// 口径（design D21，2026-11-25 / 2026-11-26 用户确认）：
//   - 直接读单据表 plugin_linapro_attend_document，只取已通过、类型为请假 / 弹性调休的单据
//     （数字枚举见 internal/docenum，2026-11-24 决策 2）；一批只查一次（见 daily_load.go 的 LoadDocuments）；
//   - 「覆盖」与「判定状态」是两个维度：被覆盖的一端仍要打卡，只是比较基准换成单据边界，
//     覆盖类型（请假 / 弹性调休）与单据号另列记录，与判定状态并存（例如「迟到 + 请假」）；
//   - 单据必须与原班次「应上班 ~ 应下班」有交集才参与；开始不晚于晚走晚到放宽后的应上班即覆盖上班端，
//     结束不早于应下班即覆盖下班端；同一端命中多张时取开始最早的那张；
//   - 上班端基准 = 单据结束；落在休息段内（含恰好等于休息段开始）时取该休息段结束；
//     与晚走晚到放宽后的应上班取较晚者，不相加；
//   - 下班端基准 = 单据开始；落在休息段内（含恰好等于休息段结束）时取该休息段开始；
//   - 两端都被覆盖且上班基准不早于下班基准（中间不剩工作时段）即整天覆盖：两端记正常、不要求打卡。
//     一张单据覆盖整个班次是它的特例，上午 + 下午两张单据也走这里；
//   - 依据哪张单据覆盖了该端，写进 check_in_doc_no / check_out_doc_no；重算整行覆盖，单据撤回后自然清空。
//
// 单据重叠由第 6 组在各写入口统一拦截；判定侧只做防御：每端取开始最早且命中该端的那张。
package daily

import (
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// sideCover 是单据对上班端或下班端的覆盖。
type sideCover struct {
	// kind 是覆盖该端的单据类型；coverNone 表示未覆盖。
	kind docenum.DocType
	// docNo 是覆盖该端的单据号；空串表示未覆盖。
	docNo string
	// base 是该端改用的判定基准，仅在被覆盖时有意义。
	base time.Time
}

// covered 返回该端是否被单据覆盖。
func (c sideCover) covered() bool {
	return c.kind != coverNone
}

// coverage 是单据对当天上下班两端的覆盖结果。
type coverage struct {
	// in / out 是上班端 / 下班端的覆盖。
	in, out sideCover
	// full 为 true 表示整天覆盖：两端都被覆盖且中间不剩工作时段，两端记正常、不要求打卡。
	full bool
}

// coverInput 是覆盖计算的输入，全部来自班次快照与晚走晚到结果。
type coverInput struct {
	// shiftOn / shiftOff 是原班次的应上班 / 应下班，用于判断单据与班次是否有交集。
	shiftOn, shiftOff time.Time
	// allowedOn 是晚走晚到放宽后的应上班；没有放宽时等于 shiftOn。
	allowedOn time.Time
	// rests 是当天的休息段（绝对时间），用于把落在休息段内的单据边界推到休息段另一端。
	rests []restWindow
	// empID 是员工 id，防御性过滤别人的单据。
	empID int64
}

// restWindow 是一段休息区间的绝对时间，左闭右闭由调用方按场景解释。
type restWindow struct {
	// start / end 是休息开始 / 结束。
	start, end time.Time
}

// restWindowsOf 把休息段快照（JSON）展开成考勤日的绝对时间。
//
// 休息段的分钟偏移相对考勤日 0 点，可超过 24 点（跨天班的夜间休息），与应上班 / 应下班的展开方式一致。
// 快照为空或格式非法时返回 nil，此时单据边界不做休息段调整。
func restWindowsOf(raw string, workDate time.Time) []restWindow {
	spans := shiftsync.DecodeRestSegments(raw)
	if len(spans) == 0 {
		return nil
	}
	base := dayStart(workDate)
	windows := make([]restWindow, 0, len(spans))
	for _, span := range spans {
		windows = append(windows, restWindow{
			start: base.Add(time.Duration(span.StartMinutes) * time.Minute),
			end:   base.Add(time.Duration(span.EndMinutes) * time.Minute),
		})
	}
	return windows
}

// actionableDocuments 返回属于该员工、起止时间齐全的单据，保持输入顺序（按开始时间升序）。
//
// 开始或结束时间缺失的单据（提单未填全，理论上不会通过本地校验）直接跳过。
func actionableDocuments(docs []*entity.Document, empID int64) []*entity.Document {
	matched := make([]*entity.Document, 0, len(docs))
	for _, doc := range docs {
		if doc.StartTime == nil || doc.EndTime == nil || doc.EmpId != empID {
			continue
		}
		matched = append(matched, doc)
	}
	return matched
}

// applyCoverage 计算当天上下班两端分别被哪张单据覆盖、各端改用的判定基准，以及是否整天覆盖。
//
// docs 必须按开始时间升序（查询已排序），每端取第一张命中的单据，即开始最早的那张。
// 同一张单据可以同时覆盖两端（例如整天请假），两端也可以分别被两张单据覆盖（例如上午请假 + 下午弹性调休）。
func applyCoverage(docs []*entity.Document, in coverInput) coverage {
	var result coverage
	for _, doc := range actionableDocuments(docs, in.empID) {
		var (
			start, end = *doc.StartTime, *doc.EndTime
			kind       = docenum.DocType(doc.DocType)
		)
		// 与原班次没有交集的单据不参与（左闭右开）。
		if !end.After(in.shiftOn) || !start.Before(in.shiftOff) {
			continue
		}
		if !result.in.covered() && !start.After(in.allowedOn) {
			result.in = sideCover{kind: kind, docNo: doc.DocNo, base: laterOf(checkInBase(end, in.rests), in.allowedOn)}
		}
		if !result.out.covered() && !end.Before(in.shiftOff) {
			result.out = sideCover{kind: kind, docNo: doc.DocNo, base: checkOutBase(start, in.rests)}
		}
	}
	result.full = result.in.covered() && result.out.covered() && !result.in.base.Before(result.out.base)
	return result
}

// checkInBase 返回上班端被覆盖后的基准：单据结束时间；落在休息段内（含恰好等于休息段开始）时取该休息段结束。
//
// 例：午休 12:30–14:00，上午请假到 12:30 → 基准 14:00；请到 13:00 → 基准 14:00；请到 11:00 → 基准 11:00。
func checkInBase(end time.Time, rests []restWindow) time.Time {
	for _, rest := range rests {
		if !end.Before(rest.start) && end.Before(rest.end) {
			return rest.end
		}
	}
	return end
}

// checkOutBase 返回下班端被覆盖后的基准：单据开始时间；落在休息段内（含恰好等于休息段结束）时取该休息段开始。
//
// 例：午休 12:30–14:00，下午请假从 14:00 开始 → 基准 12:30；从 15:00 开始 → 基准 15:00。
func checkOutBase(start time.Time, rests []restWindow) time.Time {
	for _, rest := range rests {
		if start.After(rest.start) && !start.After(rest.end) {
			return rest.start
		}
	}
	return start
}

// laterOf 返回两个时刻中较晚的一个。
//
// 晚走晚到与请假基准取较晚者、不相加（2026-11-26 用户确认）：只请到 10:00、晚走晚到推到 10:30，基准取 10:30。
func laterOf(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}
