// 本文件读取 linapro-attend 定时任务的启停开关：jobs_enabled 总开关与各任务的 <job>_enabled 单任务开关。
//
// 开关只在任务注册阶段读取一次，修改后需要重启宿主才生效；缺省全部为 true，线上不配置也能照常运行。
// 关闭一个任务只是不向宿主声明它，插件其余能力（事件接入、路由、手动重拉、启用后同步）不受影响。
// 与 linapro-recruit-pipeline 的开关口径一致，只是总开关改用 jobs_enabled，避免与考勤组、班次的
// 镜像同步（shiftsync）混淆。

package cron

import (
	"context"

	"lina-core/pkg/plugin/capability/hostconfigcap"
)

const (
	// jobsEnabledKey 是本插件全部定时任务的总开关，缺省 true。置 false 时一个任务都不声明——
	// 用于本地开发，避免本地库被线上飞书考勤数据覆盖。
	jobsEnabledKey = "plugin.linapro-attend.jobs_enabled"
	// jobEnabledKeyPrefix 与 jobEnabledKeySuffix 拼出单任务开关键，例如 prebuild_enabled。
	// 与总开关同时为 true 时该任务才会注册。
	jobEnabledKeyPrefix = "plugin.linapro-attend."
	jobEnabledKeySuffix = "_enabled"
)

// job 标识本插件的定时任务，取值同时作为单任务开关键的前缀。
type job string

const (
	// jobPrebuild 是每天 00:05 的考勤日预建。
	jobPrebuild job = "prebuild"
	// jobAttribution 是每分钟一轮的打卡归属 worker。
	jobAttribution job = "attribution"
	// jobSettle 是每小时 :00 / :30 的窗口关闭结算。
	jobSettle job = "settle"
	// jobRefresh 是每小时 :15 / :45 的排班刷新。
	jobRefresh job = "refresh"
	// jobReconcile 是每天 04:10 的每日对账。
	jobReconcile job = "reconcile"
)

// jobsEnabled 读取全部定时任务的总开关，缺省 true。
func jobsEnabled(ctx context.Context, hc hostconfigcap.Service) bool {
	return boolOrTrue(ctx, hc, jobsEnabledKey)
}

// jobEnabled 读取单个定时任务的开关（<job>_enabled），缺省 true。
// 只管该任务自身；总开关由调用方另行判断。
func jobEnabled(ctx context.Context, hc hostconfigcap.Service, j job) bool {
	return boolOrTrue(ctx, hc, jobEnabledKeyPrefix+string(j)+jobEnabledKeySuffix)
}

// boolOrTrue 读取指定配置键的布尔值；配置能力缺失或读取失败时返回 true，
// 保证漏配开关不会把线上全部定时任务静默停掉。
func boolOrTrue(ctx context.Context, hc hostconfigcap.Service, key string) bool {
	if hc == nil {
		return true
	}
	enabled, err := hc.Bool(ctx, key, true)
	if err != nil {
		return true
	}
	return enabled
}
