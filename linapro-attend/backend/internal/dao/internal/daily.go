// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// DailyDao is the data access object for the table plugin_linapro_attend_daily.
type DailyDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  DailyColumns       // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// DailyColumns defines and stores column names for the table plugin_linapro_attend_daily.
type DailyColumns struct {
	Id                       string //
	TenantId                 string //
	AppId                    string //
	EmpId                    string //
	WorkDate                 string // 考勤日，取自飞书 user_tasks 的 day
	ScheduleStatus           string // 排班状态：1=有班次 2=休息日 3=未排班
	Status                   string // 处理状态：0=待处理 1=已完成 2=失败
	GroupId                  string // 飞书考勤组 ID，仅排障用；判定不依赖
	ShiftId                  string // 飞书班次 ID，仅排障用；判定不依赖
	ShiftName                string //
	ShiftOnTime              string // 班次快照：应上班时间
	ShiftOffTime             string // 班次快照：应下班时间，跨天班为次日时刻
	CheckinWindowStart       string // 班次快照：上班打卡窗口起始
	CheckinWindowEnd         string // 班次快照：上班打卡窗口结束
	CheckoutWindowStart      string // 班次快照：下班打卡窗口起始
	CheckoutWindowEnd        string // 班次快照：下班打卡窗口结束
	RestSegments             string // 班次快照：休息段 JSON 数组
	LateMinutesAsLate        string // 班次快照：迟到阈值（分钟）
	LateMinutesAsSeriousLate string // 班次快照：严重迟到阈值（分钟）
	LateMinutesAsLack        string // 班次快照：超过即按缺卡计的迟到分钟数
	EarlyMinutesAsEarly      string // 班次快照：早退阈值（分钟）
	EarlyMinutesAsLack       string // 班次快照：超过即按缺卡计的早退分钟数
	IsFlexible               string // 班次快照：是否弹性班次
	FlexibleMinutes          string // 班次快照：弹性分钟数
	LateOffLateOnRule        string // 班次快照：晚走晚到规则 JSON
	CheckInRecordId          string // 飞书 user_tasks 给出的上班卡 record_id
	CheckOutRecordId         string // 飞书 user_tasks 给出的下班卡 record_id
	CheckInTime              string // 上班卡实际打卡时间
	CheckOutTime             string // 下班卡实际打卡时间
	CheckInIsField           string // 上班卡是否外勤：0=场内 1=外勤
	CheckOutIsField          string // 下班卡是否外勤：0=场内 1=外勤
	CheckInStatus            string // 上班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 2=迟到 3=严重迟到 5=缺卡 6=休息 7=未排班
	CheckOutStatus           string // 下班判定状态（字典 linapro_attend_status）：0=未判定 1=正常 4=早退 5=缺卡 6=休息 7=未排班
	LateMinutes              string // 迟到分钟数（打卡时间截到分钟后的实际差值）
	EarlyMinutes             string // 早走分钟数（打卡时间截到分钟后的实际差值）
	CheckInLeaveType         string // 上班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休
	CheckOutLeaveType        string // 下班端被哪类单据覆盖（取值同字典 linapro_attend_doc_type）：0=无 1=请假 3=弹性调休
	CheckInDocNo             string // 覆盖上班端的单据号；空表示未覆盖
	CheckOutDocNo            string // 覆盖下班端的单据号；空表示未覆盖
	Remark                   string // 判定失败原因或对账备注
	RecalculatedAt           string // 最后一次本地重算时间
	CreatedAt                string //
	UpdatedAt                string //
}

// dailyColumns holds the columns for the table plugin_linapro_attend_daily.
var dailyColumns = DailyColumns{
	Id:                       "id",
	TenantId:                 "tenant_id",
	AppId:                    "app_id",
	EmpId:                    "emp_id",
	WorkDate:                 "work_date",
	ScheduleStatus:           "schedule_status",
	Status:                   "status",
	GroupId:                  "group_id",
	ShiftId:                  "shift_id",
	ShiftName:                "shift_name",
	ShiftOnTime:              "shift_on_time",
	ShiftOffTime:             "shift_off_time",
	CheckinWindowStart:       "checkin_window_start",
	CheckinWindowEnd:         "checkin_window_end",
	CheckoutWindowStart:      "checkout_window_start",
	CheckoutWindowEnd:        "checkout_window_end",
	RestSegments:             "rest_segments",
	LateMinutesAsLate:        "late_minutes_as_late",
	LateMinutesAsSeriousLate: "late_minutes_as_serious_late",
	LateMinutesAsLack:        "late_minutes_as_lack",
	EarlyMinutesAsEarly:      "early_minutes_as_early",
	EarlyMinutesAsLack:       "early_minutes_as_lack",
	IsFlexible:               "is_flexible",
	FlexibleMinutes:          "flexible_minutes",
	LateOffLateOnRule:        "late_off_late_on_rule",
	CheckInRecordId:          "check_in_record_id",
	CheckOutRecordId:         "check_out_record_id",
	CheckInTime:              "check_in_time",
	CheckOutTime:             "check_out_time",
	CheckInIsField:           "check_in_is_field",
	CheckOutIsField:          "check_out_is_field",
	CheckInStatus:            "check_in_status",
	CheckOutStatus:           "check_out_status",
	LateMinutes:              "late_minutes",
	EarlyMinutes:             "early_minutes",
	CheckInLeaveType:         "check_in_leave_type",
	CheckOutLeaveType:        "check_out_leave_type",
	CheckInDocNo:             "check_in_doc_no",
	CheckOutDocNo:            "check_out_doc_no",
	Remark:                   "remark",
	RecalculatedAt:           "recalculated_at",
	CreatedAt:                "created_at",
	UpdatedAt:                "updated_at",
}

// NewDailyDao creates and returns a new DAO object for table data access.
func NewDailyDao(handlers ...gdb.ModelHandler) *DailyDao {
	return &DailyDao{
		group:    "default",
		table:    "plugin_linapro_attend_daily",
		columns:  dailyColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *DailyDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *DailyDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *DailyDao) Columns() DailyColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *DailyDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *DailyDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *DailyDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
