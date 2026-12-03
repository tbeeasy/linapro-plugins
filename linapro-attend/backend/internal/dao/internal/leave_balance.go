// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// LeaveBalanceDao is the data access object for the table plugin_linapro_attend_leave_balance.
type LeaveBalanceDao struct {
	table    string              // table is the underlying table name of the DAO.
	group    string              // group is the database configuration group name of the current DAO.
	columns  LeaveBalanceColumns // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler  // handlers for customized model modification.
}

// LeaveBalanceColumns defines and stores column names for the table plugin_linapro_attend_leave_balance.
type LeaveBalanceColumns struct {
	Id        string //
	TenantId  string //
	EmpId     string // 员工内部 EmpID
	LeaveType string // 假期类型：1=年假 2=病假
	ValidFrom string // 有效期起始（含）：年假为入职周年日，病假为考勤周期起始日
	ValidTo   string // 有效期结束（含）
	Granted   string // 发放额度；单位随假期类型（年假天、病假小时）
	Adjust    string // 人工调整额度，可为负；单位同上
	Used      string // 已用额度，审批通过时累加、撤销时减回；单位同上
	Remark    string // 台账备注（发放与调整原因）
	CreatedAt string //
	UpdatedAt string //
}

// leaveBalanceColumns holds the columns for the table plugin_linapro_attend_leave_balance.
var leaveBalanceColumns = LeaveBalanceColumns{
	Id:        "id",
	TenantId:  "tenant_id",
	EmpId:     "emp_id",
	LeaveType: "leave_type",
	ValidFrom: "valid_from",
	ValidTo:   "valid_to",
	Granted:   "granted",
	Adjust:    "adjust",
	Used:      "used",
	Remark:    "remark",
	CreatedAt: "created_at",
	UpdatedAt: "updated_at",
}

// NewLeaveBalanceDao creates and returns a new DAO object for table data access.
func NewLeaveBalanceDao(handlers ...gdb.ModelHandler) *LeaveBalanceDao {
	return &LeaveBalanceDao{
		group:    "default",
		table:    "plugin_linapro_attend_leave_balance",
		columns:  leaveBalanceColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *LeaveBalanceDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *LeaveBalanceDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *LeaveBalanceDao) Columns() LeaveBalanceColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *LeaveBalanceDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *LeaveBalanceDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *LeaveBalanceDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
