// 本文件定义「当前考勤周期」查询接口：管理端手动重拉据此判断能否勾选强制刷新（design D6）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// CurrentReq 是查询当前考勤周期的请求。
type CurrentReq struct {
	g.Meta `path:"/periods/current" method:"get" tags:"考勤周期" summary:"当前考勤周期" dc:"返回当前租户今天所在的考勤周期（上月起始日至本月起始日前一天，起始日读租户配置 plugin.linapro-attend.cycle_start_day，缺失或非法时按 26 日）。管理端手动重拉用它判断「强制按当前班次刷新快照」能否勾选：区间必须全部落在该周期内" permission:"linapro-attend:flow:repull"`
}

// CurrentRes 是当前考勤周期。
type CurrentRes struct {
	Name      string `json:"name"      dc:"周期名，取周期结束月份，格式 YYYY-MM" eg:"2026-12"`
	StartDate string `json:"startDate" dc:"周期起始日（date-only，YYYY-MM-DD，含当天）" eg:"2026-11-26"`
	EndDate   string `json:"endDate"   dc:"周期结束日（date-only，YYYY-MM-DD，含当天）" eg:"2026-12-25"`
	Today     string `json:"today"     dc:"服务端的今天（date-only，YYYY-MM-DD），重拉区间的终点不能晚于它" eg:"2026-11-30"`
}
