// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// LeaveBalance is the golang structure of table plugin_linapro_attend_leave_balance for DAO operations like Where/Data.
type LeaveBalance struct {
	g.Meta    `orm:"table:plugin_linapro_attend_leave_balance, do:true"`
	Id        any        //
	TenantId  any        //
	EmpId     any        // 员工内部 EmpID
	LeaveType any        // 假期类型：1=年假 2=病假
	ValidFrom any        // 有效期起始（含）：年假为入职周年日，病假为考勤周期起始日
	ValidTo   any        // 有效期结束（含）
	Granted   any        // 发放额度；单位随假期类型（年假天、病假小时）
	Adjust    any        // 人工调整额度，可为负；单位同上
	Used      any        // 已用额度，审批通过时累加、撤销时减回；单位同上
	Remark    any        // 台账备注（发放与调整原因）
	CreatedAt *time.Time //
	UpdatedAt *time.Time //
}
