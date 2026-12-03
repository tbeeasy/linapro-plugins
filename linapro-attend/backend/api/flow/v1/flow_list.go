// 本文件定义管理端「打卡流水」列表接口（任务 9.5，design D10 数据范围）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// ListReq 是管理端打卡流水列表请求。
type ListReq struct {
	g.Meta     `path:"/flows" method:"get" tags:"打卡流水" summary:"打卡流水列表" dc:"按当前租户分页查询飞书打卡流水（事件落库、归属补写与手动重拉补拉的都在内），按打卡时间倒序。日期区间必填且最多 31 天；数据范围只支持「全部」与「本租户」，两者都按当前请求租户过滤，角色数据范围为部门或本人时拒绝访问。员工姓名与工号按当页员工批量取自员工目录" permission:"linapro-attend:flow:list"`
	DateFrom   string `json:"dateFrom"   v:"required|date" dc:"打卡日期起点（date-only，YYYY-MM-DD，含当天）" eg:"2026-11-26"`
	DateTo     string `json:"dateTo"     v:"required|date" dc:"打卡日期终点（date-only，YYYY-MM-DD，含当天）；与起点相差最多 31 天" eg:"2026-11-30"`
	EmployeeNo string `json:"employeeNo" dc:"只看某个员工的工号；不传表示本租户全部员工，工号不在本租户时返回空列表" eg:"HG0123"`
	PageNum    int    `json:"pageNum"    dc:"页码，从 1 开始；不传默认 1" eg:"1"`
	PageSize   int    `json:"pageSize"   dc:"每页条数，不传默认 20，最大 100（超过按 100 处理）" eg:"20"`
}

// ListRes 是管理端打卡流水列表响应。
type ListRes struct {
	List  []*FlowItem `json:"list"  dc:"当页流水，按打卡时间倒序" eg:"[]"`
	Total int         `json:"total" dc:"满足条件的流水总数" eg:"128"`
}

// FlowItem 是一条打卡流水的展示投影。
type FlowItem struct {
	Id           int64  `json:"id"           dc:"流水主键" eg:"10086"`
	RecordId     string `json:"recordId"     dc:"飞书流水唯一 ID（落库幂等键）" eg:"7708959100901575934"`
	AppId        string `json:"appId"        dc:"推送或补拉该流水的飞书应用 app_id" eg:"cli_a94972d0dc385bca"`
	EmpId        int64  `json:"empId"        dc:"员工内部 EmpID" eg:"8101"`
	EmployeeNo   string `json:"employeeNo"   dc:"员工工号（取自员工目录；目录里查不到时为空串）" eg:"HG0123"`
	EmployeeName string `json:"employeeName" dc:"员工姓名（取自员工目录；目录里查不到时为空串）" eg:"张三"`
	CheckTime    int64  `json:"checkTime"    dc:"实际打卡时间（Unix timestamp in milliseconds）；补卡流水为被补的时间" eg:"1794881909000"`
	FlowType     int    `json:"flowType"     dc:"流水类型：0=本人打卡 2=补卡" eg:"0"`
	IsField      int    `json:"isField"      dc:"是否外勤卡：0=否 1=是" eg:"0"`
	IsWifi       int    `json:"isWifi"       dc:"是否 Wi-Fi 打卡：0=否 1=是" eg:"1"`
	Ssid         string `json:"ssid"         dc:"Wi-Fi 名称；非 Wi-Fi 打卡为空串" eg:"XINGJIA"`
	LocationName string `json:"locationName" dc:"打卡地址文字；外勤卡唯一的定位依据" eg:"XINGJIA(AC:FC:82:84:2D:D8)"`
	Comment      string `json:"comment"      dc:"员工填写的打卡备注" eg:""`
	CreatedAt    int64  `json:"createdAt"    dc:"本地入库时间（Unix timestamp in milliseconds）；与打卡时间相差很大的通常是补写或补拉的流水" eg:"1794881915000"`
}
