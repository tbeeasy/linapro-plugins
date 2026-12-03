// Package opsalert 是 linapro-attend 的运维告警出口（design D17 / D18，2026-11-24 决策 12、13）。
//
// 告警走共享库 linapro-lark-sdk/larkalert，配置键 plugin.linapro-attend.alert（该配置行由用户在宿主
// config.template.yaml 中添加，引用 _anchors.ops_alert）。Env 的写法照 linapro-monitor-apilog/backend/plugin.go
// 的 alertEnv：宿主 HostConfig + Cache + larkim.NewClient，在插件注册期构造一次注入使用方。
//
// 告警不是业务通知：只给运维群报「数据需要人工核对」的情况（审批同步时余额不足、重叠单据、已用调休额度被撤销等）。
// 每条告警同时写一条 WARN 日志，告警通道未配置时库内静默丢弃，日志仍在。
// 发送失败不回传、不影响调用方的业务结果（larkalert 的约定）。
package opsalert

import (
	"context"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkalert"
)

// ConfigKey 是本插件的告警配置键，与其他插件的告警键互不复用。
const ConfigKey = "plugin.linapro-attend.alert"

// Kind 是告警种类，同时作为防抖键与正文「类型」行，取值必须稳定。
type Kind string

const (
	// KindApprovalShortage：审批通过时额度已不足，照飞书结果置为已通过但不扣额度（决策 23）。
	KindApprovalShortage Kind = "attend_approval_shortage"
	// KindApprovalOverlap：审批同步时发现与同员工其他有效单据时间重叠，只告警不拦截（决策 12）。
	KindApprovalOverlap Kind = "attend_approval_overlap"
	// KindCompGrantUsed：已通过的加班单被撤销，但它发放的调休额度已被使用，本地不处理额度（决策 30）。
	KindCompGrantUsed Kind = "attend_comp_grant_used"
	// KindCompGrantBelowMin：加班单通过时本地天数不足 0.5 天，未发放调休额度（决策 26）。
	KindCompGrantBelowMin Kind = "attend_comp_grant_below_min"
	// KindApprovalUnmatched：审批事件按 uuid / instance_code 都找不到本地单据（决策 17）。
	KindApprovalUnmatched Kind = "attend_approval_unmatched"
	// KindRejudgeFailed：审批结果已入账，但随后的每日记录重算失败（等下一次打卡或每日对账补算）。
	KindRejudgeFailed Kind = "attend_rejudge_failed"
	// KindMirrorSyncSkipped：考勤组 / 班次同步时某个飞书接口重试用尽，对应部分被跳过、沿用已有镜像（design D16）。
	KindMirrorSyncSkipped Kind = "attend_mirror_sync_skipped"
	// KindSettleRepullFailed：窗口关闭结算前的重拉失败（飞书报错且不是限流一类），已跳过重拉直接结算，
	// 判错的结果由每日对账纠正（design D22「窗口关闭结算的口径」）。
	KindSettleRepullFailed Kind = "attend_settle_repull_failed"
	// KindPrebuildSkipped：预建前的镜像同步失败（改用现有镜像继续）或某个飞书接口重试用尽、
	// 对应部分被跳过（design D16 / D22，任务 8.4b）。
	KindPrebuildSkipped Kind = "attend_prebuild_skipped"
	// KindReconcileFailed：每日对账有应用没对完（回填、成员枚举、身份解析、排班 / 打卡结果查询或写库失败），
	// 失败的部分等下一次对账或手动重拉；其余应用照常对账（design D22，任务 8.4）。
	KindReconcileFailed Kind = "attend_reconcile_failed"
	// KindOnboardSyncFailed：入职事件请 employee-core 同步该员工失败——不可重试，或 1、5、15 分钟三次重试用尽，
	// 该员工当天的记录没有预建，等每小时全量同步、00:05 预建或打卡回调重推兜底（design D22「入职事件」，任务 8.4e）。
	KindOnboardSyncFailed Kind = "attend_onboard_sync_failed"
)

// Service 发送一条运维告警。
type Service interface {
	// Notify 写一条 WARN 日志，并经 larkalert 向告警群推送一条告警。
	//
	// kind 必须是本包定义的常量；detail 只放可对账的标识（单据号、员工 id、数量），不放请假事由等业务正文。
	// 无返回值：告警通道未配置时静默丢弃，发送失败只记日志，不影响调用方。
	Notify(ctx context.Context, kind Kind, detail string)
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// env 是 larkalert 的运行时依赖，在插件注册期构造。
	env larkalert.Env
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 用插件注册期构造的 larkalert.Env 创建告警出口。Env 字段允许为 nil（库内退化为不发送或不防抖）。
func New(env larkalert.Env) Service {
	return &serviceImpl{env: env}
}

// Notify 写日志并推送告警。
func (s *serviceImpl) Notify(ctx context.Context, kind Kind, detail string) {
	logger.Warningf(ctx, "linapro-attend：运维告警 kind=%s %s", kind, detail)
	larkalert.Notify(ctx, s.env, larkalert.Event{ConfigKey: ConfigKey, Kind: string(kind), Detail: detail})
}
