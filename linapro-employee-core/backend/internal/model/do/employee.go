// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Employee is the golang structure of table plugin_linapro_employee_core_employee for DAO operations like Where/Data.
type Employee struct {
	g.Meta           `orm:"table:plugin_linapro_employee_core_employee, do:true"`
	Id               any        // 内部 EmpID：与身份提供方无关的代理主键，所有业务数据引用此值
	TenantId         any        // 所属租户；由 Moka 部门路径第一段（公司）映射得到，公司变化时迁移本行而非新建
	Name             any        // 员工姓名；Moka 为权威来源，登录时不覆盖
	MokaEmployeeNo   any        // Moka HR 系统工号（如 GZ001198）；非空值在存活行中全局唯一，是员工行存在的稳定锚点；未接入 Moka 时为空字符串
	Status           any        // 在职状态：1=在职，0=离职；EmpAuth 每次请求查询此字段以实时拦截离职员工
	SysUserId        any        // 可选关联：该员工同时是后台管理员时回填对应 sys_user.id；否则为 0
	CreatedAt        *time.Time // 创建时间
	UpdatedAt        *time.Time // 更新时间
	DeletedAt        *time.Time // 软删除时间；存活行为 NULL
	OnBoardingDate   *time.Time // 入职日期（Moka on_boarding_date）；Moka 未提供时为 NULL，每轮同步快照覆盖
	EndProbationDate *time.Time // 转正日期（Moka end_probation_date）；Moka 未提供时为 NULL，每轮同步快照覆盖
	LeaveDate        *time.Time // 离职日期（Moka leave_date）；在职或 Moka 未提供时为 NULL，每轮同步快照覆盖
}
