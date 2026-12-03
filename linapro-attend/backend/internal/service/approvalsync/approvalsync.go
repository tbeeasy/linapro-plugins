// Package approvalsync 把飞书审批实例的状态变化入账到本地单据（任务 6.3，design D18，2026-11-24 决策 5~7、12、17~20、23、30）。
//
// 只走飞书审批事件订阅，不做定时轮询兜底（决策 18）；事件丢失由 HR 人工修正。本组件只接收「已解析的状态变化」
// （StatusChange），事件体的解析与来源校验在回调接入层（依赖 linapro-lark-sdk-approval 的事件解析，见任务 6.3c），
// 因此本组件与飞书 SDK 无关、可以直接测试。
//
// 一次入账的顺序：
//  1. 匹配单据：优先按 event.uuid（创建实例时传入的本地单据号）找，没有 uuid 时按 instance_code 找；
//     都找不到时告警并返回 CodeDocumentUnmatched，让回调返回失败、飞书重推（事件可能早于本地回填 instance_code）；
//  2. 一个事务内：条件更新单据状态（`WHERE id=? AND status=<前置状态>`），更新到 1 行才继续处理额度——
//     重复事件、乱序事件在这一步命中 0 行，什么都不做（决策 19）；
//  3. 额度：请假通过 → 预占改已扣（不足则不扣并告警，决策 23）；拒绝 / 撤回 → 释放预占；撤销 → 退还；
//     加班通过且补偿含调休 → 发放调休额度；加班撤销 → 作废额度（已用则只告警，决策 30）；
//  4. 重叠只告警不拦截（决策 12）：飞书已经通过的单据照飞书结果入账；
//  5. 事务提交后：发告警；请假 / 弹性调休单据重算 [开始日期 − 1, 结束日期] 的每日记录（本机计算，不调飞书）。
//     重算失败只告警、不返回错误——单据状态已提交，让飞书重推也只会命中 0 行，帮不上忙。
//
// 撤回 / 撤销的次数与期限完全由飞书控制，本组件只接收数据，不加任何校验（决策 20）。
package approvalsync

import (
	"context"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
)

// InstanceStatus 是飞书审批实例状态（approval_instance 事件的 event.status 原值）。
type InstanceStatus string

const (
	// StatusPending 进行中：创建实例后推送，本地已是审批中，忽略。
	StatusPending InstanceStatus = "PENDING"
	// StatusApproved 已通过。
	StatusApproved InstanceStatus = "APPROVED"
	// StatusRejected 已拒绝。
	StatusRejected InstanceStatus = "REJECTED"
	// StatusCanceled 已撤回（审批中由发起人撤回）。
	StatusCanceled InstanceStatus = "CANCELED"
	// StatusDeleted 审批定义被管理员删除，忽略。
	StatusDeleted InstanceStatus = "DELETED"
	// StatusReverted 已撤销（已通过后被撤销），需要退还额度。
	StatusReverted InstanceStatus = "REVERTED"
)

// StatusChange 是一次审批实例状态变化（由回调接入层从事件体解析得到）。
type StatusChange struct {
	// AppID 是推送事件的飞书应用；与单据记录的提交应用不一致时拒绝。
	AppID string
	// UUID 是创建实例时传入的自定义唯一 ID（即本地单据号）；事件不带时为空。
	UUID string
	// InstanceCode 是飞书审批实例 code。
	InstanceCode string
	// Status 是实例新状态。
	Status InstanceStatus
}

// Result 是一次入账的结果。
type Result struct {
	// DocNo 是匹配到的单据号；未匹配时为空。
	DocNo string
	// Ignored 为 true 表示该状态不需要处理（PENDING / DELETED / 未知值）。
	Ignored bool
	// Changed 为 true 表示单据状态真的发生了变化（条件更新命中 1 行）；重复事件为 false。
	Changed bool
	// From / To 是本次的状态迁移；Changed 为 false 时只表示期望的迁移。
	From, To docenum.DocStatus
}

// Service 把审批实例的状态变化入账到本地单据。
type Service interface {
	// Apply 处理一次审批实例状态变化。
	//
	// 返回错误的情况：找不到单据（CodeDocumentUnmatched，调用方应返回失败让飞书重推）、事件来源应用与单据
	// 不一致（CodeAppMismatch）、数据库读写失败（事务整体回滚）。重复事件不是错误：Changed=false。
	// 重算失败与各类告警不影响返回值。
	Apply(ctx context.Context, change StatusChange) (*Result, error)
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// ledger 是假期余额台账，在本组件的事务内被调用。
	ledger ledger.Service
	// daily 是每日记录服务，提供审批后的批量重算。
	daily daily.Service
	// alert 是运维告警出口。
	alert opsalert.Service
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造审批结果同步服务；三个依赖都是插件注册期构造的共享实例，由调用方逐项传入。
func New(ledgerSvc ledger.Service, dailySvc daily.Service, alert opsalert.Service) Service {
	return &serviceImpl{ledger: ledgerSvc, daily: dailySvc, alert: alert}
}
