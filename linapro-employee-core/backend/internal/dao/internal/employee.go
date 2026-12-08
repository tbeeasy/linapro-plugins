// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// EmployeeDao is the data access object for the table plugin_linapro_employee_core_employee.
type EmployeeDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  EmployeeColumns    // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// EmployeeColumns defines and stores column names for the table plugin_linapro_employee_core_employee.
type EmployeeColumns struct {
	Id               string // 内部 EmpID：与身份提供方无关的代理主键，所有业务数据引用此值
	TenantId         string // 所属租户；由 Moka 部门路径第一段（公司）映射得到，公司变化时迁移本行而非新建
	Name             string // 员工姓名；Moka 为权威来源，登录时不覆盖
	MokaEmployeeNo   string // Moka HR 系统工号（如 GZ001198）；非空值在存活行中全局唯一，是员工行存在的稳定锚点；未接入 Moka 时为空字符串
	Status           string // 在职状态：1=在职，0=离职；EmpAuth 每次请求查询此字段以实时拦截离职员工
	SysUserId        string // 可选关联：该员工同时是后台管理员时回填对应 sys_user.id；否则为 0
	CreatedAt        string // 创建时间
	UpdatedAt        string // 更新时间
	DeletedAt        string // 软删除时间；存活行为 NULL
	OnBoardingDate   string // 入职日期（Moka on_boarding_date）；Moka 未提供时为 NULL，每轮同步快照覆盖
	EndProbationDate string // 转正日期（Moka end_probation_date）；Moka 未提供时为 NULL，每轮同步快照覆盖
	LeaveDate        string // 离职日期（Moka leave_date）；在职或 Moka 未提供时为 NULL，每轮同步快照覆盖
}

// employeeColumns holds the columns for the table plugin_linapro_employee_core_employee.
var employeeColumns = EmployeeColumns{
	Id:               "id",
	TenantId:         "tenant_id",
	Name:             "name",
	MokaEmployeeNo:   "moka_employee_no",
	Status:           "status",
	SysUserId:        "sys_user_id",
	CreatedAt:        "created_at",
	UpdatedAt:        "updated_at",
	DeletedAt:        "deleted_at",
	OnBoardingDate:   "on_boarding_date",
	EndProbationDate: "end_probation_date",
	LeaveDate:        "leave_date",
}

// NewEmployeeDao creates and returns a new DAO object for table data access.
func NewEmployeeDao(handlers ...gdb.ModelHandler) *EmployeeDao {
	return &EmployeeDao{
		group:    "default",
		table:    "plugin_linapro_employee_core_employee",
		columns:  employeeColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *EmployeeDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *EmployeeDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *EmployeeDao) Columns() EmployeeColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *EmployeeDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *EmployeeDao) Ctx(ctx context.Context) *gdb.Model {
	model := dao.DB().Model(dao.table)
	for _, handler := range dao.handlers {
		model = handler(model)
	}
	return model.Safe().Ctx(ctx)
}

// Transaction wraps the transaction logic using function f.
// It rolls back the transaction and returns the error if function f returns a non-nil error.
// It commits the transaction and returns nil if function f returns nil.
//
// Note: Do not commit or roll back the transaction in function f,
// as it is automatically handled by this function.
func (dao *EmployeeDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
