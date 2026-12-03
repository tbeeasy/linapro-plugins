// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// NotifyRecipientDao is the data access object for the table plugin_linapro_attend_notify_recipient.
type NotifyRecipientDao struct {
	table    string                 // table is the underlying table name of the DAO.
	group    string                 // group is the database configuration group name of the current DAO.
	columns  NotifyRecipientColumns // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler     // handlers for customized model modification.
}

// NotifyRecipientColumns defines and stores column names for the table plugin_linapro_attend_notify_recipient.
type NotifyRecipientColumns struct {
	Id           string //
	TenantId     string //
	EmpId        string // 员工内部 EmpID
	EmployeeNo   string // 工号
	EmployeeName string // 姓名，导入时保留原文
	Phone        string // 短信收信手机号；为空表示不接收短信提醒
	Enabled      string // 是否启用短信提醒：0=停用 1=启用
	NotifyTime   string // 漏打卡提醒时间点 HH:mm；为空取租户配置默认值
	Remark       string // 备注
	CreatedAt    string //
	UpdatedAt    string //
	DeletedAt    string //
}

// notifyRecipientColumns holds the columns for the table plugin_linapro_attend_notify_recipient.
var notifyRecipientColumns = NotifyRecipientColumns{
	Id:           "id",
	TenantId:     "tenant_id",
	EmpId:        "emp_id",
	EmployeeNo:   "employee_no",
	EmployeeName: "employee_name",
	Phone:        "phone",
	Enabled:      "enabled",
	NotifyTime:   "notify_time",
	Remark:       "remark",
	CreatedAt:    "created_at",
	UpdatedAt:    "updated_at",
	DeletedAt:    "deleted_at",
}

// NewNotifyRecipientDao creates and returns a new DAO object for table data access.
func NewNotifyRecipientDao(handlers ...gdb.ModelHandler) *NotifyRecipientDao {
	return &NotifyRecipientDao{
		group:    "default",
		table:    "plugin_linapro_attend_notify_recipient",
		columns:  notifyRecipientColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *NotifyRecipientDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *NotifyRecipientDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *NotifyRecipientDao) Columns() NotifyRecipientColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *NotifyRecipientDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *NotifyRecipientDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *NotifyRecipientDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
