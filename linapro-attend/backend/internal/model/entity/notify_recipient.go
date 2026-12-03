// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// NotifyRecipient is the golang structure for table notify_recipient.
type NotifyRecipient struct {
	Id           int64      `json:"id"           orm:"id"            description:""`
	TenantId     int        `json:"tenantId"     orm:"tenant_id"     description:""`
	EmpId        int64      `json:"empId"        orm:"emp_id"        description:"员工内部 EmpID"`
	EmployeeNo   string     `json:"employeeNo"   orm:"employee_no"   description:"工号"`
	EmployeeName string     `json:"employeeName" orm:"employee_name" description:"姓名，导入时保留原文"`
	Phone        string     `json:"phone"        orm:"phone"         description:"短信收信手机号；为空表示不接收短信提醒"`
	Enabled      int        `json:"enabled"      orm:"enabled"       description:"是否启用短信提醒：0=停用 1=启用"`
	NotifyTime   string     `json:"notifyTime"   orm:"notify_time"   description:"漏打卡提醒时间点 HH:mm；为空取租户配置默认值"`
	Remark       string     `json:"remark"       orm:"remark"        description:"备注"`
	CreatedAt    *time.Time `json:"createdAt"    orm:"created_at"    description:""`
	UpdatedAt    *time.Time `json:"updatedAt"    orm:"updated_at"    description:""`
	DeletedAt    *time.Time `json:"deletedAt"    orm:"deleted_at"    description:""`
}
