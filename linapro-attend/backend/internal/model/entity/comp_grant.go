// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// CompGrant is the golang structure for table comp_grant.
type CompGrant struct {
	Id               int64      `json:"id"               orm:"id"                 description:""`
	TenantId         int        `json:"tenantId"         orm:"tenant_id"          description:""`
	EmpId            int64      `json:"empId"            orm:"emp_id"             description:"员工内部 EmpID"`
	SourceDocNo      string     `json:"sourceDocNo"      orm:"source_doc_no"      description:"来源加班单号；手工发放为空"`
	Days             float64    `json:"days"             orm:"days"               description:"额度（天），最小 0.5"`
	UsedDays         float64    `json:"usedDays"         orm:"used_days"          description:"已用（天），调休请假通过时累加、撤销时减回"`
	ValidFrom        time.Time  `json:"validFrom"        orm:"valid_from"         description:"有效期起始：加班日次日"`
	ExpireAt         time.Time  `json:"expireAt"         orm:"expire_at"          description:"当前到期日（含），展期后改写"`
	OriginalExpireAt time.Time  `json:"originalExpireAt" orm:"original_expire_at" description:"发放时算出的到期日，之后不变"`
	ExtendedAt       *time.Time `json:"extendedAt"       orm:"extended_at"        description:"展期时间；为空表示未展期（只能展期一次）"`
	Status           int        `json:"status"           orm:"status"             description:"状态：1=正常 2=已作废"`
	Remark           string     `json:"remark"           orm:"remark"             description:"备注"`
	CreatedAt        *time.Time `json:"createdAt"        orm:"created_at"         description:""`
	UpdatedAt        *time.Time `json:"updatedAt"        orm:"updated_at"         description:""`
}
