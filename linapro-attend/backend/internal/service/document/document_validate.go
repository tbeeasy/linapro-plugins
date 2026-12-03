// 本文件是单据的本地校验（任务 6.2d，design D9，决策 17、29 与 2026-11-24 开放项答复）。
//
// 全部是纯函数：输入是提交内容与「加班日是否法定节假日」，输出是规整后的输入或业务错误。
// 飞书审批不校验必填（实测空表单也能创建成功），所以这里是唯一的必填校验点。
package document

import (
	"math"
	"strings"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/docenum"
)

// validate 校验并规整一张单据的输入；statutoryHoliday 表示加班日在节假日日历中是法定节假日。
//
// 规整：法定节假日加班的补偿方式固定为「两者都要」（员工的选择不生效，决策 29）；
// 请假单按假期类型清掉不该填的那一个时长；其余类型的 LeaveType 清零。
func validate(in CreateInput, statutoryHoliday bool) (CreateInput, error) {
	in.Position = strings.TrimSpace(in.Position)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.TenantID <= 0 || in.EmpID <= 0 {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "申请人"))
	}
	if in.Position == "" {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "职务"))
	}
	if in.Reason == "" {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "事由"))
	}
	if in.StartTime.IsZero() || in.EndTime.IsZero() {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "开始时间与结束时间"))
	}
	if !in.EndTime.After(in.StartTime) {
		return in, bizerr.NewCode(CodeTimeRangeInvalid)
	}
	switch in.DocType {
	case docenum.DocTypeLeave:
		return validateLeave(in)
	case docenum.DocTypeOT:
		return validateOvertime(in, statutoryHoliday)
	case docenum.DocTypeFlexRest:
		return validateFlexRest(in)
	default:
		return in, bizerr.NewCode(CodeInvalidType)
	}
}

// validateLeave 校验请假单：时长两个控件按假期类型只填一个，调休必须选一笔额度。
func validateLeave(in CreateInput) (CreateInput, error) {
	if !in.LeaveType.Valid() {
		return in, bizerr.NewCode(CodeInvalidType)
	}
	if in.LeaveType.Unit() == docenum.UnitHour {
		if in.DurationHours <= 0 || in.DurationDays != 0 {
			return in, bizerr.NewCode(CodeDurationUnitMismatch, bizerr.P("unit", "小时"))
		}
	} else {
		if in.DurationDays <= 0 || in.DurationHours != 0 {
			return in, bizerr.NewCode(CodeDurationUnitMismatch, bizerr.P("unit", "天"))
		}
		if !halfDayMultiple(in.DurationDays) {
			return in, bizerr.NewCode(CodeDurationInvalid)
		}
	}
	if in.LeaveType == docenum.LeaveComp && in.CompGrantID <= 0 {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "调休额度"))
	}
	in.OTDate, in.OTHours, in.OTComp = time.Time{}, 0, 0
	return in, nil
}

// validateOvertime 校验加班单：加班日期必填；法定节假日固定两者都要，其余只能二选一。
//
// 加班时长（天）由表单按本地打卡汇总自动填（9.2 再定换算），这里只要求为正数。
func validateOvertime(in CreateInput, statutoryHoliday bool) (CreateInput, error) {
	if in.OTDate.IsZero() {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "加班日期"))
	}
	if in.DurationDays <= 0 {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "加班时长（天）"))
	}
	if statutoryHoliday {
		in.OTComp = docenum.OTCompBoth
	} else if in.OTComp != docenum.OTCompPay && in.OTComp != docenum.OTCompLeave {
		return in, bizerr.NewCode(CodeOTCompInvalid)
	}
	in.LeaveType, in.DurationHours, in.OTHours, in.CompGrantID = 0, 0, 0, 0
	return in, nil
}

// validateFlexRest 校验弹性调休：加班小时数为向下取整后的正整数，调休时段不超过加班时长；不扣任何额度。
func validateFlexRest(in CreateInput) (CreateInput, error) {
	if in.OTDate.IsZero() {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "加班日期"))
	}
	if in.OTHours <= 0 || in.OTHours != math.Floor(in.OTHours) {
		return in, bizerr.NewCode(CodeFieldRequired, bizerr.P("field", "加班时长（小时，取整）"))
	}
	if in.EndTime.Sub(in.StartTime) > time.Duration(in.OTHours*float64(time.Hour)) {
		return in, bizerr.NewCode(CodeFlexRestExceedsOT)
	}
	in.LeaveType, in.DurationDays, in.DurationHours, in.OTComp, in.CompGrantID = 0, 0, 0, 0, 0
	return in, nil
}

// halfDayMultiple 报告天数是否为 0.5 的正整数倍。
func halfDayMultiple(days float64) bool {
	halves := days * 2
	return days > 0 && math.Abs(halves-math.Round(halves)) < 1e-9
}
