// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// LarkIdentityDao is the data access object for the table plugin_linapro_employee_core_lark_identity.
type LarkIdentityDao struct {
	table    string              // table is the underlying table name of the DAO.
	group    string              // group is the database configuration group name of the current DAO.
	columns  LarkIdentityColumns // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler  // handlers for customized model modification.
}

// LarkIdentityColumns defines and stores column names for the table plugin_linapro_employee_core_lark_identity.
type LarkIdentityColumns struct {
	LarkAppId  string // 飞书 App ID（cli_xxx）；标识该 open_id 所属的飞书企业
	LarkOpenId string // 飞书应用内 open_id；同一 lark_app_id 下唯一
	LarkUserId string // 飞书 user_id（企业级，跨该企业所有 app 一致）；考勤等按 user_id 推送的数据源用它反查 emp_id；应用无 user_id 权限时为空
	IdSource   string // 身份来源：own=本租户原生身份（可登录/考勤反查）；assoc=关联组织视角身份（仅供写多维表格人员字段，不参与登录/反查）
	EmpId      string // 映射到的内部 EmpID；同一 emp_id 可有多条（跨飞书企业）
	CreatedAt  string // 创建时间
}

// larkIdentityColumns holds the columns for the table plugin_linapro_employee_core_lark_identity.
var larkIdentityColumns = LarkIdentityColumns{
	LarkAppId:  "lark_app_id",
	LarkOpenId: "lark_open_id",
	LarkUserId: "lark_user_id",
	IdSource:   "id_source",
	EmpId:      "emp_id",
	CreatedAt:  "created_at",
}

// NewLarkIdentityDao creates and returns a new DAO object for table data access.
func NewLarkIdentityDao(handlers ...gdb.ModelHandler) *LarkIdentityDao {
	return &LarkIdentityDao{
		group:    "default",
		table:    "plugin_linapro_employee_core_lark_identity",
		columns:  larkIdentityColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *LarkIdentityDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *LarkIdentityDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *LarkIdentityDao) Columns() LarkIdentityColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *LarkIdentityDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *LarkIdentityDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *LarkIdentityDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
