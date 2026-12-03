// ==========================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// ==========================================================================

package internal

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
)

// DocumentDao is the data access object for the table plugin_linapro_attend_document.
type DocumentDao struct {
	table    string             // table is the underlying table name of the DAO.
	group    string             // group is the database configuration group name of the current DAO.
	columns  DocumentColumns    // columns contains all the column names of Table for convenient usage.
	handlers []gdb.ModelHandler // handlers for customized model modification.
}

// DocumentColumns defines and stores column names for the table plugin_linapro_attend_document.
type DocumentColumns struct {
	Id            string //
	TenantId      string //
	DocNo         string // 本地单据号，同时作为飞书审批实例的 uuid 防重键
	DocType       string // 单据类型：1=请假 2=加班 3=弹性调休
	EmpId         string // 申请人内部 EmpID
	EmployeeNo    string // 申请人工号
	EmployeeName  string // 申请人姓名快照，避免列表回查员工目录
	Position      string // 职务快照，员工在表单里手填
	Status        string // 单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销
	LeaveType     string // 假期类型：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；非请假单为 0
	StartTime     string // 请假 / 调休时段开始；加班单为加班开始
	EndTime       string // 请假 / 调休时段结束；加班单为加班结束
	DurationDays  string // 时长（天）：年假 / 调休 / 婚假 / 陪产假与加班单使用
	DurationHours string // 时长（小时）：病假 / 事假使用
	OtDate        string // 加班日期：加班单与弹性调休使用
	OtHours       string // 加班小时数（向下取整）：弹性调休使用
	OtComp        string // 加班补偿：1=加班费 2=调休 3=两者都要；非加班单为 0
	Reason        string // 请假 / 加班事由
	Attachments   string // 附件与图片：飞书审批文件 code 与文件名的 JSON 数组
	AppId         string // 提交审批使用的飞书应用 app_id
	InstanceCode  string // 飞书审批实例 code；创建成功后回填
	CreatedAt     string //
	UpdatedAt     string //
	DeletedAt     string //
}

// documentColumns holds the columns for the table plugin_linapro_attend_document.
var documentColumns = DocumentColumns{
	Id:            "id",
	TenantId:      "tenant_id",
	DocNo:         "doc_no",
	DocType:       "doc_type",
	EmpId:         "emp_id",
	EmployeeNo:    "employee_no",
	EmployeeName:  "employee_name",
	Position:      "position",
	Status:        "status",
	LeaveType:     "leave_type",
	StartTime:     "start_time",
	EndTime:       "end_time",
	DurationDays:  "duration_days",
	DurationHours: "duration_hours",
	OtDate:        "ot_date",
	OtHours:       "ot_hours",
	OtComp:        "ot_comp",
	Reason:        "reason",
	Attachments:   "attachments",
	AppId:         "app_id",
	InstanceCode:  "instance_code",
	CreatedAt:     "created_at",
	UpdatedAt:     "updated_at",
	DeletedAt:     "deleted_at",
}

// NewDocumentDao creates and returns a new DAO object for table data access.
func NewDocumentDao(handlers ...gdb.ModelHandler) *DocumentDao {
	return &DocumentDao{
		group:    "default",
		table:    "plugin_linapro_attend_document",
		columns:  documentColumns,
		handlers: handlers,
	}
}

// DB retrieves and returns the underlying raw database management object of the current DAO.
func (dao *DocumentDao) DB() gdb.DB {
	return g.DB(dao.group)
}

// Table returns the table name of the current DAO.
func (dao *DocumentDao) Table() string {
	return dao.table
}

// Columns returns all column names of the current DAO.
func (dao *DocumentDao) Columns() DocumentColumns {
	return dao.columns
}

// Group returns the database configuration group name of the current DAO.
func (dao *DocumentDao) Group() string {
	return dao.group
}

// Ctx creates and returns a Model for the current DAO. It automatically sets the context for the current operation.
func (dao *DocumentDao) Ctx(ctx context.Context) *gdb.Model {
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
func (dao *DocumentDao) Transaction(ctx context.Context, f func(ctx context.Context, tx gdb.TX) error) (err error) {
	return dao.Ctx(ctx).Transaction(ctx, f)
}
