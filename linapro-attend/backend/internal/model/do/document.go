// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Document is the golang structure of table plugin_linapro_attend_document for DAO operations like Where/Data.
type Document struct {
	g.Meta        `orm:"table:plugin_linapro_attend_document, do:true"`
	Id            any        //
	TenantId      any        //
	DocNo         any        // 本地单据号，同时作为飞书审批实例的 uuid 防重键
	DocType       any        // 单据类型：1=请假 2=加班 3=弹性调休
	EmpId         any        // 申请人内部 EmpID
	EmployeeNo    any        // 申请人工号
	EmployeeName  any        // 申请人姓名快照，避免列表回查员工目录
	Position      any        // 职务快照，员工在表单里手填
	Status        any        // 单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销
	LeaveType     any        // 假期类型：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；非请假单为 0
	StartTime     *time.Time // 请假 / 调休时段开始；加班单为加班开始
	EndTime       *time.Time // 请假 / 调休时段结束；加班单为加班结束
	DurationDays  any        // 时长（天）：年假 / 调休 / 婚假 / 陪产假与加班单使用
	DurationHours any        // 时长（小时）：病假 / 事假使用
	OtDate        any        // 加班日期：加班单与弹性调休使用
	OtHours       any        // 加班小时数（向下取整）：弹性调休使用
	OtComp        any        // 加班补偿：1=加班费 2=调休 3=两者都要；非加班单为 0
	Reason        any        // 请假 / 加班事由
	Attachments   any        // 附件与图片：飞书审批文件 code 与文件名的 JSON 数组
	AppId         any        // 提交审批使用的飞书应用 app_id
	InstanceCode  any        // 飞书审批实例 code；创建成功后回填
	CreatedAt     *time.Time //
	UpdatedAt     *time.Time //
	DeletedAt     *time.Time //
}
