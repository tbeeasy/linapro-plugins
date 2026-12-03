// Package empscope 是 linapro-attend 的数据范围纯函数（design D10，2026-11-24 决策 3）。
//
// 设计中的 applyEmpScope 就是本包的 ApplyEmpScope：把数据范围翻译成查询条件并下推到 DAO 查询，
// 禁止先查出全量再在 service 里逐条过滤。
//
// 两种主体：
//   - 员工端（挂 empcap.EmpAuth()）：固定为本人，tenant_id = 员工租户 AND emp_id = 员工 EmpID；
//   - 管理端（挂宿主 Auth / Tenancy / Permission）：只支持 data_scope 1（全部）/ 2（本租户），两者都按当前
//     请求的租户过滤。普通员工进不了管理后台，部门 / 本人（3 / 4）的管理端场景不存在，不实现；
//     遇到 3 / 4 或宿主报告不支持的数据范围时按失败关闭处理，返回 CodeScopeUnsupported，绝不放开全量。
//
// 详情与写操作同样先用本范围查目标行，查不到即视为不存在，不区分「不存在」与「无权访问」，避免泄露存在性。
package empscope

import (
	"context"

	"github.com/gogf/gf/v2/database/gdb"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/plugin/capability/bizctxcap"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// 宿主角色数据范围取值（与 sys_role.data_scope 对齐）。本插件管理端只接受前两种。
const (
	// dataScopeAll 是「全部数据」；超级管理员也是这个取值。
	dataScopeAll = 1
	// dataScopeTenant 是「本租户数据」。
	dataScopeTenant = 2
)

// Scope 是一次查询的数据范围。零值不可用，必须经 ForEmployee / ForAdmin 构造。
type Scope struct {
	// tenantID 是必须命中的租户。
	tenantID int
	// empID 大于 0 时只看该员工；为 0 表示租户内全部员工（仅管理端）。
	empID int64
}

// TenantID 返回范围限定的租户，供写入路径确定新行的租户。
func (s Scope) TenantID() int {
	return s.tenantID
}

// EmpID 返回范围限定的员工；为 0 表示不限员工（管理端）。
func (s Scope) EmpID() int64 {
	return s.empID
}

// ForEmployee 从员工 JWT 注入的身份构造「本人」范围。
//
// ctx 必须经过 empcap.EmpAuth() 中间件；缺少员工身份时返回 CodeEmployeeContextMissing（按未认证处理）。
func ForEmployee(ctx context.Context) (Scope, error) {
	emp, ok := empcap.EmpFromContext(ctx)
	if !ok || emp.EmpID <= 0 {
		return Scope{}, bizerr.NewCode(CodeEmployeeContextMissing)
	}
	return Scope{tenantID: emp.TenantID, empID: emp.EmpID}, nil
}

// ForAdmin 从宿主业务上下文构造管理端范围：data_scope 1 / 2 按当前租户过滤，其余一律拒绝。
func ForAdmin(current bizctxcap.CurrentContext) (Scope, error) {
	if current.DataScopeUnsupported {
		return Scope{}, bizerr.NewCode(CodeScopeUnsupported)
	}
	switch current.DataScope {
	case dataScopeAll, dataScopeTenant:
		return Scope{tenantID: current.TenantID}, nil
	default:
		return Scope{}, bizerr.NewCode(CodeScopeUnsupported)
	}
}

// ApplyEmpScope 把数据范围作为查询条件追加到 model 上（即设计中的 applyEmpScope）。
//
// tenantColumn / empColumn 是目标表的租户列与员工列名（由调用方从 dao.Xxx.Columns() 取）。
// 纯函数：不读库、不读上下文，只拼条件；返回追加了条件的 model。
func ApplyEmpScope(model *gdb.Model, tenantColumn, empColumn string, scope Scope) *gdb.Model {
	model = model.Where(tenantColumn, scope.tenantID)
	if scope.empID > 0 {
		model = model.Where(empColumn, scope.empID)
	}
	return model
}
