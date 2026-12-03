// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// NotifyLog is the golang structure for table notify_log.
type NotifyLog struct {
	Id         int64      `json:"id"         orm:"id"          description:""`
	TenantId   int        `json:"tenantId"   orm:"tenant_id"   description:""`
	EmpId      int64      `json:"empId"      orm:"emp_id"      description:"员工内部 EmpID"`
	WorkDate   time.Time  `json:"workDate"   orm:"work_date"   description:"提醒对应的考勤日"`
	NotifyType string     `json:"notifyType" orm:"notify_type" description:"提醒类型：lack_punch=漏打卡 weekend_ot=周末加班未申请 punch=打卡提醒"`
	Channel    string     `json:"channel"    orm:"channel"     description:"发送渠道：sms=LinkedSee 短信 lark=飞书推送"`
	Status     int        `json:"status"     orm:"status"      description:"发送状态：1=成功 0=失败"`
	FailReason string     `json:"failReason" orm:"fail_reason" description:"失败原因"`
	CreatedAt  *time.Time `json:"createdAt"  orm:"created_at"  description:""`
	UpdatedAt  *time.Time `json:"updatedAt"  orm:"updated_at"  description:""`
}
