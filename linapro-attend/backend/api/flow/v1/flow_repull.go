// 本文件定义管理端「按日期区间重拉」接口（任务 8.4d，design D22「手动重拉」）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// RepullReq 是一次手动重拉的请求。
type RepullReq struct {
	g.Meta               `path:"/flows/repulls" method:"post" tags:"打卡流水" summary:"按日期区间重拉" dc:"服务不可用超过飞书事件重试窗口后补数据，或 HR 改完飞书配置后立即重算：先同步考勤组与班次镜像，再补拉区间内的飞书打卡流水（按 record_id 幂等，已有的不动），最后重拉排班与打卡结果并重算区间内的每日记录。只处理当前租户的需打卡成员；过去的日期只更新已有记录、不新建。勾选强制刷新时不比较班次 id、一律按飞书当前班次定义重写快照并重算，只允许区间全部落在当前考勤周期内。请求同步执行，人数多时可能耗时数分钟；部分应用失败不让请求失败，失败原因在响应里逐应用列出" permission:"linapro-attend:flow:repull"`
	DateFrom             string   `json:"dateFrom"             v:"required|date" dc:"重拉的考勤日起点（date-only，YYYY-MM-DD，含当天）" eg:"2026-11-26"`
	DateTo               string   `json:"dateTo"               v:"required|date" dc:"重拉的考勤日终点（date-only，YYYY-MM-DD，含当天）；不能晚于今天，与起点相差最多 31 天" eg:"2026-11-30"`
	EmployeeNos          []string `json:"employeeNos"          dc:"指定员工的工号，最多 200 个；不传或为空表示当前租户全体需打卡成员。不在本租户任何考勤组需打卡成员里的工号不报错，在响应 notFoundEmployeeNos 中列出" eg:"[\"HG0123\",\"HG0456\"]"`
	ForceRefreshSnapshot bool     `json:"forceRefreshSnapshot" dc:"是否强制按当前班次刷新快照：true=不比较班次 id、按飞书当前班次定义重写区间内全部记录的快照并重算（结果可能变化且不可撤销，只允许当前考勤周期，超出时拒绝）；false=班次 id 没变就保留原快照（默认）" eg:"false"`
}

// RepullRes 是一次手动重拉的结果；除注明外，计数单位是人员 × 考勤日。
type RepullRes struct {
	DateFrom             string           `json:"dateFrom"             dc:"实际处理的考勤日起点（date-only，YYYY-MM-DD）" eg:"2026-11-26"`
	DateTo               string           `json:"dateTo"               dc:"实际处理的考勤日终点（date-only，YYYY-MM-DD）" eg:"2026-11-30"`
	ForceRefreshSnapshot bool             `json:"forceRefreshSnapshot" dc:"本次是否强制刷新了快照" eg:"false"`
	MirrorFailedApps     []string         `json:"mirrorFailedApps"     dc:"考勤组与班次镜像同步失败、改用现有镜像继续的应用 app_id；全部失败时为 [\"全部应用\"]" eg:"[]"`
	Members              int              `json:"members"              dc:"参与重拉的需打卡成员数（人，按飞书应用分别计数）" eg:"42"`
	FetchedFlows         int              `json:"fetchedFlows"         dc:"从飞书补拉到的打卡流水条数" eg:"336"`
	InsertedFlows        int              `json:"insertedFlows"        dc:"本地原来没有、本次新写入的打卡流水条数（已有的按 record_id 跳过）" eg:"12"`
	Rewritten            int              `json:"rewritten"            dc:"重写了班次快照并重算的记录数" eg:"5"`
	Unchanged            int              `json:"unchanged"            dc:"班次没变、保留原快照的记录数；强制刷新时为 0" eg:"200"`
	Skipped              int              `json:"skipped"              dc:"排到默认班次或班次补不进镜像而保持原样的记录数（已告警）" eg:"0"`
	MissingPast          int              `json:"missingPast"          dc:"过去的日期没有每日记录、按口径不新建的人天数" eg:"3"`
	Prebuilt             int              `json:"prebuilt"             dc:"今天缺记录、当场补建的记录数" eg:"1"`
	Attributed           int              `json:"attributed"           dc:"按飞书打卡结果重写了上下班卡并重算的记录数" eg:"205"`
	NotFoundEmployeeNos  []string         `json:"notFoundEmployeeNos"  dc:"指定了但不在本租户任何考勤组需打卡成员里的工号，这些人没有重拉" eg:"[]"`
	Failures             []*RepullFailure `json:"failures"             dc:"没做完的部分，按应用列出；为空表示全部完成" eg:"[]"`
}

// RepullFailure 是一个应用没做完的部分。
type RepullFailure struct {
	AppId  string `json:"appId"  dc:"飞书应用 app_id" eg:"cli_a94972d0dc385bca"`
	Reason string `json:"reason" dc:"失败原因，多条以「；」连接" eg:"查询 50 人 20261126~20261130 的打卡结果失败"`
}
