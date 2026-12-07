// 本文件定义管理端「节假日日历」周期列表接口（任务 7.2，design D7）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// ListReq 是按年列出考勤周期的请求。
type ListReq struct {
	g.Meta `path:"/holidays/periods" method:"get" tags:"节假日日历" summary:"节假日日历周期列表" dc:"按年列出当前租户的 12 个考勤周期，一行一个周期（周期名取结束月份，起止日按租户配置的周期起始日计算，缺省 26 日），附带已保存的例外日期计数；计数为 0 表示该周期尚未配置。一次查询按全年区间取数后按周期分桶，不按日期或周期逐个查库。数据范围只支持「全部」与「本租户」，都按当前请求租户过滤" permission:"linapro-attend:holiday:list"`
	Year   int `json:"year" v:"required|between:2000,2100" dc:"年份，取值 2000~2100；返回周期名 year-01 至 year-12" eg:"2026"`
}

// ListRes 是周期列表响应。
type ListRes struct {
	List []*PeriodItem `json:"list" dc:"该年 12 个周期，按周期名升序" eg:"[]"`
}

// PeriodItem 是周期列表的一行。
type PeriodItem struct {
	Name          string `json:"name"          dc:"周期名，取周期结束月份，格式 YYYY-MM" eg:"2026-10"`
	StartDate     string `json:"startDate"     dc:"周期起始日（date-only，YYYY-MM-DD，含当天）" eg:"2026-09-26"`
	EndDate       string `json:"endDate"       dc:"周期结束日（date-only，YYYY-MM-DD，含当天）" eg:"2026-10-25"`
	Days          int    `json:"days"          dc:"已保存的例外日期总数；0 表示该周期尚未配置" eg:"14"`
	RestDays      int    `json:"restDays"      dc:"其中休息的天数（is_work=0，周末与法定节假日）" eg:"13"`
	WorkDays      int    `json:"workDays"      dc:"其中调休上班的天数（is_work=1）" eg:"1"`
	StatutoryDays int    `json:"statutoryDays" dc:"其中法定节假日的天数" eg:"7"`
}
