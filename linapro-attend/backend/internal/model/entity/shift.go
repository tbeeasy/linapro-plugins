// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Shift is the golang structure for table shift.
type Shift struct {
	Id                       int64      `json:"id"                       orm:"id"                           description:""`
	AppId                    string     `json:"appId"                    orm:"app_id"                       description:"所属飞书应用 app_id"`
	ShiftId                  string     `json:"shiftId"                  orm:"shift_id"                     description:"飞书班次 ID；班次删除重建后会变"`
	ShiftName                string     `json:"shiftName"                orm:"shift_name"                   description:""`
	OnTime                   string     `json:"onTime"                   orm:"on_time"                      description:"上班时间原值，支持 24 点以上写法"`
	OffTime                  string     `json:"offTime"                  orm:"off_time"                     description:"下班时间原值，例如 27:00 表示次日 03:00"`
	OnMinutes                int        `json:"onMinutes"                orm:"on_minutes"                   description:"上班时间分钟偏移，27:00 → 1620"`
	OffMinutes               int        `json:"offMinutes"               orm:"off_minutes"                  description:"下班时间分钟偏移，27:00 → 1620"`
	OnAdvanceMinutes         int        `json:"onAdvanceMinutes"         orm:"on_advance_minutes"           description:"上班打卡窗口提前分钟数"`
	OffDelayMinutes          int        `json:"offDelayMinutes"          orm:"off_delay_minutes"            description:"下班打卡窗口延后分钟数"`
	LateMinutesAsLate        int        `json:"lateMinutesAsLate"        orm:"late_minutes_as_late"         description:"迟到阈值（分钟）"`
	LateMinutesAsSeriousLate int        `json:"lateMinutesAsSeriousLate" orm:"late_minutes_as_serious_late" description:"严重迟到阈值（分钟）"`
	LateMinutesAsLack        int        `json:"lateMinutesAsLack"        orm:"late_minutes_as_lack"         description:"超过即按缺卡计的迟到分钟数"`
	EarlyMinutesAsEarly      int        `json:"earlyMinutesAsEarly"      orm:"early_minutes_as_early"       description:"早退阈值（分钟）"`
	EarlyMinutesAsLack       int        `json:"earlyMinutesAsLack"       orm:"early_minutes_as_lack"        description:"超过即按缺卡计的早退分钟数"`
	IsFlexible               int        `json:"isFlexible"               orm:"is_flexible"                  description:"是否弹性班次"`
	FlexibleMinutes          int        `json:"flexibleMinutes"          orm:"flexible_minutes"             description:"弹性分钟数"`
	RestSegments             string     `json:"restSegments"             orm:"rest_segments"                description:"休息段 JSON 数组"`
	LateOffLateOnRule        string     `json:"lateOffLateOnRule"        orm:"late_off_late_on_rule"        description:"晚走晚到规则 JSON"`
	SyncedAt                 *time.Time `json:"syncedAt"                 orm:"synced_at"                    description:"最后一次从飞书同步的时间"`
	CreatedAt                *time.Time `json:"createdAt"                orm:"created_at"                   description:""`
	UpdatedAt                *time.Time `json:"updatedAt"                orm:"updated_at"                   description:""`
	DeletedAt                *time.Time `json:"deletedAt"                orm:"deleted_at"                   description:"飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空；按 id 写班次快照时不过滤"`
}
