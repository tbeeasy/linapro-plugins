// 本文件定义每日考勤记录用到的枚举：判定状态、单据覆盖类型、排班状态、处理状态。
//
// 取值必须与字典（design D13）保持一致：字典类型分别是 linapro_attend_status、
// linapro_attend_doc_type（覆盖类型复用单据类型的取值）、linapro_attend_schedule_status、
// linapro_attend_process_status。代码里一律引用这里的常量，禁止散落数字字面量。
// 这些常量目前只在本组件内使用，因此保持包内可见。
//
// 单据类型与单据状态（判定覆盖要用）是数字枚举，与单据写入、审批同步共用，定义在 internal/docenum
// （2026-11-24 决策 2），本组件直接引用，不再保留包内的副本。
package daily

import "lina-plugin-linapro-attend/backend/internal/docenum"

// checkStatus 是上班端 / 下班端的判定状态，取值由字典 linapro_attend_status 定义（2026-11-25 用户确认）。
//
// 上下班不是同一套取值：上班取 正常 / 迟到 / 严重迟到 / 缺卡，下班取 正常 / 早退 / 缺卡；
// 休息 / 未排班两端写同一个值。「请假」不是判定状态，单据覆盖单独记在覆盖类型列，两者并存。
type checkStatus int

const (
	// statusUndecided 未判定：该端打卡窗口未关、还没有结论；缺卡结算只补这个值。
	statusUndecided checkStatus = 0
	// statusNormal 正常（含整天被单据覆盖的两端）。
	statusNormal checkStatus = 1
	// statusLate 迟到，仅上班端。
	statusLate checkStatus = 2
	// statusSeriousLate 严重迟到，仅上班端。
	statusSeriousLate checkStatus = 3
	// statusEarly 早退，仅下班端。
	statusEarly checkStatus = 4
	// statusLack 缺卡：没打卡与打得太晚（或走得太早）合并为同一取值，
	// 前端用打卡时间是否为空区分「未打卡」与「超过按缺卡计的阈值」。
	statusLack checkStatus = 5
	// statusRest 休息日（飞书 shift_id="0"）。
	statusRest checkStatus = 6
	// statusNotScheduled 未排班（飞书没有返回该日、shift_id="-1" 或未加入考勤组）。
	statusNotScheduled checkStatus = 7
)

// coverNone 表示该端没有被单据覆盖。覆盖类型列（check_in_leave_type / check_out_leave_type）
// 复用单据类型字典的取值：0=无、docenum.DocTypeLeave=请假、docenum.DocTypeFlexRest=弹性调休。
const coverNone docenum.DocType = 0

// scheduleStatus 是排班状态，取值由字典 linapro_attend_schedule_status 定义。
//
// 三者必须分开：未排班不能当成休息日，未排班不参与缺卡计算。
type scheduleStatus int

const (
	// scheduleShifted 有班次，正常上班。
	scheduleShifted scheduleStatus = 1
	// scheduleRest 休息日，飞书返回 shift_id="0"。
	scheduleRest scheduleStatus = 2
	// scheduleNotScheduled 未排班：飞书没有返回该日、shift_id="-1"，或 group_id="1"（未加入考勤组）。
	scheduleNotScheduled scheduleStatus = 3
)

// processStatus 是每日记录的处理状态，取值由字典 linapro_attend_process_status 定义。
//
// 每日对账按「不是已完成」判断是否重算；缺卡结算也只在待处理的记录上生效。
type processStatus int

const (
	// processPending 待处理：判定依据不完整（班次镜像缺失、引用流水缺失、打卡窗口未关），等重算。
	processPending processStatus = 0
	// processDone 已完成：本轮的判定结果可信。已完成不冻结结果，新打卡照样会整行重算。
	processDone processStatus = 1
)
