// empcap_sync.go 定义「同步单个员工」的跨插件接缝：拥有方插件在装配期
// 绑定同步实现，消费方（考勤等）在收到飞书通讯录成员入职事件时按 open_id
// 调用它，当场把该员工落库并写身份映射，不必等每小时全量同步。
//
// 该能力要读飞书与 Moka 凭据并调用外部接口，因此它不是 empcap.Service 的方法，
// 而是单独绑定的函数——照 BindTokenSecretProvider 的写法，门面保持
// 「懒解析、插件 init 顺序无关」的语义：消费方在请求/事件回调时经
// SyncEmployeeByLarkOpenID 取绑定，拥有方插件何时绑定都不影响结果。

package empcap

import (
	"context"
	"sync"
)

// SyncedEmployee 是同步单个员工的结果。
type SyncedEmployee struct {
	// Employee 是写入后重新读出的员工行
	// （含 EmpID / TenantID / 工号 / 姓名 / 在职状态 / 任职日期）。
	Employee *Employee
	// LarkUserID 是本次写入该应用 own 身份的 user_id。
	LarkUserID string
}

// SyncEmployeeInput 是一次单员工同步的输入，字段全部来自飞书事件。
type SyncEmployeeInput struct {
	// LarkAppID 是投递事件的身份应用 app_id；不是身份应用时同步按不可重试失败。
	LarkAppID string
	// OpenID 必填：飞书事件携带的 open_id（按投递应用作用域签发）。
	OpenID string
	// UserID 是企业级 user_id。为空按不可重试失败处理：身份映射是考勤按
	// user_id 反查员工的唯一凭据，写空值会把全量同步已写好的映射清掉。
	UserID string
	// EmployeeNo 是 Moka 工号。为空按可重试失败处理：事件缺工号的原因是
	// 应用缺「获取用户雇佣信息」权限，补权限后重投即可。
	EmployeeNo string
}

// EmployeeSyncer 是拥有方插件实现的单员工同步入口。
// 返回错误为 ErrSyncNotReady（可重试）、ErrSyncUnavailable（不可重试）或
// ErrServiceUnbound（拥有方未绑定）。
type EmployeeSyncer func(ctx context.Context, in SyncEmployeeInput) (*SyncedEmployee, error)

var (
	// employeeSyncMu 只保护单员工同步实现的绑定，与 empcap_facade.go 的
	// 服务绑定互不干扰。
	employeeSyncMu      sync.RWMutex
	boundEmployeeSyncer EmployeeSyncer
)

// BindEmployeeSyncer 装配拥有方插件的单员工同步实现。传入 nil 会清空绑定。
func BindEmployeeSyncer(fn EmployeeSyncer) {
	employeeSyncMu.Lock()
	defer employeeSyncMu.Unlock()
	boundEmployeeSyncer = fn
}

// SyncEmployeeByLarkOpenID 同步飞书参考输入 in 描述的那一名员工：
// 按工号从 Moka 取权威档案、映射公司到租户、写入员工行并写该应用 own 身份，
// 最后返回写入后重新读出的员工行与 user_id。
//
// 它只处理这一个人：不做离职对账、不处理关联组织（assoc）身份、不写其他飞书
// 应用的身份——这些仍归每小时全量同步。两步写入分别按 (tenant_id, 工号) 与
// (app_id, open_id) 唯一，与全量同步并发写同一人也安全。
//
// 错误语义：
//   - ErrSyncNotReady：员工在 Moka 侧尚未就绪（查不到、非在职、工号或公司缺失），
//     或外部数据源暂时不可用；调用方应退避后重试，重试会自动补上「待入职」状态。
//   - ErrSyncUnavailable：重试无意义——同步总开关关闭、应用不是身份应用、
//     事件缺 user_id、公司未映射到租户。
//   - ErrServiceUnbound：拥有方插件未绑定（被禁用或未安装）。
func SyncEmployeeByLarkOpenID(ctx context.Context, in SyncEmployeeInput) (*SyncedEmployee, error) {
	employeeSyncMu.RLock()
	fn := boundEmployeeSyncer
	employeeSyncMu.RUnlock()
	if fn == nil {
		return nil, ErrServiceUnbound
	}
	return fn(ctx, in)
}
