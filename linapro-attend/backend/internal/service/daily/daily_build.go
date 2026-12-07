// 本文件把「排班」「班次快照」「飞书归属」拆成两条互不越界的写入路径（design D22，任务 8.4f）：
//
//   - 预建装配（buildPrebuildRow）：排班三态 + 班次快照 + 初值，只用于插入新行，绝不覆盖已有行；
//   - 归属写入（applyAttribution）：只写上下班卡 id、打卡时间、外勤标记与备注，改不到班次快照。
//
// 判定（judgeRow）两条路径共用，只读本行快照、前一天记录与已通过单据，保证口径一致。
//
// 排班的三种状态分开处理（spec「排班的三种状态」）：
//   - 有班次：写班次快照，两端未判定、记录待处理。班次镜像查不到时按 id 调飞书补进镜像再建；
//     补不到就不建这一行（也不再写「有班次 id、没有快照」的记录，那种记录永远无法结算）；
//   - 休息日：飞书 shift_id="0"，两端记休息、已完成；
//   - 未排班：飞书没返回该日、shift_id="-1"，或 group_id="1"（未加入考勤组），两端记未排班、
//     已完成，不能当成休息日。
//
// 排到飞书的默认班次 "9" 时不建、不改这一行，只告警请 HR 修改排班（告警不去重，一直报到改完）。
//
// 判定一律读本表快照列，不按 shift_id 回查镜像：考勤组与班次在飞书侧被删除重建后 id 全变。
package daily

import (
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// 判定备注：写入 remark 列，供管理端与每日对账定位「为什么这一天还没判」。
const (
	// remarkFlowMissing 表示 user_tasks 引用的打卡流水本地没有，user_tasks 也没带出完整流水对象，
	// 无法补写。「班次镜像缺失」不再是一种备注：班次补不到时不建行（design D22）。
	remarkFlowMissing = "打卡流水缺失"
)

// defaultShiftID 是飞书的「默认班次」id。它不在班次列表里，排到它时不建、不改并告警。
const defaultShiftID = "9"

// notInGroupID 是飞书的「未加入考勤组」group_id。
const notInGroupID = "1"

// restShiftID 是飞书的「休息日」shift_id。
const restShiftID = "0"

// noShiftID 是飞书的「未排班」shift_id。
const noShiftID = "-1"

// scheduleOf 返回该考勤日的排班状态与该日的班次 id。
//
// 判断顺序固定：先看是否未加入考勤组，再看休息日与未排班的特殊取值，其余都算有班次。
// 顺序不能反：未加入考勤组时 shift_id 可能是 "9"，不能被当成有班次。
func scheduleOf(groupID, shiftID string) (docenum.ScheduleStatus, string) {
	if groupID == notInGroupID {
		return docenum.ScheduleNotScheduled, shiftID
	}
	switch shiftID {
	case restShiftID:
		return docenum.ScheduleRest, shiftID
	case "", noShiftID:
		return docenum.ScheduleNotScheduled, shiftID
	default:
		return docenum.ScheduleShifted, shiftID
	}
}

// scheduleOfTask 从 user_tasks 结果取排班状态；飞书没返回该日时记未排班。
func scheduleOfTask(task *larkattend.UserTask) (docenum.ScheduleStatus, string) {
	if task == nil {
		return docenum.ScheduleNotScheduled, ""
	}
	return scheduleOf(task.GroupID, task.ShiftID)
}

// cardsOf 返回飞书归属的上班卡与下班卡 record_id。
//
// 只取正常班段（task_shift_type=0）：一期没有加班班段，加班时段不参与考核判定。
// 多段正常班段时取第一段；没有正常班段时两端都为空（等同于没有打卡）。
func cardsOf(task *larkattend.UserTask) (in, out string) {
	if task == nil {
		return "", ""
	}
	for i := range task.Tasks {
		if task.Tasks[i].TaskShiftType != 0 {
			continue
		}
		return task.Tasks[i].CheckInRecordID, task.Tasks[i].CheckOutRecordID
	}
	return "", ""
}

// cardRecordsOf 返回飞书随 user_tasks 一起给出的两端完整流水对象（可能为 nil）。
//
// 用途：本地流水表缺这个 record_id 时按它补一条流水（design D22 ③）。
func cardRecordsOf(task *larkattend.UserTask) (in, out *larkattend.UserFlow) {
	if task == nil {
		return nil, nil
	}
	for i := range task.Tasks {
		if task.Tasks[i].TaskShiftType != 0 {
			continue
		}
		return task.Tasks[i].CheckInRecord, task.Tasks[i].CheckOutRecord
	}
	return nil, nil
}

// dayStart 返回该日期在本地时区的 0 点。
//
// 时区口径统一用本地时区：班次时间按本地时区展开，"27:00" 就是次日 03:00（design D16）。
func dayStart(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
}

// buildPrebuildRow 装配一条待插入的每日记录：排班状态、班次快照与初值。
//
// 只用于「按人预建」的新行，因此不写任何归属列，也不判定：有班次时两端未判定、记录待处理，
// 等归属 worker 或窗口关闭结算收尾。shift 只在有班次时需要，由调用方保证已取到镜像行。
func buildPrebuildRow(
	input PrebuildInput, status docenum.ScheduleStatus, shiftID string, shift *entity.Shift, now time.Time,
) *do.Daily {
	row := &do.Daily{
		TenantId:       input.TenantID,
		AppId:          input.AppID,
		EmpId:          input.EmpID,
		WorkDate:       input.WorkDate,
		ScheduleStatus: int(status),
		GroupId:        input.GroupID,
		ShiftId:        shiftID,
		Status:         int(processDone),
		// 判定与覆盖列显式写初值：DO 的 nil 字段会被 ORM 跳过，显式赋值才能保证整行覆盖（任务 5.6）。
		CheckInStatus:     int(statusUndecided),
		CheckOutStatus:    int(statusUndecided),
		LateMinutes:       0,
		EarlyMinutes:      0,
		CheckInLeaveType:  int(coverNone),
		CheckOutLeaveType: int(coverNone),
		RecalculatedAt:    &now,
	}
	switch status {
	case docenum.ScheduleNotScheduled:
		row.CheckInStatus = int(statusNotScheduled)
		row.CheckOutStatus = int(statusNotScheduled)
		return row
	case docenum.ScheduleRest:
		row.CheckInStatus = int(statusRest)
		row.CheckOutStatus = int(statusRest)
		return row
	default:
		row.Status = int(processPending)
		fillSnapshot(row, shift, input.WorkDate)
		return row
	}
}

// applyAttribution 把飞书归属的上下班卡写进记录，返回 true 表示引用的流水本地缺失。
//
// 只碰归属列（design D22「谁可以改哪些列」）：上下班卡 id、打卡时间、外勤标记与备注，
// 班次快照、班次 id、应上下班时间一律不动。两个时间与外勤标记每次都显式赋值（含零值），
// 保证上一轮有卡、这一轮没卡时能被清空。
func applyAttribution(row *do.Daily, task *larkattend.UserTask, flows map[string]*entity.Flow) (flowMissing bool) {
	inID, outID := cardsOf(task)
	row.CheckInRecordId = inID
	row.CheckOutRecordId = outID
	row.CheckInTime = nil
	row.CheckOutTime = nil
	row.CheckInIsField = 0
	row.CheckOutIsField = 0
	for _, card := range []struct {
		recordID string
		set      func(flow *entity.Flow)
	}{
		{recordID: inID, set: func(flow *entity.Flow) {
			row.CheckInTime = flow.CheckTime
			row.CheckInIsField = flow.IsField
		}},
		{recordID: outID, set: func(flow *entity.Flow) {
			row.CheckOutTime = flow.CheckTime
			row.CheckOutIsField = flow.IsField
		}},
	} {
		if card.recordID == "" {
			continue
		}
		flow, found := flows[card.recordID]
		if !found {
			flowMissing = true
			continue
		}
		card.set(flow)
	}
	if flowMissing {
		row.Remark = remarkFlowMissing
		return true
	}
	row.Remark = ""
	return false
}

// judgeRow 在已写好班次快照的记录上完成判定：晚走晚到放宽 → 单据覆盖 → 上下班判定，结果写回 row。
//
// 预建不判定，判定只发生在「刷新归属」「刷新排班快照」「审批后重算」三条路径上，三者共用这一段，
// 保证口径完全一致（2026-11-24 决策 5：重算不得另写判定）。输入只来自班次快照、前一天记录与单据：
//   - previous 是前一天的每日记录（晚走晚到要读它的实际下班时间与应下班时间），nil 表示没有；
//   - docs 是该员工已通过的请假 / 弹性调休单据，按开始时间升序。
//
// 覆盖口径见 daily_cover.go（design D21，任务 5.9）：被覆盖的一端仍按打卡判定，只是基准换成单据基准；
// 上班端被覆盖时上班窗口终点按新基准重算；整天覆盖两端记正常、不要求打卡。覆盖类型与单据号
// 与判定状态并存写回。
//
// 调用前 row 的判定相关列必须是「未判定」初值（状态 0、分钟数 0、覆盖类型 0、单据号空、
// 处理状态已完成）；本函数只在判定未完成时把状态改为待处理。
func judgeRow(
	row *do.Daily, snapshot shiftSnapshot, previous *entity.Daily, docs []*entity.Document, empID int64, now time.Time,
) {
	// 晚走晚到：前一天的实际下班时间满足规则时，当天应上班时间延后（任务 5.3）。
	rules := shiftsync.DecodeLateOffLateOn(snapshot.lateOffLateOnRule)
	allowedOn := snapshot.onTime.Add(time.Duration(lateOnAllowance(rules, previousCheckout(previous), previousShiftOff(previous))) * time.Minute)

	cover := applyCoverage(docs, coverInput{
		shiftOn:   snapshot.onTime,
		shiftOff:  snapshot.offTime,
		allowedOn: allowedOn,
		rests:     snapshot.rests,
		empID:     empID,
	})
	row.CheckInLeaveType = int(cover.in.kind)
	row.CheckOutLeaveType = int(cover.out.kind)
	row.CheckInDocNo = cover.in.docNo
	row.CheckOutDocNo = cover.out.docNo
	if cover.full {
		row.CheckInStatus = int(statusNormal)
		row.CheckOutStatus = int(statusNormal)
		return
	}

	input := judgeInput{
		onTime:            allowedOn,
		offTime:           snapshot.offTime,
		checkinWindowEnd:  snapshot.checkinWindowEnd,
		checkoutWindowEnd: snapshot.checkoutWindowEnd,
		checkIn:           timeOf(row.CheckInTime),
		checkOut:          timeOf(row.CheckOutTime),
		thresholds:        snapshot.thresholds,
		now:               now,
	}
	if cover.in.covered() {
		// 基准已与晚走晚到取较晚者；窗口终点随新基准后移，避免员工还在请假就被判缺卡。
		input.onTime = cover.in.base
		input.checkinWindowEnd = checkinWindowEndFor(cover.in.base, snapshot.offTime, snapshot.thresholds.lateAsLack)
	}
	if cover.out.covered() {
		input.offTime = cover.out.base
	}
	verdict := judge(input)
	applyVerdict(row, verdict)
	if verdict.pending {
		row.Status = int(processPending)
	}
}

// shiftSnapshot 是判定要用到的班次快照，除写回列外还带上几个只在判定里用到的值。
type shiftSnapshot struct {
	// onTime / offTime 是应上班 / 应下班时间，同日 0 点起算、可跨天。
	onTime, offTime time.Time
	// checkinWindowEnd / checkoutWindowEnd 是打卡窗口结束，用于判断「窗口还没关、先不判」。
	checkinWindowEnd, checkoutWindowEnd time.Time
	// thresholds 是判定阈值。
	thresholds thresholds
	// lateOffLateOnRule 是晚走晚到规则原值（JSON）。
	lateOffLateOnRule string
	// rests 是休息段（绝对时间），单据边界落在休息段内时推到休息段另一端（design D21）。
	rests []restWindow
}

// fillSnapshot 把班次镜像写进每日记录的快照列，并返回判定所需的快照值。
//
// 窗口口径：
//   - 上班窗口起点 = 应上班 − 提前量；
//   - 上班窗口终点 = 应上班 + 「按缺卡计」的迟到分钟数；该阈值未启用（0）时开到应下班；
//   - 下班窗口起点 = 应下班；终点 = 应下班 + 延后量。
//
// 窗口只用于判断「该端是否还有机会打卡」，不参与迟到早退本身的计算。
func fillSnapshot(row *do.Daily, shift *entity.Shift, workDate time.Time) shiftSnapshot {
	var (
		base = dayStart(workDate)
		// minute 是分钟换算，避免在下面反复写 time.Minute。
		minute       = time.Minute
		onTime       = base.Add(time.Duration(shift.OnMinutes) * minute)
		offTime      = base.Add(time.Duration(shift.OffMinutes) * minute)
		checkinStart = onTime.Add(-time.Duration(shift.OnAdvanceMinutes) * minute)
		checkinEnd   = checkinWindowEndFor(onTime, offTime, shift.LateMinutesAsLack)
		checkoutEnd  = offTime.Add(time.Duration(shift.OffDelayMinutes) * minute)
	)

	row.ShiftName = shift.ShiftName
	row.ShiftOnTime = &onTime
	row.ShiftOffTime = &offTime
	row.CheckinWindowStart = &checkinStart
	row.CheckinWindowEnd = &checkinEnd
	row.CheckoutWindowStart = &offTime
	row.CheckoutWindowEnd = &checkoutEnd
	row.RestSegments = shift.RestSegments
	row.LateMinutesAsLate = shift.LateMinutesAsLate
	row.LateMinutesAsSeriousLate = shift.LateMinutesAsSeriousLate
	row.LateMinutesAsLack = shift.LateMinutesAsLack
	row.EarlyMinutesAsEarly = shift.EarlyMinutesAsEarly
	row.EarlyMinutesAsLack = shift.EarlyMinutesAsLack
	row.IsFlexible = shift.IsFlexible
	row.FlexibleMinutes = shift.FlexibleMinutes
	row.LateOffLateOnRule = shift.LateOffLateOnRule

	return shiftSnapshot{
		onTime:            onTime,
		offTime:           offTime,
		checkinWindowEnd:  checkinEnd,
		checkoutWindowEnd: checkoutEnd,
		thresholds: thresholds{
			lateAsLate:        shift.LateMinutesAsLate,
			lateAsSeriousLate: shift.LateMinutesAsSeriousLate,
			lateAsLack:        shift.LateMinutesAsLack,
			earlyAsEarly:      shift.EarlyMinutesAsEarly,
			earlyAsLack:       shift.EarlyMinutesAsLack,
		},
		lateOffLateOnRule: shift.LateOffLateOnRule,
		rests:             restWindowsOf(shift.RestSegments, workDate),
	}
}

// clearSnapshot 清空班次快照列：当天从有班次变成休息日 / 未排班时用。
//
// upsert 只写有值的列，nil 会落成表默认值，因此这里显式置空即可把上一轮的快照擦掉。
func clearSnapshot(row *do.Daily) {
	row.ShiftName = ""
	row.ShiftOnTime = nil
	row.ShiftOffTime = nil
	row.CheckinWindowStart = nil
	row.CheckinWindowEnd = nil
	row.CheckoutWindowStart = nil
	row.CheckoutWindowEnd = nil
	row.RestSegments = ""
	row.LateMinutesAsLate = 0
	row.LateMinutesAsSeriousLate = 0
	row.LateMinutesAsLack = 0
	row.EarlyMinutesAsEarly = 0
	row.EarlyMinutesAsLack = 0
	row.IsFlexible = 0
	row.FlexibleMinutes = 0
	row.LateOffLateOnRule = ""
}

// applyVerdict 把判定状态与分钟数写回记录列。
func applyVerdict(row *do.Daily, verdict judgement) {
	row.CheckInStatus = int(verdict.in)
	row.CheckOutStatus = int(verdict.out)
	row.LateMinutes = verdict.lateMinutes
	row.EarlyMinutes = verdict.earlyMinutes
}

// previousCheckout 返回前一天记录的实际下班时间；没有记录时返回 nil。
func previousCheckout(previous *entity.Daily) *time.Time {
	if previous == nil {
		return nil
	}
	return previous.CheckOutTime
}

// previousShiftOff 返回前一天记录的应下班时间；没有记录或当天休息 / 未排班时返回 nil，
// 此时晚走晚到不放宽（任务 5.3）。
func previousShiftOff(previous *entity.Daily) *time.Time {
	if previous == nil || previous.ScheduleStatus != int(docenum.ScheduleShifted) {
		return nil
	}
	return previous.ShiftOffTime
}

// timeOf 把 DO 里的可选时间转成指针；nil 表示没有该时间。
func timeOf(value *time.Time) *time.Time {
	return value
}
