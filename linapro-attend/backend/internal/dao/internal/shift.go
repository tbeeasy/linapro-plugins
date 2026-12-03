// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// ShiftDao is the data access object for the table plugin_linapro_attend_shift.
type ShiftDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  ShiftColumns       // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// ShiftColumns defines and stores column names for the table plugin_linapro_attend_shift.
type ShiftColumns struct {
	Id                       string //
	AppId                    string // 所属飞书应用 app_id
	ShiftId                  string // 飞书班次 ID；班次删除重建后会变
	ShiftName                string //
	OnTime                   string // 上班时间原值，支持 24 点以上写法
	OffTime                  string // 下班时间原值，例如 27:00 表示次日 03:00
	OnMinutes                string // 上班时间分钟偏移，27:00 → 1620
	OffMinutes               string // 下班时间分钟偏移，27:00 → 1620
	OnAdvanceMinutes         string // 上班打卡窗口提前分钟数
	OffDelayMinutes          string // 下班打卡窗口延后分钟数
	LateMinutesAsLate        string // 迟到阈值（分钟）
	LateMinutesAsSeriousLate string // 严重迟到阈值（分钟）
	LateMinutesAsLack        string // 超过即按缺卡计的迟到分钟数
	EarlyMinutesAsEarly      string // 早退阈值（分钟）
	EarlyMinutesAsLack       string // 超过即按缺卡计的早退分钟数
	IsFlexible               string // 是否弹性班次
	FlexibleMinutes          string // 弹性分钟数
	RestSegments             string // 休息段 JSON 数组
	LateOffLateOnRule        string // 晚走晚到规则 JSON
	SyncedAt                 string // 最后一次从飞书同步的时间
	CreatedAt                string //
	UpdatedAt                string //
	DeletedAt                string // 飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空；按 id 写班次快照时不过滤
}

// shiftColumns holds the columns for the table plugin_linapro_attend_shift.
var shiftColumns = ShiftColumns{
	Id:                       "id",
	AppId:                    "app_id",
	ShiftId:                  "shift_id",
	ShiftName:                "shift_name",
	OnTime:                   "on_time",
	OffTime:                  "off_time",
	OnMinutes:                "on_minutes",
	OffMinutes:               "off_minutes",
	OnAdvanceMinutes:         "on_advance_minutes",
	OffDelayMinutes:          "off_delay_minutes",
	LateMinutesAsLate:        "late_minutes_as_late",
	LateMinutesAsSeriousLate: "late_minutes_as_serious_late",
	LateMinutesAsLack:        "late_minutes_as_lack",
	EarlyMinutesAsEarly:      "early_minutes_as_early",
	EarlyMinutesAsLack:       "early_minutes_as_lack",
	IsFlexible:               "is_flexible",
	FlexibleMinutes:          "flexible_minutes",
	RestSegments:             "rest_segments",
	LateOffLateOnRule:        "late_off_late_on_rule",
	SyncedAt:                 "synced_at",
	CreatedAt:                "created_at",
	UpdatedAt:                "updated_at",
	DeletedAt:                "deleted_at",
}

// NewShiftDao creates and returns a new DAO object for table data access.
func NewShiftDao(handlers ...gdb.ModelHandler) *ShiftDao {
	return &ShiftDao{
		group:    "default",
		table:    "plugin_linapro_attend_shift",
		columns:  shiftColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *ShiftDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *ShiftDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *ShiftDao) Columns() ShiftColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *ShiftDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *ShiftDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *ShiftDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
