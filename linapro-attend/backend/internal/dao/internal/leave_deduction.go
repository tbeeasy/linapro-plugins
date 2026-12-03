// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// LeaveDeductionDao is the data access object for the table plugin_linapro_attend_leave_deduction.
type LeaveDeductionDao struct {
	table    string                // table is the underlying table name of the DAO.
	group    string                // group is the database configuration group name of the current DAO.
	columns  LeaveDeductionColumns // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler    // handlers for customized model modification.
}

// LeaveDeductionColumns defines and stores column names for the table plugin_linapro_attend_leave_deduction.
type LeaveDeductionColumns struct {
	Id        string //
	TenantId  string //
	DocNo     string // 请假单号，与单据一一对应
	LeaveType string // 假期类型：1=年假 2=病假 3=调休
	SourceId  string // 额度行 id：年假 / 病假指 leave_balance.id，调休指 comp_grant.id
	Amount    string // 扣减数量；单位随假期类型
	Status    string // 状态：1=预占 2=已扣
	CreatedAt string //
	UpdatedAt string //
}

// leaveDeductionColumns holds the columns for the table plugin_linapro_attend_leave_deduction.
var leaveDeductionColumns = LeaveDeductionColumns{
	Id:        "id",
	TenantId:  "tenant_id",
	DocNo:     "doc_no",
	LeaveType: "leave_type",
	SourceId:  "source_id",
	Amount:    "amount",
	Status:    "status",
	CreatedAt: "created_at",
	UpdatedAt: "updated_at",
}

// NewLeaveDeductionDao creates and returns a new DAO object for table data access.
func NewLeaveDeductionDao(handlers ...gdb.ModelHandler) *LeaveDeductionDao {
	return &LeaveDeductionDao{
		group:    "default",
		table:    "plugin_linapro_attend_leave_deduction",
		columns:  leaveDeductionColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *LeaveDeductionDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *LeaveDeductionDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *LeaveDeductionDao) Columns() LeaveDeductionColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *LeaveDeductionDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *LeaveDeductionDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *LeaveDeductionDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
