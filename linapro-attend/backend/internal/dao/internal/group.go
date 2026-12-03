// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// GroupDao is the data access object for the table plugin_linapro_attend_group.
type GroupDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  GroupColumns       // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// GroupColumns defines and stores column names for the table plugin_linapro_attend_group.
type GroupColumns struct {
	Id                     string //
	AppId                  string // 所属飞书应用 app_id
	GroupId                string // 飞书考勤组 ID；组删除重建后会变
	GroupName              string //
	GroupType              string // 组类型：0=固定班制 2=排班制
	PunchDayShiftIds       string // 固定班制周一至周日的班次映射 JSON
	AllowRemedy            string // 是否允许飞书原生补卡
	RemedyLimitCount       string // 补卡次数上限（飞书配置，本地不另建限制）
	RemedyDateNum          string // 可补卡的天数范围
	AllowFieldPunch        string // 是否开启外勤打卡
	FieldPunchNeedApproval string // 外勤打卡是否需要事后审批
	NeedPunchMemberCount   string // 需打卡成员数
	SyncedAt               string // 最后一次从飞书同步的时间
	CreatedAt              string //
	UpdatedAt              string //
	DeletedAt              string // 飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空
}

// groupColumns holds the columns for the table plugin_linapro_attend_group.
var groupColumns = GroupColumns{
	Id:                     "id",
	AppId:                  "app_id",
	GroupId:                "group_id",
	GroupName:              "group_name",
	GroupType:              "group_type",
	PunchDayShiftIds:       "punch_day_shift_ids",
	AllowRemedy:            "allow_remedy",
	RemedyLimitCount:       "remedy_limit_count",
	RemedyDateNum:          "remedy_date_num",
	AllowFieldPunch:        "allow_field_punch",
	FieldPunchNeedApproval: "field_punch_need_approval",
	NeedPunchMemberCount:   "need_punch_member_count",
	SyncedAt:               "synced_at",
	CreatedAt:              "created_at",
	UpdatedAt:              "updated_at",
	DeletedAt:              "deleted_at",
}

// NewGroupDao creates and returns a new DAO object for table data access.
func NewGroupDao(handlers ...gdb.ModelHandler) *GroupDao {
	return &GroupDao{
		group:    "default",
		table:    "plugin_linapro_attend_group",
		columns:  groupColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *GroupDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *GroupDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *GroupDao) Columns() GroupColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *GroupDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *GroupDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *GroupDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
