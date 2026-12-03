// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// EmpExtDao is the data access object for the table plugin_linapro_attend_emp_ext.
type EmpExtDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  EmpExtColumns      // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// EmpExtColumns defines and stores column names for the table plugin_linapro_attend_emp_ext.
type EmpExtColumns struct {
	Id               string //
	TenantId         string //
	EmpId            string // 员工内部 EmpID
	CompanyEntity    string // 公司主体
	Studio           string // 所属工作室
	AttendDept       string // 考勤分析部门，仅用于本地报表分组
	IsGraduated      string // 是否已毕业/离职：0=否 1=是
	GraduatedAt      string // 毕业/离职日期
	TransferFromDept string // 调动前部门
	TransferToDept   string // 调动后部门
	TransferAt       string // 调动日期
	Remark           string // 备注
	CreatedAt        string //
	UpdatedAt        string //
	DeletedAt        string //
}

// empExtColumns holds the columns for the table plugin_linapro_attend_emp_ext.
var empExtColumns = EmpExtColumns{
	Id:               "id",
	TenantId:         "tenant_id",
	EmpId:            "emp_id",
	CompanyEntity:    "company_entity",
	Studio:           "studio",
	AttendDept:       "attend_dept",
	IsGraduated:      "is_graduated",
	GraduatedAt:      "graduated_at",
	TransferFromDept: "transfer_from_dept",
	TransferToDept:   "transfer_to_dept",
	TransferAt:       "transfer_at",
	Remark:           "remark",
	CreatedAt:        "created_at",
	UpdatedAt:        "updated_at",
	DeletedAt:        "deleted_at",
}

// NewEmpExtDao creates and returns a new DAO object for table data access.
func NewEmpExtDao(handlers ...gdb.ModelHandler) *EmpExtDao {
	return &EmpExtDao{
		group:    "default",
		table:    "plugin_linapro_attend_emp_ext",
		columns:  empExtColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *EmpExtDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *EmpExtDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *EmpExtDao) Columns() EmpExtColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *EmpExtDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *EmpExtDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *EmpExtDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
