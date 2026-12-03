// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// CompGrantDao is the data access object for the table plugin_linapro_attend_comp_grant.
type CompGrantDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  CompGrantColumns   // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// CompGrantColumns defines and stores column names for the table plugin_linapro_attend_comp_grant.
type CompGrantColumns struct {
	Id               string //
	TenantId         string //
	EmpId            string // 员工内部 EmpID
	SourceDocNo      string // 来源加班单号；手工发放为空
	Days             string // 额度（天），最小 0.5
	UsedDays         string // 已用（天），调休请假通过时累加、撤销时减回
	ValidFrom        string // 有效期起始：加班日次日
	ExpireAt         string // 当前到期日（含），展期后改写
	OriginalExpireAt string // 发放时算出的到期日，之后不变
	ExtendedAt       string // 展期时间；为空表示未展期（只能展期一次）
	Status           string // 状态：1=正常 2=已作废
	Remark           string // 备注
	CreatedAt        string //
	UpdatedAt        string //
}

// compGrantColumns holds the columns for the table plugin_linapro_attend_comp_grant.
var compGrantColumns = CompGrantColumns{
	Id:               "id",
	TenantId:         "tenant_id",
	EmpId:            "emp_id",
	SourceDocNo:      "source_doc_no",
	Days:             "days",
	UsedDays:         "used_days",
	ValidFrom:        "valid_from",
	ExpireAt:         "expire_at",
	OriginalExpireAt: "original_expire_at",
	ExtendedAt:       "extended_at",
	Status:           "status",
	Remark:           "remark",
	CreatedAt:        "created_at",
	UpdatedAt:        "updated_at",
}

// NewCompGrantDao creates and returns a new DAO object for table data access.
func NewCompGrantDao(handlers ...gdb.ModelHandler) *CompGrantDao {
	return &CompGrantDao{
		group:    "default",
		table:    "plugin_linapro_attend_comp_grant",
		columns:  compGrantColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *CompGrantDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *CompGrantDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *CompGrantDao) Columns() CompGrantColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *CompGrantDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *CompGrantDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *CompGrantDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
