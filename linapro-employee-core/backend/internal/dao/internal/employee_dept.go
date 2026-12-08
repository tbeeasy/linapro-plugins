// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// EmployeeDeptDao is the data access object for the table plugin_linapro_employee_core_employee_dept.
type EmployeeDeptDao struct {
	table    string              // table is the underlying table name of the DAO.
	group    string              // group is the database configuration group name of the current DAO.
	columns  EmployeeDeptColumns // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler  // handlers for customized model modification.
}

// EmployeeDeptColumns defines and stores column names for the table plugin_linapro_employee_core_employee_dept.
type EmployeeDeptColumns struct {
	Id               string //
	TenantId         string //
	EmpId            string // 所属员工的 EmpID
	LarkDepartmentId string // 登录时从飞书采集的原始部门 ID
	IsPrimary        string // 主部门标识：1=主部门，0=兼属部门
	CreatedAt        string //
}

// employeeDeptColumns holds the columns for the table plugin_linapro_employee_core_employee_dept.
var employeeDeptColumns = EmployeeDeptColumns{
	Id:               "id",
	TenantId:         "tenant_id",
	EmpId:            "emp_id",
	LarkDepartmentId: "lark_department_id",
	IsPrimary:        "is_primary",
	CreatedAt:        "created_at",
}

// NewEmployeeDeptDao creates and returns a new DAO object for table data access.
func NewEmployeeDeptDao(handlers ...gdb.ModelHandler) *EmployeeDeptDao {
	return &EmployeeDeptDao{
		group:    "default",
		table:    "plugin_linapro_employee_core_employee_dept",
		columns:  employeeDeptColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *EmployeeDeptDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *EmployeeDeptDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *EmployeeDeptDao) Columns() EmployeeDeptColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *EmployeeDeptDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *EmployeeDeptDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *EmployeeDeptDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
