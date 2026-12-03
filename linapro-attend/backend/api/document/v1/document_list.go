// 本文件定义管理端单据列表接口（任务 6.1d，design D10）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// ListReq 是管理端单据列表请求。
type ListReq struct {
	g.Meta   `path:"/documents" method:"get" tags:"考勤单据" summary:"单据列表" dc:"按当前租户分页查询请假、加班、弹性调休单据，按创建时间倒序。数据范围只支持「全部」与「本租户」，两者都按当前请求租户过滤；角色数据范围为部门或本人时拒绝访问。员工姓名、工号取单据上的快照，不回查员工目录" permission:"linapro-attend:document:list"`
	EmpId    int64 `json:"empId"    dc:"只看某个员工（内部 EmpID）；不传或为 0 表示本租户全部员工" eg:"8101"`
	DocType  int   `json:"docType"  dc:"单据类型：1=请假 2=加班 3=弹性调休；不传或为 0 表示全部类型" eg:"1"`
	Status   int   `json:"status"   dc:"单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销；不传或为 0 表示全部状态" eg:"2"`
	From     int64 `json:"from"     dc:"时段筛选起点（Unix timestamp in milliseconds）：只返回结束时间晚于它的单据；不传表示不限" eg:"1795449600000"`
	To       int64 `json:"to"       dc:"时段筛选终点（Unix timestamp in milliseconds）：只返回开始时间早于它的单据；不传表示不限" eg:"1798041600000"`
	PageNum  int   `json:"pageNum"  dc:"页码，从 1 开始；不传默认 1" eg:"1"`
	PageSize int   `json:"pageSize" dc:"每页条数，不传默认 20，最大 100（超过按 100 处理）" eg:"20"`
}

// ListRes 是管理端单据列表响应。
type ListRes struct {
	List  []*DocumentItem `json:"list"  dc:"当页单据，按创建时间倒序" eg:"[]"`
	Total int             `json:"total" dc:"满足条件的单据总数" eg:"35"`
}

// DocumentItem 是管理端单据的展示投影（列表与详情共用）。
type DocumentItem struct {
	DocNo         string  `json:"docNo"         dc:"本地单据号，同时作为飞书审批实例的 uuid" eg:"LV20261120093000a1b2c3d4"`
	DocType       int     `json:"docType"       dc:"单据类型：1=请假 2=加班 3=弹性调休" eg:"1"`
	Status        int     `json:"status"        dc:"单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销" eg:"1"`
	EmpId         int64   `json:"empId"         dc:"申请人内部 EmpID" eg:"8101"`
	EmployeeNo    string  `json:"employeeNo"    dc:"申请人工号快照" eg:"HG0123"`
	EmployeeName  string  `json:"employeeName"  dc:"申请人姓名快照" eg:"张三"`
	Position      string  `json:"position"      dc:"职务快照，员工提交时手填" eg:"运营专员"`
	LeaveType     int     `json:"leaveType"     dc:"假期类型（仅请假单）：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；其他单据为 0" eg:"1"`
	StartTime     int64   `json:"startTime"     dc:"开始时间（Unix timestamp in milliseconds）：请假为请假开始，加班为上班打卡，弹性调休为调休开始" eg:"1795483800000"`
	EndTime       int64   `json:"endTime"       dc:"结束时间（Unix timestamp in milliseconds）：请假为请假结束，加班为下班打卡，弹性调休为调休结束" eg:"1795516200000"`
	DurationDays  float64 `json:"durationDays"  dc:"时长（天）：年假、调休、婚假、陪产假与加班单使用；按小时的假期为 0" eg:"1"`
	DurationHours float64 `json:"durationHours" dc:"时长（小时）：病假、事假使用；按天的假期为 0" eg:"0"`
	OtDate        string  `json:"otDate"        dc:"加班日期，date-only 格式 YYYY-MM-DD（加班单与弹性调休）；其他单据为空串" eg:"2026-11-22"`
	OtHours       float64 `json:"otHours"       dc:"加班小时数（弹性调休，向下取整）；其他单据为 0" eg:"2"`
	OtComp        int     `json:"otComp"        dc:"加班补偿（仅加班单）：1=加班费 2=调休 3=两者都要（法定节假日）；其他单据为 0" eg:"2"`
	Reason        string  `json:"reason"        dc:"请假或加班事由" eg:"家中有事"`
	InstanceCode  string  `json:"instanceCode"  dc:"飞书审批实例 code；尚未创建实例时为空串" eg:"8DCC0711-5608-426C-B92B-F57609681EFB"`
	CreatedAt     int64   `json:"createdAt"     dc:"提交时间（Unix timestamp in milliseconds）" eg:"1795483000000"`
	UpdatedAt     int64   `json:"updatedAt"     dc:"最后更新时间（Unix timestamp in milliseconds），审批结果入账时更新" eg:"1795490000000"`
}
