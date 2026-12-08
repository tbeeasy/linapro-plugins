// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// EmployeeDept is the golang structure of table plugin_linapro_employee_core_employee_dept for DAO operations like Where/Data.
type EmployeeDept struct {
	g.Meta           `orm:"table:plugin_linapro_employee_core_employee_dept, do:true"`
	Id               any        //
	TenantId         any        //
	EmpId            any        // 所属员工的 EmpID
	LarkDepartmentId any        // 登录时从飞书采集的原始部门 ID
	IsPrimary        any        // 主部门标识：1=主部门，0=兼属部门
	CreatedAt        *time.Time //
}
