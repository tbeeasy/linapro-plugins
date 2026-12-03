// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Daily is the golang structure of table plugin_linapro_attend_daily for DAO operations like Where/Data.
type Daily struct {
	g.Meta                   `orm:"table:plugin_linapro_attend_daily, do:true"`
	Id                       any        //
	TenantId                 any        //
	AppId                    any        //
	EmpId                    any        //
	WorkDate                 any        // 考勤日，取自飞书 user_tasks 的 day
	ScheduleStatus           any        // 排班状态：1=有班次 2=休息日 3=未排班
	Status                   any        // 处理状态：0=待处理 1=已完成 2=失败
	GroupId                  any        // 飞书考勤组 ID，仅排障用；判定不依赖
	ShiftId                  any        // 飞书班次 ID，仅排障用；判定不依赖
	ShiftName                any        //
	ShiftOnTime              *time.Time // 班次快照：应上班时间
	ShiftOffTime             *time.Time // 班次快照：应下班时间，跨天班为次日时刻
	CheckinWindowStart       *time.Time // 班次快照：上班打卡窗口起始
	CheckinWindowEnd         *time.Time // 班次快照：上班打卡窗口结束
	CheckoutWindowStart      *time.Time // 班次快照：下班打卡窗口起始
	CheckoutWindowEnd        *time.Time // 班次快照：下班打卡窗口结束
	RestSegments             any        // 班次快照：休息段 JSON 数组
	LateMinutesAsLate        any        // 班次快照：迟到阈值（分钟）
	LateMinutesAsSeriousLate any        // 班次快照：严重迟到阈值（分钟）
	LateMinutesAsLack        any        // 班次快照：超过即按缺卡计的迟到分钟数
	EarlyMinutesAsEarly      any        // 班次快照：早退阈值（分钟）
	EarlyMinutesAsLack       any        // 班次快照：超过即按缺卡计的早退分钟数
	IsFlexible               any        // 班次快照：是否弹性班次
	FlexibleMinutes          any        // 班次快照：弹性分钟数
	LateOffLateOnRule        any        // 班次快照：晚走晚到规则 JSON
	CheckInRecordId          any        // 飞书 user_tasks 给出的上班卡 record_id
	CheckOutRecordId         any        // 飞书 user_tasks 给出的下班卡 record_id
	CheckInTime              *time.Time // 上班卡实际打卡时间
	CheckOutTime             *time.Time // 下班卡实际打卡时间
	CheckInIsField           any        // 上班卡是否外勤：0=场内 1=外勤
	CheckOutIsField          any        // 下班卡是否外勤：0=场内 1=外勤
	CheckInStatus            any        // 上班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 2=迟到 3=严重迟到 5=缺卡 6=休息 7=未排班
	CheckOutStatus           any        // 下班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 4=早退 5=缺卡 6=休息 7=未排班
	LateMinutes              any        // 迟到分钟数（打卡时间截到分钟后的实际差值）
	EarlyMinutes             any        // 早走分钟数（打卡时间截到分钟后的实际差值）
	CheckInLeaveType         any        // 上班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休
	CheckOutLeaveType        any        // 下班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休
	CheckInDocNo             any        // 覆盖上班端的单据号；空表示未覆盖
	CheckOutDocNo            any        // 覆盖下班端的单据号；空表示未覆盖
	Remark                   any        // 判定失败原因或对账备注
	RecalculatedAt           *time.Time // 最后一次本地重算时间
	CreatedAt                *time.Time //
	UpdatedAt                *time.Time //
}
