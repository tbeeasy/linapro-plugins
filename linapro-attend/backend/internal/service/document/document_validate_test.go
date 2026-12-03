// 本文件覆盖单据的本地校验（任务 6.2d，design D9）：纯函数，不连库。
//
// 必填、时长两个控件按假期类型只填一个、按天须为 0.5 的倍数、弹性调休不超过加班时长、
// 加班补偿普通二选一 / 法定节假日固定两者都要。
package document

import (
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/docenum"
)

// validLeave 返回一张合法的年假单输入。
func validLeave() CreateInput {
	start := time.Date(2026, 11, 20, 9, 30, 0, 0, time.Local)
	return CreateInput{
		TenantID: 1, EmpID: 9, Position: "运营", Reason: "家事", DocType: docenum.DocTypeLeave,
		LeaveType: docenum.LeaveAnnual, StartTime: start, EndTime: start.Add(9 * time.Hour), DurationDays: 1,
	}
}

// TestValidateLeave 校验请假单的必填与时长单位。
func TestValidateLeave(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(in *CreateInput)
		want   *bizerr.Code
	}{
		{name: "职务为空", mutate: func(in *CreateInput) { in.Position = "  " }, want: CodeFieldRequired},
		{name: "事由为空", mutate: func(in *CreateInput) { in.Reason = "" }, want: CodeFieldRequired},
		{name: "结束不晚于开始", mutate: func(in *CreateInput) { in.EndTime = in.StartTime }, want: CodeTimeRangeInvalid},
		{name: "年假填了小时", mutate: func(in *CreateInput) { in.DurationDays, in.DurationHours = 0, 8 }, want: CodeDurationUnitMismatch},
		{name: "年假两个都填", mutate: func(in *CreateInput) { in.DurationHours = 8 }, want: CodeDurationUnitMismatch},
		{name: "年假不是半天倍数", mutate: func(in *CreateInput) { in.DurationDays = 1.3 }, want: CodeDurationInvalid},
		{name: "事假填了天", mutate: func(in *CreateInput) { in.LeaveType = docenum.LeavePersonal }, want: CodeDurationUnitMismatch},
		{name: "调休没选额度", mutate: func(in *CreateInput) { in.LeaveType = docenum.LeaveComp }, want: CodeFieldRequired},
		{name: "假期类型非法", mutate: func(in *CreateInput) { in.LeaveType = 99 }, want: CodeInvalidType},
		{name: "单据类型非法", mutate: func(in *CreateInput) { in.DocType = 9 }, want: CodeInvalidType},
	}
	for _, c := range cases {
		in := validLeave()
		c.mutate(&in)
		if _, err := validate(in, false); !bizerr.Is(err, c.want) {
			t.Fatalf("%s：期望 %s，实际 %v", c.name, c.want.RuntimeCode(), err)
		}
	}
	sick := validLeave()
	sick.LeaveType, sick.DurationDays, sick.DurationHours = docenum.LeaveSick, 0, 3
	if _, err := validate(sick, false); err != nil {
		t.Fatalf("病假按小时填应通过：%v", err)
	}
	if _, err := validate(validLeave(), false); err != nil {
		t.Fatalf("合法年假应通过：%v", err)
	}
}

// TestValidateOvertimeComp 校验加班补偿：普通加班二选一、选「两者都要」被拒；法定节假日固定两者都要（决策 29）。
func TestValidateOvertimeComp(t *testing.T) {
	start := time.Date(2026, 11, 22, 9, 0, 0, 0, time.Local)
	in := CreateInput{TenantID: 1, EmpID: 9, Position: "运营", Reason: "大促", DocType: docenum.DocTypeOT,
		StartTime: start, EndTime: start.Add(8 * time.Hour), OTDate: start, DurationDays: 1, OTComp: docenum.OTCompBoth}
	if _, err := validate(in, false); !bizerr.Is(err, CodeOTCompInvalid) {
		t.Fatalf("普通加班选两者都要应被拒，实际 %v", err)
	}
	in.OTComp = 0
	if _, err := validate(in, false); !bizerr.Is(err, CodeOTCompInvalid) {
		t.Fatalf("普通加班不选补偿方式应被拒，实际 %v", err)
	}
	in.OTComp = docenum.OTCompPay
	got, err := validate(in, true)
	if err != nil || got.OTComp != docenum.OTCompBoth {
		t.Fatalf("法定节假日加班补偿应固定为两者都要，实际 %v %v", got.OTComp, err)
	}
	in.OTDate = time.Time{}
	if _, err = validate(in, false); !bizerr.Is(err, CodeFieldRequired) {
		t.Fatalf("缺加班日期应被拒，实际 %v", err)
	}
}

// TestValidateFlexRest 校验弹性调休：加班小时取整、调休时长不超过加班时长。
func TestValidateFlexRest(t *testing.T) {
	start := time.Date(2026, 11, 21, 9, 30, 0, 0, time.Local)
	in := CreateInput{TenantID: 1, EmpID: 9, Position: "运营", Reason: "前一天加班", DocType: docenum.DocTypeFlexRest,
		StartTime: start, EndTime: start.Add(2 * time.Hour), OTDate: start.AddDate(0, 0, -1), OTHours: 2}
	if _, err := validate(in, false); err != nil {
		t.Fatalf("调休 2 小时、加班 2 小时应通过：%v", err)
	}
	in.EndTime = start.Add(3 * time.Hour)
	if _, err := validate(in, false); !bizerr.Is(err, CodeFlexRestExceedsOT) {
		t.Fatalf("调休 3 小时超过加班 2 小时应被拒，实际 %v", err)
	}
	in.EndTime, in.OTHours = start.Add(2*time.Hour), 2.5
	if _, err := validate(in, false); !bizerr.Is(err, CodeFieldRequired) {
		t.Fatalf("加班小时不是整数应被拒，实际 %v", err)
	}
}
