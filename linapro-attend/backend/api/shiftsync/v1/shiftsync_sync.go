// 本文件定义考勤组与班次镜像同步的触发接口。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// SyncReq 是手动触发考勤组与班次同步的请求。
//
// 同步会逐个应用拉取飞书的考勤组详情与班次列表并覆盖本地镜像，耗时随应用内考勤组数量增长；
// 请求同步返回结果明细，不在响应里重试。
type SyncReq struct {
	g.Meta `path:"/shift-syncs" method:"post" tags:"考勤组与班次" summary:"手动同步考勤组与班次" dc:"立即从飞书拉取全部应用的考勤组与班次并覆盖本地镜像表，飞书侧已不存在的行标记为已删除（不硬删）；单个飞书接口失败会重试，仍失败则跳过该部分、沿用已有镜像并告警；HR 在飞书侧改完考勤组或班次后无需等到每日定时任务。返回各应用的写入条数与失败原因，部分应用失败不影响其余应用" permission:"linapro-attend:shift-sync:sync"`
}

// SyncRes 是同步结果。
type SyncRes struct {
	Items   []*SyncAppItem `json:"items" dc:"各应用的同步结果，顺序与配置中的应用一致" eg:"[]"`
	Success bool           `json:"success" dc:"是否至少有一个应用同步成功" eg:"true"`
}

// SyncAppItem 是单个应用的同步结果。
type SyncAppItem struct {
	AppID        string `json:"appId"        dc:"飞书应用 app_id" eg:"cli_a94972d0dc385bca"`
	AppName      string `json:"appName"      dc:"应用显示名" eg:"霍尔果斯"`
	GroupCount   int    `json:"groupCount"   dc:"本次写入的考勤组数" eg:"6"`
	ShiftCount   int    `json:"shiftCount"   dc:"本次写入的班次数" eg:"12"`
	GroupDeleted int    `json:"groupDeleted" dc:"本次新标记为已删除的考勤组数（飞书侧已不存在；此前已标记的不重复计数）" eg:"0"`
	ShiftDeleted int    `json:"shiftDeleted" dc:"本次新标记为已删除的班次数（飞书侧已不存在；此前已标记的不重复计数）" eg:"1"`
	Error        string `json:"error"        dc:"该应用同步失败的原因；为空表示成功" eg:""`
}
