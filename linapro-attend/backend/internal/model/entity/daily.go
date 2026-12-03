// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Daily is the golang structure for table daily.
type Daily struct {
	Id                       int64      `json:"id"                       orm:"id"                           description:""`
	TenantId                 int        `json:"tenantId"                 orm:"tenant_id"                    description:""`
	AppId                    string     `json:"appId"                    orm:"app_id"                       description:""`
	EmpId                    int64      `json:"empId"                    orm:"emp_id"                       description:""`
	WorkDate                 time.Time  `json:"workDate"                 orm:"work_date"                    description:"考勤日，取自飞书 user_tasks 的 day"`
	ScheduleStatus           int        `json:"scheduleStatus"           orm:"schedule_status"              description:"排班状态：1=有班次 2=休息日 3=未排班"`
	Status                   int        `json:"status"                   orm:"status"                       description:"处理状态：0=待处理 1=已完成 2=失败"`
	GroupId                  string     `json:"groupId"                  orm:"group_id"                     description:"飞书考勤组 ID，仅排障用；判定不依赖"`
	ShiftId                  string     `json:"shiftId"                  orm:"shift_id"                     description:"飞书班次 ID，仅排障用；判定不依赖"`
	ShiftName                string     `json:"shiftName"                orm:"shift_name"                   description:""`
	ShiftOnTime              *time.Time `json:"shiftOnTime"              orm:"shift_on_time"                description:"班次快照：应上班时间"`
	ShiftOffTime             *time.Time `json:"shiftOffTime"             orm:"shift_off_time"               description:"班次快照：应下班时间，跨天班为次日时刻"`
	CheckinWindowStart       *time.Time `json:"checkinWindowStart"       orm:"checkin_window_start"         description:"班次快照：上班打卡窗口起始"`
	CheckinWindowEnd         *time.Time `json:"checkinWindowEnd"         orm:"checkin_window_end"           description:"班次快照：上班打卡窗口结束"`
	CheckoutWindowStart      *time.Time `json:"checkoutWindowStart"      orm:"checkout_window_start"        description:"班次快照：下班打卡窗口起始"`
	CheckoutWindowEnd        *time.Time `json:"checkoutWindowEnd"        orm:"checkout_window_end"          description:"班次快照：下班打卡窗口结束"`
	RestSegments             string     `json:"restSegments"             orm:"rest_segments"                description:"班次快照：休息段 JSON 数组"`
	LateMinutesAsLate        int        `json:"lateMinutesAsLate"        orm:"late_minutes_as_late"         description:"班次快照：迟到阈值（分钟）"`
	LateMinutesAsSeriousLate int        `json:"lateMinutesAsSeriousLate" orm:"late_minutes_as_serious_late" description:"班次快照：严重迟到阈值（分钟）"`
	LateMinutesAsLack        int        `json:"lateMinutesAsLack"        orm:"late_minutes_as_lack"         description:"班次快照：超过即按缺卡计的迟到分钟数"`
	EarlyMinutesAsEarly      int        `json:"earlyMinutesAsEarly"      orm:"early_minutes_as_early"       description:"班次快照：早退阈值（分钟）"`
	EarlyMinutesAsLack       int        `json:"earlyMinutesAsLack"       orm:"early_minutes_as_lack"        description:"班次快照：超过即按缺卡计的早退分钟数"`
	IsFlexible               int        `json:"isFlexible"               orm:"is_flexible"                  description:"班次快照：是否弹性班次"`
	FlexibleMinutes          int        `json:"flexibleMinutes"          orm:"flexible_minutes"             description:"班次快照：弹性分钟数"`
	LateOffLateOnRule        string     `json:"lateOffLateOnRule"        orm:"late_off_late_on_rule"        description:"班次快照：晚走晚到规则 JSON"`
	CheckInRecordId          string     `json:"checkInRecordId"          orm:"check_in_record_id"           description:"飞书 user_tasks 给出的上班卡 record_id"`
	CheckOutRecordId         string     `json:"checkOutRecordId"         orm:"check_out_record_id"          description:"飞书 user_tasks 给出的下班卡 record_id"`
	CheckInTime              *time.Time `json:"checkInTime"              orm:"check_in_time"                description:"上班卡实际打卡时间"`
	CheckOutTime             *time.Time `json:"checkOutTime"             orm:"check_out_time"               description:"下班卡实际打卡时间"`
	CheckInIsField           int        `json:"checkInIsField"           orm:"check_in_is_field"            description:"上班卡是否外勤：0=场内 1=外勤"`
	CheckOutIsField          int        `json:"checkOutIsField"          orm:"check_out_is_field"           description:"下班卡是否外勤：0=场内 1=外勤"`
	CheckInStatus            int        `json:"checkInStatus"            orm:"check_in_status"              description:"上班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 2=迟到 3=严重迟到 5=缺卡 6=休息 7=未排班"`
	CheckOutStatus           int        `json:"checkOutStatus"           orm:"check_out_status"             description:"下班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 4=早退 5=缺卡 6=休息 7=未排班"`
	LateMinutes              int        `json:"lateMinutes"              orm:"late_minutes"                 description:"迟到分钟数（打卡时间截到分钟后的实际差值）"`
	EarlyMinutes             int        `json:"earlyMinutes"             orm:"early_minutes"                description:"早走分钟数（打卡时间截到分钟后的实际差值）"`
	CheckInLeaveType         int        `json:"checkInLeaveType"         orm:"check_in_leave_type"          description:"上班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休"`
	CheckOutLeaveType        int        `json:"checkOutLeaveType"        orm:"check_out_leave_type"         description:"下班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休"`
	CheckInDocNo             string     `json:"checkInDocNo"             orm:"check_in_doc_no"              description:"覆盖上班端的单据号；空表示未覆盖"`
	CheckOutDocNo            string     `json:"checkOutDocNo"            orm:"check_out_doc_no"             description:"覆盖下班端的单据号；空表示未覆盖"`
	Remark                   string     `json:"remark"                   orm:"remark"                       description:"判定失败原因或对账备注"`
	RecalculatedAt           *time.Time `json:"recalculatedAt"           orm:"recalculated_at"              description:"最后一次本地重算时间"`
	CreatedAt                *time.Time `json:"createdAt"                orm:"created_at"                   description:""`
	UpdatedAt                *time.Time `json:"updatedAt"                orm:"updated_at"                   description:""`
}
