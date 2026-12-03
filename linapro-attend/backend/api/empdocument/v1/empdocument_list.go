// 本文件定义员工端「我的单据」列表接口（任务 6.1d，design D10）。
//
// 员工端路由挂 empcap.EmpAuth()，不挂宿主权限中间件，因此不声明 permission；数据范围固定为本人。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// ListReq 是员工端「我的单据」列表请求。
type ListReq struct {
	g.Meta   `path:"/documents" method:"get" tags:"员工端-考勤单据" summary:"我的单据" dc:"员工分页查看本人的请假、加班、弹性调休单据，按创建时间倒序。员工身份取自员工 JWT（Authorization: Bearer），只返回本人在本租户的单据"`
	DocType  int `json:"docType"  dc:"单据类型：1=请假 2=加班 3=弹性调休；不传或为 0 表示全部类型" eg:"1"`
	Status   int `json:"status"   dc:"单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销；不传或为 0 表示全部状态" eg:"1"`
	PageNum  int `json:"pageNum"  dc:"页码，从 1 开始；不传默认 1" eg:"1"`
	PageSize int `json:"pageSize" dc:"每页条数，不传默认 20，最大 100（超过按 100 处理）" eg:"20"`
}

// ListRes 是员工端「我的单据」列表响应。
type ListRes struct {
	List  []*DocumentItem `json:"list"  dc:"当页单据，按创建时间倒序" eg:"[]"`
	Total int             `json:"total" dc:"本人满足条件的单据总数" eg:"6"`
}

// DocumentItem 是员工端单据的展示投影（列表与详情共用），不含申请人工号、飞书实例等管理字段。
type DocumentItem struct {
	DocNo         string  `json:"docNo"         dc:"本地单据号" eg:"LV20261120093000a1b2c3d4"`
	DocType       int     `json:"docType"       dc:"单据类型：1=请假 2=加班 3=弹性调休" eg:"1"`
	Status        int     `json:"status"        dc:"单据状态：1=审批中 2=已通过 3=已拒绝 4=已撤回 5=已撤销" eg:"1"`
	Position      string  `json:"position"      dc:"提交时填写的职务" eg:"运营专员"`
	LeaveType     int     `json:"leaveType"     dc:"假期类型（仅请假单）：1=年假 2=病假 3=调休 4=事假 5=婚假 6=陪产假；其他单据为 0" eg:"1"`
	StartTime     int64   `json:"startTime"     dc:"开始时间（Unix timestamp in milliseconds）" eg:"1795483800000"`
	EndTime       int64   `json:"endTime"       dc:"结束时间（Unix timestamp in milliseconds）" eg:"1795516200000"`
	DurationDays  float64 `json:"durationDays"  dc:"时长（天）；按小时的假期为 0" eg:"1"`
	DurationHours float64 `json:"durationHours" dc:"时长（小时）；按天的假期为 0" eg:"0"`
	OtDate        string  `json:"otDate"        dc:"加班日期，date-only 格式 YYYY-MM-DD（加班单与弹性调休）；其他单据为空串" eg:"2026-11-22"`
	OtHours       float64 `json:"otHours"       dc:"加班小时数（弹性调休）；其他单据为 0" eg:"2"`
	OtComp        int     `json:"otComp"        dc:"加班补偿（仅加班单）：1=加班费 2=调休 3=两者都要；其他单据为 0" eg:"2"`
	Reason        string  `json:"reason"        dc:"请假或加班事由" eg:"家中有事"`
	CreatedAt     int64   `json:"createdAt"     dc:"提交时间（Unix timestamp in milliseconds）" eg:"1795483000000"`
}
