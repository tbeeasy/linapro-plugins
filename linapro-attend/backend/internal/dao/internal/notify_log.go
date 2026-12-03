// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// NotifyLogDao is the data access object for the table plugin_linapro_attend_notify_log.
type NotifyLogDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  NotifyLogColumns   // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// NotifyLogColumns defines and stores column names for the table plugin_linapro_attend_notify_log.
type NotifyLogColumns struct {
	Id         string //
	TenantId   string //
	EmpId      string // 员工内部 EmpID
	WorkDate   string // 提醒对应的考勤日
	NotifyType string // 提醒类型：lack_punch=漏打卡 weekend_ot=周末加班未申请 punch=打卡提醒
	Channel    string // 发送渠道：sms=LinkedSee 短信 lark=飞书推送
	Status     string // 发送状态：1=成功 0=失败
	FailReason string // 失败原因
	CreatedAt  string //
	UpdatedAt  string //
}

// notifyLogColumns holds the columns for the table plugin_linapro_attend_notify_log.
var notifyLogColumns = NotifyLogColumns{
	Id:         "id",
	TenantId:   "tenant_id",
	EmpId:      "emp_id",
	WorkDate:   "work_date",
	NotifyType: "notify_type",
	Channel:    "channel",
	Status:     "status",
	FailReason: "fail_reason",
	CreatedAt:  "created_at",
	UpdatedAt:  "updated_at",
}

// NewNotifyLogDao creates and returns a new DAO object for table data access.
func NewNotifyLogDao(handlers ...gdb.ModelHandler) *NotifyLogDao {
	return &NotifyLogDao{
		group:    "default",
		table:    "plugin_linapro_attend_notify_log",
		columns:  notifyLogColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *NotifyLogDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *NotifyLogDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *NotifyLogDao) Columns() NotifyLogColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *NotifyLogDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *NotifyLogDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *NotifyLogDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
