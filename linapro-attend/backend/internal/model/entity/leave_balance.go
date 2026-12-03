// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// LeaveBalance is the golang structure for table leave_balance.
type LeaveBalance struct {
	Id        int64      `json:"id"        orm:"id"         description:""`
	TenantId  int        `json:"tenantId"  orm:"tenant_id"  description:""`
	EmpId     int64      `json:"empId"     orm:"emp_id"     description:"员工内部 EmpID"`
	LeaveType int        `json:"leaveType" orm:"leave_type" description:"假期类型：1=年假 2=病假"`
	ValidFrom time.Time  `json:"validFrom" orm:"valid_from" description:"有效期起始（含）：年假为入职周年日，病假为考勤周期起始日"`
	ValidTo   time.Time  `json:"validTo"   orm:"valid_to"   description:"有效期结束（含）"`
	Granted   float64    `json:"granted"   orm:"granted"    description:"发放额度；单位随假期类型（年假天、病假小时）"`
	Adjust    float64    `json:"adjust"    orm:"adjust"     description:"人工调整额度，可为负；单位同上"`
	Used      float64    `json:"used"      orm:"used"       description:"已用额度，审批通过时累加、撤销时减回；单位同上"`
	Remark    string     `json:"remark"    orm:"remark"     description:"台账备注（发放与调整原因）"`
	CreatedAt *time.Time `json:"createdAt" orm:"created_at" description:""`
	UpdatedAt *time.Time `json:"updatedAt" orm:"updated_at" description:""`
}
