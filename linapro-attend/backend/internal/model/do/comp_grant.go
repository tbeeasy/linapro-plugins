// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// CompGrant is the golang structure of table plugin_linapro_attend_comp_grant for DAO operations like Where/Data.
type CompGrant struct {
	g.Meta           `orm:"table:plugin_linapro_attend_comp_grant, do:true"`
	Id               any        //
	TenantId         any        //
	EmpId            any        // 员工内部 EmpID
	SourceDocNo      any        // 来源加班单号；手工发放为空
	Days             any        // 额度（天），最小 0.5
	UsedDays         any        // 已用（天），调休请假通过时累加、撤销时减回
	ValidFrom        any        // 有效期起始：加班日次日
	ExpireAt         any        // 当前到期日（含），展期后改写
	OriginalExpireAt any        // 发放时算出的到期日，之后不变
	ExtendedAt       *time.Time // 展期时间；为空表示未展期（只能展期一次）
	Status           any        // 状态：1=正常 2=已作废
	Remark           any        // 备注
	CreatedAt        *time.Time //
	UpdatedAt        *time.Time //
}
