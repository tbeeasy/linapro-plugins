// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// LeaveDeduction is the golang structure for table leave_deduction.
type LeaveDeduction struct {
	Id        int64      `json:"id"        orm:"id"         description:""`
	TenantId  int        `json:"tenantId"  orm:"tenant_id"  description:""`
	DocNo     string     `json:"docNo"     orm:"doc_no"     description:"请假单号，与单据一一对应"`
	LeaveType int        `json:"leaveType" orm:"leave_type" description:"假期类型：1=年假 2=病假 3=调休"`
	SourceId  int64      `json:"sourceId"  orm:"source_id"  description:"额度行 id：年假 / 病假指 leave_balance.id，调休指 comp_grant.id"`
	Amount    float64    `json:"amount"    orm:"amount"     description:"扣减数量；单位随假期类型"`
	Status    int        `json:"status"    orm:"status"     description:"状态：1=预占 2=已扣"`
	CreatedAt *time.Time `json:"createdAt" orm:"created_at" description:""`
	UpdatedAt *time.Time `json:"updatedAt" orm:"updated_at" description:""`
}
