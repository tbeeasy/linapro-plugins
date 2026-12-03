// Package onboard 处理飞书员工入职事件（contact.user.created_v3）的后台流程（任务 8.4e，design D3 末、D22「入职事件」）。
//
// 回调只负责验签、解析与调用 Submit；Submit 立即返回，后台协程完成以下步骤，回调因此不会超出飞书时限：
//  1. 调 empcap.SyncEmployeeByLarkOpenID 请 linapro-employee-core 同步这个人（对方拉 Moka、写员工目录与身份映射，
//     本插件不写目录）；
//  2. 失败分类：CodeEmployeeSyncUnavailable / CodeLarkUserNotFound / CodeServiceUnbound 不可重试，直接告警；
//     CodeEmployeeSyncNotReady 与其他错误按 1、5、15 分钟重试，最多 3 次，用尽告警（KindOnboardSyncFailed）；
//  3. 同步成功后调 daytask.PrebuildMember 预建这个人当天的记录（不是需打卡成员不建，已有行不覆盖）。
//
// 重试不持久化：进程重启即丢，由每小时全量同步、00:05 预建与打卡回调重推兜底。每一次同步尝试与预建各自带
// 1 分钟超时，超时按可重试失败处理；重试之间的等待不受超时约束。这条链路自己重试，不依赖飞书重推。
package onboard

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// attemptTimeout 是单次同步尝试与单次预建各自的时限。
const attemptTimeout = time.Minute

// defaultRetryDelays 是可重试失败后的等待节奏：第 1、2、3 次重试分别在前一次失败后 1、5、15 分钟。
var defaultRetryDelays = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

// Service 受理飞书员工入职事件。
type Service interface {
	// Submit 受理一次入职事件并立即返回，同步、重试、告警与预建都在后台协程完成。
	//
	// ctx 只用于传递日志上下文：后台协程以 context.WithoutCancel(ctx) 为基础，回调返回后照常执行，
	// 每次同步尝试与预建各带 1 分钟超时。无返回值：失败只记日志并按文件头的口径告警，不回传调用方
	// （回调已经向飞书返回成功，这条链路自己重试）。
	Submit(ctx context.Context, ev Event)
}

// Event 是一次员工入职事件中本流程用到的字段，全部来自飞书事件。
type Event struct {
	// EventID 是飞书事件 ID，只用于日志排障。
	EventID string
	// AppID 是推送事件的飞书应用（header.app_id），也是写身份映射的身份应用。
	AppID string
	// OpenID 是员工在该应用下的 open_id（event.object.open_id）。
	OpenID string
	// UserID 是企业级 user_id（event.object.user_id），需应用有「获取用户 user ID」权限。
	UserID string
	// EmployeeNo 是工号（event.object.employee_no），需应用有「获取用户雇佣信息」权限。
	EmployeeNo string
	// Name 是员工姓名（event.object.name），只用于日志与告警正文。
	Name string
}

// Prebuilder 是入职预建入口，由 daytask.Service 实现。
type Prebuilder interface {
	// PrebuildMember 为一名员工预建当天记录，语义见 daytask.Service.PrebuildMember。
	PrebuildMember(ctx context.Context, in daytask.MemberInput) (daytask.MemberResult, error)
}

// Syncer 请员工目录同步一名员工，生产实现为 empcap.SyncEmployeeByLarkOpenID。
type Syncer func(ctx context.Context, in empcap.SyncEmployeeInput) (*empcap.SyncedEmployee, error)

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// sync 请 employee-core 同步一名员工。
	sync Syncer
	// prebuild 是入职预建入口（注册期构造的 daytask 共享实例）。
	prebuild Prebuilder
	// alert 是运维告警出口。
	alert opsalert.Service
	// retryDelays 是可重试失败后的等待节奏，生产固定为 1、5、15 分钟。
	retryDelays []time.Duration
	// sleep 等待 delay，测试可替换为不真等的实现。
	sleep func(ctx context.Context, delay time.Duration) error
	// spawn 启动后台协程，测试可替换为同步执行。
	spawn func(fn func())
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造入职事件处理服务。
//
// syncer 是员工同步入口（plugin.go 传 empcap.SyncEmployeeByLarkOpenID），prebuild 与 alert 是插件注册期构造的
// 共享实例，本函数不创建任何实例。
func New(syncer Syncer, prebuild Prebuilder, alert opsalert.Service) Service {
	return newService(syncer, prebuild, alert)
}

// newService 按生产节奏构造实现体，供同包测试替换等待与协程启动方式。
func newService(syncer Syncer, prebuild Prebuilder, alert opsalert.Service) *serviceImpl {
	return &serviceImpl{
		sync:        syncer,
		prebuild:    prebuild,
		alert:       alert,
		retryDelays: defaultRetryDelays,
		sleep:       sleepContext,
		spawn:       func(fn func()) { go fn() },
	}
}
