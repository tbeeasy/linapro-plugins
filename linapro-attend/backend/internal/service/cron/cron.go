// Package cron 统一注册 linapro-attend 的定时任务（.agents/rules/backend-go.md「定时任务要求」）。
//
// 本组件只负责任务注册与调度挂接：任务名、cron 表达式。任务的业务逻辑在各自的服务里
// （预建、排班刷新与每日对账在 daytask，打卡归属在 attribution，缺卡结算在 daily），这里不写业务。
//
// 挂接方式：经宿主 plugin.Jobs() 注册为插件托管任务，由宿主任务调度执行（单实例并发、超时、执行日志）。
// 是否声明某个任务由 jobs_enabled 总开关与各任务 <job>_enabled 单任务开关决定（见 cron_switch.go），
// 两者都在注册阶段读取一次，改值需重启宿主。
//
// 本插件按单节点部署设计（2026-11-20 用户确认），处理函数不做主节点判断：宿主传给托管任务的 registrar
// 的 IsPrimaryNode() 恒为 true，判断不起作用。以后要多节点部署时，改用宿主 lockcap，每轮抢锁再执行。
package cron

import (
	"context"

	"lina-core/pkg/plugin/pluginhost"

	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
)

// Service 向宿主注册本插件的定时任务。
type Service interface {
	// Register 向宿主任务调度注册本插件的全部定时任务：每天 00:05 的考勤日预建、每分钟一轮的
	// 打卡归属 worker、每 30 分钟一轮的窗口关闭结算、每小时 :15 / :45 的排班刷新、每天 04:10 的每日对账。
	//
	// jobs_enabled 总开关关闭时一个任务都不声明；总开关打开时再按各任务的 <job>_enabled 开关
	// 单独决定是否声明。开关在本次调用读取一次，改值需重启宿主。
	// registrar 是宿主在任务注册扩展点传入的注册器。任一任务注册失败即返回该错误，由插件注册入口
	// 决定是否中止；本方法不 panic。
	Register(ctx context.Context, registrar pluginhost.JobsRegistrar) error
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// dayTask 编排预建、排班刷新与每日对账；为 nil 表示未装配，不注册这三个任务。
	dayTask daytask.Service
	// attribution 是打卡归属 worker；为 nil 表示未装配，不注册该任务。
	attribution attribution.Service
	// daily 是每日记录服务，提供窗口关闭结算；为 nil 时不注册该任务。
	daily daily.Service
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造定时任务注册组件。
//
// 三个依赖都可以为 nil，表示本次不注册对应任务；它们都是插件注册期构造的共享实例，
// 由调用方逐项传入。
func New(dayTask daytask.Service, attributionSvc attribution.Service, dailySvc daily.Service) Service {
	return &serviceImpl{dayTask: dayTask, attribution: attributionSvc, daily: dailySvc}
}
