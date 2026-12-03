// Package flowingest 是飞书事件回调的接入层：验签、解析、按事件类型分发。打卡流水事件幂等落库并投出待归属标记，
// 员工入职事件交给后台的入职处理（service/onboard）。
//
// 处理顺序固定（design D3、D22「入职事件」）：
//  1. 解析请求体：URL 校验请求（type=url_verification）直接返回 challenge，不写任何数据；
//  2. 校验来源（两类事件共用）：header.token 必须等于该应用的 Verification Token，header.app_id 必须已配置；
//  3. 按 header.event_type 分发：attendance.user_flow.created_v1 走下面的打卡流水步骤；
//     contact.user.created_v3 解析 event.object 后交给 OnboardSubmitter 起后台协程、立即返回成功
//     （入职链路自己重试，不靠飞书重推）；其他事件类型记日志、返回成功；
//  4. 解析身份：(app_id, user_id) 经 empcap 解析为 emp_id 与租户；解析不到落 0 并告警，不丢数据；
//  5. 幂等落库：按 record_id 加 ON CONFLICT DO NOTHING，重复推送不产生新行、也不改写流水内容；
//     唯一例外是已有行 emp_id=0 而本次解析到员工时，回填 emp_id / tenant_id；
//  6. 投出待归属标记：Redis 不可用时只记日志，仍返回成功（design D15）；
//  7. 员工目录可用但查不到此人时，流水已落库后仍返回失败，让飞书重推以回填员工（design D3）。
//
// 本服务不做任何飞书接口调用，入职事件的员工同步与预建也不在回调内执行：回调必须快速返回，否则飞书会重推（实测 5 秒即超时重推）。
// 调用链超时由 HTTP 接入层施加（2 秒），超时后不返回成功，交给飞书重推补足。
package flowingest

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/onboard"
	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// 订阅的飞书事件类型。
const (
	// eventTypeFlowCreated 是打卡流水创建事件（design D2）。
	eventTypeFlowCreated = "attendance.user_flow.created_v1"
	// eventTypeUserCreated 是通讯录员工入职事件（design D22「入职事件」，任务 8.4e）。
	eventTypeUserCreated = "contact.user.created_v3"
)

// callbackTimeout 是单次回调的处理时限（design D3）。
//
// 超过该时限返回失败，让飞书按退避策略重推；本次已写入的流水仍保留，重推会被幂等键挡掉。
const callbackTimeout = 2 * time.Second

// Service 处理飞书打卡事件回调。
type Service interface {
	// Handle 解析并处理一次回调请求体，返回本次处理结果。
	//
	// body 是未经解析的原始请求体。返回值：
	//   - URLVerification 为 true 时表示这是飞书控制台的 URL 校验请求，调用方必须原样回写
	//     {"challenge": <Challenge>}，不写任何业务数据；
	//   - Ignored 为 true 时表示事件类型不在订阅范围，已正常忽略，调用方返回成功即可；
	//   - Onboarding 为 true 时表示员工入职事件已交给后台处理，调用方返回成功即可（同步失败由后台重试与告警，
	//     不让飞书重推）；
	//   - 其余情况表示事件已被处理（重复推送时 Duplicated 为 true）。
	//
	// 返回错误时调用方必须返回失败状态码（非 2xx）让飞书重推：请求体非法、来源校验失败、
	// 落库失败、超出 callbackTimeout，或员工目录查不到此人（CodeEmployeeUnresolved，此时流水已落库，
	// 重推用于在员工同步后回填员工）。员工目录不可用与 Redis 入队失败不返回错误——流水已落库，
	// 缺的实时归属由每日对账补算（design D15）。
	Handle(ctx context.Context, body []byte) (*Outcome, error)
}

// Outcome 是一次回调的处理结果。
type Outcome struct {
	// URLVerification 为 true 表示这是 URL 校验请求，调用方必须原样回写 Challenge。
	URLVerification bool
	// Challenge 是 URL 校验要求原样回显的值。
	Challenge string
	// Ignored 为 true 表示事件类型不在订阅范围，本次未落库。
	Ignored bool
	// Onboarding 为 true 表示这是员工入职事件，已交给后台处理（不落流水）。
	Onboarding bool
	// Duplicated 为 true 表示该 record_id 已存在，本次未写入新行。
	Duplicated bool
	// Backfilled 为 true 表示已有行原先 emp_id=0，本次重推补上了员工与租户。
	Backfilled bool
	// RecordID 是本次处理对应的飞书流水 ID，仅用于日志与排障。
	RecordID string
	// EmpID 是解析出的员工 EmpID；为 0 表示身份未解析。
	EmpID int64
}

// PendingQueue 投出待归属标记，由 internal/pendingq 的 Queue 实现。
//
// 接口只依赖本服务实现所需的方法；Redis 未配置时队列自身静默跳过，写入失败时返回错误。
type PendingQueue interface {
	// Enqueue 投递一条待归属标记；失败返回错误，由调用方降级为只落库。
	Enqueue(ctx context.Context, marker pendingq.Marker) error
}

// OnboardSubmitter 受理员工入职事件，由 service/onboard 实现。
//
// Submit 必须立即返回：员工同步要调 employee-core（其内部还会请求 Moka），远超飞书回调时限，
// 由实现方在后台协程中完成同步、重试、告警与预建。
type OnboardSubmitter interface {
	// Submit 受理一次入职事件并立即返回，无返回值（失败由实现方告警）。
	Submit(ctx context.Context, ev onboard.Event)
}

// EmpResolver 按 (飞书应用 app_id, 飞书 user_id) 解析员工身份。
//
// 生产实现由 backend/plugin.go 注入并内部委托 empcap，测试可注入替身。
// 返回的错误包括「身份未注册」（empcap.CodeEmployeeNotFound）与「员工服务未绑定」
// （empcap.CodeServiceUnbound）；都不影响落库。前者让回调返回失败等飞书重推，后者按目录不可用返回成功。
type EmpResolver func(ctx context.Context, larkAppID, larkUserID string) (*empcap.Employee, error)

// serviceImpl 是 Service 的默认实现。所有依赖在构造期由调用方逐项传入。
type serviceImpl struct {
	// apps 以 app_id 为键持有已配置应用，用于校验事件来源与取 Verification Token。
	apps map[string]larkcfg.App
	// queue 投出待归属标记；为 nil 表示不使用队列。
	queue PendingQueue
	// resolveEmp 解析员工身份；为 nil 表示员工目录不可用（降级）。
	resolveEmp EmpResolver
	// store 写入流水表。
	store flowStore
	// onboard 受理员工入职事件；为 nil 时入职事件按未订阅忽略。
	onboard OnboardSubmitter
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造打卡事件接入服务。
//
// apps 是已配置的飞书应用清单（来自 larksvc.Apps()，与同步服务共用同一份配置）；
// queue 与 resolveEmp 可以为 nil，表示对应能力未就绪时的降级行为；onboardSvc 是注册期构造的入职处理实例。
func New(apps []larkcfg.App, queue PendingQueue, resolveEmp EmpResolver, onboardSvc OnboardSubmitter) Service {
	return newService(apps, queue, resolveEmp, flowStoreDAO{}, onboardSvc)
}

// newService 按给定依赖构造服务，供测试注入替身使用。
func newService(
	apps []larkcfg.App, queue PendingQueue, resolveEmp EmpResolver, store flowStore, onboardSvc OnboardSubmitter,
) *serviceImpl {
	indexed := make(map[string]larkcfg.App, len(apps))
	for _, app := range apps {
		indexed[app.AppID] = app
	}
	return &serviceImpl{apps: indexed, queue: queue, resolveEmp: resolveEmp, store: store, onboard: onboardSvc}
}
