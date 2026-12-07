// Package docenum 定义单据、假期台账与每日记录跨组件共用的数字枚举（design D13，2026-11-24 决策 2）。
//
// 单据类型、单据状态、假期类型、加班补偿、调休额度状态、扣减状态、排班状态在表里都是 SMALLINT，
// 取值由字典维护：linapro_attend_doc_type、linapro_attend_doc_status、linapro_attend_leave_type、
// linapro_attend_ot_comp、linapro_attend_comp_grant_status、linapro_attend_deduction_status、
// linapro_attend_schedule_status。考勤组类型不是本地字典，取值直接沿用飞书考勤组的 group_type。
// 代码一律引用这里的常量，禁止散落数字字面量。
//
// 本包被判定（service/daily）、单据写入、审批同步、台账、预建与对账（service/daytask）以及
// 节假日日历的一致性校验（service/holiday）共用，因此放在 internal 下独立成包，
// 避免各组件各自定义一份再互相转换。每日记录的判定结果（上班 / 迟到的两列状态）仍是本组件私有
// 的整型枚举，留在 service/daily。
package docenum

// DocType 是单据类型（字典 linapro_attend_doc_type）。
type DocType int

const (
	// DocTypeLeave 请假：审批通过后按时间区间覆盖当日判定，按假期类型扣余额。
	DocTypeLeave DocType = 1
	// DocTypeOT 加班：不影响判定；补偿含调休时审批通过后发放调休额度。
	DocTypeOT DocType = 2
	// DocTypeFlexRest 弹性调休：只调整当日判定、不扣任何余额，被覆盖端记正常。
	DocTypeFlexRest DocType = 3
)

// CoversJudgement 报告该类型单据是否参与每日判定覆盖（请假与弹性调休）。
func (t DocType) CoversJudgement() bool {
	return t == DocTypeLeave || t == DocTypeFlexRest
}

// DocStatus 是单据状态（字典 linapro_attend_doc_status）。
type DocStatus int

const (
	// DocStatusPending 审批中：本地已写入、飞书审批未结束；属于有效单据，占用时间与额度。
	DocStatusPending DocStatus = 1
	// DocStatusApproved 已通过：属于有效单据，参与判定覆盖。
	DocStatusApproved DocStatus = 2
	// DocStatusRejected 已拒绝。
	DocStatusRejected DocStatus = 3
	// DocStatusCanceled 已撤回：审批中由发起人撤回（飞书 CANCELED）。
	DocStatusCanceled DocStatus = 4
	// DocStatusReverted 已撤销：已通过后被撤销（飞书 REVERTED），需要退还额度。
	DocStatusReverted DocStatus = 5
)

// EffectiveDocStatuses 是「有效单据」的状态集合：审批中 + 已通过（决策 11）。
// 时间重叠校验只在有效单据之间进行；已拒绝、已撤回、已撤销不算重叠。
var EffectiveDocStatuses = []int{int(DocStatusPending), int(DocStatusApproved)}

// LeaveType 是假期类型（字典 linapro_attend_leave_type）。
type LeaveType int

const (
	// LeaveAnnual 年假：按天，余额台账按入职周年一期。
	LeaveAnnual LeaveType = 1
	// LeaveSick 病假：按小时，余额台账按考勤周期一期（台账单位也是小时）。
	LeaveSick LeaveType = 2
	// LeaveComp 调休：按天，扣员工选定的那一笔调休额度。
	LeaveComp LeaveType = 3
	// LeavePersonal 事假：按小时，不扣余额。
	LeavePersonal LeaveType = 4
	// LeaveMarriage 婚假：按天，不扣余额。
	LeaveMarriage LeaveType = 5
	// LeavePaternity 陪产假：按天，不扣余额。
	LeavePaternity LeaveType = 6
)

// Unit 是假期时长的单位。
type Unit int

const (
	// UnitDay 按天，0.5 的倍数。
	UnitDay Unit = 1
	// UnitHour 按小时。
	UnitHour Unit = 2
)

// Ledger 是假期类型扣减的额度来源。
type Ledger int

const (
	// LedgerNone 不扣余额（事假、婚假、陪产假）。
	LedgerNone Ledger = 0
	// LedgerBalance 扣余额台账 leave_balance（年假、病假）。
	LedgerBalance Ledger = 1
	// LedgerCompGrant 扣调休额度 comp_grant（调休）。
	LedgerCompGrant Ledger = 2
)

// Valid 报告假期类型是否在字典取值范围内。
func (t LeaveType) Valid() bool {
	return t >= LeaveAnnual && t <= LeavePaternity
}

// Unit 返回该假期类型的时长单位（2026-11-24 用户确认，design D13 假期类型表）。
func (t LeaveType) Unit() Unit {
	if t == LeaveSick || t == LeavePersonal {
		return UnitHour
	}
	return UnitDay
}

// Ledger 返回该假期类型扣减的额度来源。
func (t LeaveType) Ledger() Ledger {
	switch t {
	case LeaveAnnual, LeaveSick:
		return LedgerBalance
	case LeaveComp:
		return LedgerCompGrant
	default:
		return LedgerNone
	}
}

// OTComp 是加班补偿方式（字典 linapro_attend_ot_comp）。
type OTComp int

const (
	// OTCompPay 加班费。
	OTCompPay OTComp = 1
	// OTCompLeave 调休：审批通过后发放调休额度。
	OTCompLeave OTComp = 2
	// OTCompBoth 两者都要：仅法定节假日加班使用，员工端不可选（决策 29）。
	OTCompBoth OTComp = 3
)

// GrantsCompLeave 报告该补偿方式是否需要发放调休额度。
func (c OTComp) GrantsCompLeave() bool {
	return c == OTCompLeave || c == OTCompBoth
}

// CompGrantStatus 是调休额度状态（字典 linapro_attend_comp_grant_status）。
//
// 「已过期」不在这里：按 status=正常 且 expire_at 早于当前日期判定（决策 25）。
type CompGrantStatus int

const (
	// CompGrantNormal 正常。
	CompGrantNormal CompGrantStatus = 1
	// CompGrantVoided 已作废：来源加班单被撤销且额度未使用时置为作废。
	CompGrantVoided CompGrantStatus = 2
)

// DeductionStatus 是请假扣减状态（字典 linapro_attend_deduction_status）。
type DeductionStatus int

const (
	// DeductionReserved 预占：提交时插入，计入余额计算，审批中的单据占住额度。
	DeductionReserved DeductionStatus = 1
	// DeductionDeducted 已扣：审批通过与扣减同事务改为已扣，同时累加额度已用。
	DeductionDeducted DeductionStatus = 2
)

// ScheduleStatus 是每日记录的排班状态（字典 linapro_attend_schedule_status）。
//
// 三者必须分开：未排班不能当成休息日，未排班不参与缺卡计算。
type ScheduleStatus int

const (
	// ScheduleShifted 有班次，正常上班。
	ScheduleShifted ScheduleStatus = 1
	// ScheduleRest 休息日，飞书排班返回 shift_id="0"。
	ScheduleRest ScheduleStatus = 2
	// ScheduleNotScheduled 未排班：飞书没有返回该日、shift_id="-1"，或 group_id="1"（未加入考勤组）。
	ScheduleNotScheduled ScheduleStatus = 3
)

// GroupType 是飞书考勤组类型，取值与飞书考勤组接口的 group_type 字段一致（design D16）。
//
// 这一组取值不来自本地字典，而是原样沿用飞书返回的 group_type；一期只有固定班制与排班制，
// 自由班次（3）不在本插件范围内，不单独定义常量。
type GroupType int

const (
	// GroupTypeFixed 固定班制：按时段上下班，节假日日历的一致性校验只统计这类考勤组的成员。
	GroupTypeFixed GroupType = 0
	// GroupTypeScheduled 排班制（主播、客服）：按天排班，排班刷新只处理这类考勤组的需打卡成员。
	GroupTypeScheduled GroupType = 2
)
