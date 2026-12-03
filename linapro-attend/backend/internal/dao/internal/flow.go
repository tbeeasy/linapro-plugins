// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// FlowDao is the data access object for the table plugin_linapro_attend_flow.
type FlowDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  FlowColumns        // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// FlowColumns defines and stores column names for the table plugin_linapro_attend_flow.
type FlowColumns struct {
	Id           string //
	TenantId     string // 所属租户；由身份映射推出，不从回调地址推断
	AppId        string // 推送该流水的飞书应用 app_id
	RecordId     string // 飞书流水唯一 ID，落库幂等键
	EmpId        string // 员工内部 EmpID；解析不到为 0 并告警，不丢数据
	EmployeeNo   string // 员工工号（飞书事件内携带）
	LarkUserId   string // 飞书 user_id 原值，供 EmpID 未解析时人工补映射
	CheckTime    string // 实际打卡时间；补卡流水保留被补时间
	FlowType     string // 流水类型：0=本人打卡 2=补卡
	IsField      string // 是否外勤卡：0=场内 1=外勤；外勤卡经纬度为 0
	IsWifi       string // 是否 Wi-Fi 打卡
	Ssid         string // Wi-Fi 名称
	Bssid        string // Wi-Fi 热点 MAC
	LocationName string // 打卡地址文字；外勤卡唯一的定位依据
	Latitude     string // 纬度；外勤卡实测为 0，不得用于距离校验
	Longitude    string // 经度；外勤卡实测为 0，不得用于距离校验
	PhotoUrls    string // 打卡照片地址，多个以逗号拼接
	Comment      string // 打卡备注（员工填写）
	RiskResult   string // 飞书风险识别结果；空表示未识别
	EventId      string // 事件 ID，仅用于排障，不参与去重
	CreatedAt    string //
	UpdatedAt    string //
}

// flowColumns holds the columns for the table plugin_linapro_attend_flow.
var flowColumns = FlowColumns{
	Id:           "id",
	TenantId:     "tenant_id",
	AppId:        "app_id",
	RecordId:     "record_id",
	EmpId:        "emp_id",
	EmployeeNo:   "employee_no",
	LarkUserId:   "lark_user_id",
	CheckTime:    "check_time",
	FlowType:     "flow_type",
	IsField:      "is_field",
	IsWifi:       "is_wifi",
	Ssid:         "ssid",
	Bssid:        "bssid",
	LocationName: "location_name",
	Latitude:     "latitude",
	Longitude:    "longitude",
	PhotoUrls:    "photo_urls",
	Comment:      "comment",
	RiskResult:   "risk_result",
	EventId:      "event_id",
	CreatedAt:    "created_at",
	UpdatedAt:    "updated_at",
}

// NewFlowDao creates and returns a new DAO object for table data access.
func NewFlowDao(handlers ...gdb.ModelHandler) *FlowDao {
	return &FlowDao{
		group:    "default",
		table:    "plugin_linapro_attend_flow",
		columns:  flowColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *FlowDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *FlowDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *FlowDao) Columns() FlowColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *FlowDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *FlowDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *FlowDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
