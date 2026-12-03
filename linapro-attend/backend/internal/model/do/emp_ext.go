// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// EmpExt is the golang structure of table plugin_linapro_attend_emp_ext for DAO operations like Where/Data.
type EmpExt struct {
	g.Meta           `orm:"table:plugin_linapro_attend_emp_ext, do:true"`
	Id               any        //
	TenantId         any        //
	EmpId            any        // 员工内部 EmpID
	CompanyEntity    any        // 公司主体
	Studio           any        // 所属工作室
	AttendDept       any        // 考勤分析部门，仅用于本地报表分组
	IsGraduated      any        // 是否已毕业/离职：0=否 1=是
	GraduatedAt      any        // 毕业/离职日期
	TransferFromDept any        // 调动前部门
	TransferToDept   any        // 调动后部门
	TransferAt       any        // 调动日期
	Remark           any        // 备注
	CreatedAt        *time.Time //
	UpdatedAt        *time.Time //
	DeletedAt        *time.Time //
}
