// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// LeaveDeduction is the golang structure of table plugin_linapro_attend_leave_deduction for DAO operations like Where/Data.
type LeaveDeduction struct {
	g.Meta    `orm:"table:plugin_linapro_attend_leave_deduction, do:true"`
	Id        any        //
	TenantId  any        //
	DocNo     any        // 请假单号，与单据一一对应
	LeaveType any        // 假期类型：1=年假 2=病假 3=调休
	SourceId  any        // 额度行 id：年假 / 病假指 leave_balance.id，调休指 comp_grant.id
	Amount    any        // 扣减数量；单位随假期类型
	Status    any        // 状态：1=预占 2=已扣
	CreatedAt *time.Time //
	UpdatedAt *time.Time //
}
