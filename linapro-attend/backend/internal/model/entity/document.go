// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Document is the golang structure for table document.
type Document struct {
	Id            int64      `json:"id"            orm:"id"             description:""`
	TenantId      int        `json:"tenantId"      orm:"tenant_id"      description:""`
	DocNo         string     `json:"docNo"         orm:"doc_no"         description:"本地单据号，同时作为飞书审批实例的 uuid 防重键"`
	DocType       int        `json:"docType"       orm:"doc_type"       description:"单据类型：1=请假 2=加班 3=弹性调休"`
	EmpId         int64      `json:"empId"         orm:"emp_id"         description:"申请人内部 EmpID"`
	EmployeeNo    string     `json:"employeeNo"    orm:"employee_no"    description:"申请人工号"`
	EmployeeName  string     `json:"employeeName"  orm:"employee_name"  description:"申请人姓名快照，避免列表回查员工目录"`
	Position      string     `json:"position"      orm:"position"       description:"职务快照，员工在表单里手填"`
	Status        int        `json:"status"        orm:"status"         description:"单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销"`
	LeaveType     int        `json:"leaveType"     orm:"leave_type"     description:"假期类型：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；非请假单为 0"`
	StartTime     *time.Time `json:"startTime"     orm:"start_time"     description:"请假 / 调休时段开始；加班单为加班开始"`
	EndTime       *time.Time `json:"endTime"       orm:"end_time"       description:"请假 / 调休时段结束；加班单为加班结束"`
	DurationDays  float64    `json:"durationDays"  orm:"duration_days"  description:"时长（天）：年假 / 调休 / 婚假 / 陪产假与加班单使用"`
	DurationHours float64    `json:"durationHours" orm:"duration_hours" description:"时长（小时）：病假 / 事假使用"`
	OtDate        time.Time  `json:"otDate"        orm:"ot_date"        description:"加班日期：加班单与弹性调休使用"`
	OtHours       float64    `json:"otHours"       orm:"ot_hours"       description:"加班小时数（向下取整）：弹性调休使用"`
	OtComp        int        `json:"otComp"        orm:"ot_comp"        description:"加班补偿：1=加班费 2=调休 3=两者都要；非加班单为 0"`
	Reason        string     `json:"reason"        orm:"reason"         description:"请假 / 加班事由"`
	Attachments   string     `json:"attachments"   orm:"attachments"    description:"附件与图片：飞书审批文件 code 与文件名的 JSON 数组"`
	AppId         string     `json:"appId"         orm:"app_id"         description:"提交审批使用的飞书应用 app_id"`
	InstanceCode  string     `json:"instanceCode"  orm:"instance_code"  description:"飞书审批实例 code；创建成功后回填"`
	CreatedAt     *time.Time `json:"createdAt"     orm:"created_at"     description:""`
	UpdatedAt     *time.Time `json:"updatedAt"     orm:"updated_at"     description:""`
	DeletedAt     *time.Time `json:"deletedAt"     orm:"deleted_at"     description:""`
}
