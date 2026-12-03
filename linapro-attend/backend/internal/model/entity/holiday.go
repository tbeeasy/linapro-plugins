// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Holiday is the golang structure for table holiday.
type Holiday struct {
	Id                 int64      `json:"id"                 orm:"id"                   description:""`
	TenantId           int        `json:"tenantId"           orm:"tenant_id"            description:""`
	WorkDate           time.Time  `json:"workDate"           orm:"work_date"            description:"日期；与 tenant_id 联合唯一"`
	IsWork             int        `json:"isWork"             orm:"is_work"              description:"当天是否上班：0=休息 1=上班（补班）"`
	IsAttendance       int        `json:"isAttendance"       orm:"is_attendance"        description:"是否计入应出勤：法定节假日带薪为 1，普通周末为 0"`
	IsStatutoryHoliday int        `json:"isStatutoryHoliday" orm:"is_statutory_holiday" description:"是否法定节假日：用于区分加班倍数"`
	Remark             string     `json:"remark"             orm:"remark"               description:"节日名与备注，例如「国庆补班」"`
	CreatedAt          *time.Time `json:"createdAt"          orm:"created_at"           description:""`
	UpdatedAt          *time.Time `json:"updatedAt"          orm:"updated_at"           description:""`
}
