// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// HolidayDao is the data access object for the table plugin_linapro_attend_holiday.
type HolidayDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  HolidayColumns     // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// HolidayColumns defines and stores column names for the table plugin_linapro_attend_holiday.
type HolidayColumns struct {
	Id                 string //
	TenantId           string //
	WorkDate           string // 日期；与 tenant_id 联合唯一
	IsWork             string // 当天是否上班：0=休息 1=上班（补班）
	IsAttendance       string // 是否计入应出勤：法定节假日带薪为 1，普通周末为 0
	IsStatutoryHoliday string // 是否法定节假日：用于区分加班倍数
	Remark             string // 节日名与备注，例如「国庆补班」
	CreatedAt          string //
	UpdatedAt          string //
}

// holidayColumns holds the columns for the table plugin_linapro_attend_holiday.
var holidayColumns = HolidayColumns{
	Id:                 "id",
	TenantId:           "tenant_id",
	WorkDate:           "work_date",
	IsWork:             "is_work",
	IsAttendance:       "is_attendance",
	IsStatutoryHoliday: "is_statutory_holiday",
	Remark:             "remark",
	CreatedAt:          "created_at",
	UpdatedAt:          "updated_at",
}

// NewHolidayDao creates and returns a new DAO object for table data access.
func NewHolidayDao(handlers ...gdb.ModelHandler) *HolidayDao {
	return &HolidayDao{
		group:    "default",
		table:    "plugin_linapro_attend_holiday",
		columns:  holidayColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *HolidayDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *HolidayDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *HolidayDao) Columns() HolidayColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *HolidayDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *HolidayDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *HolidayDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
