// 本文件定义考勤周期控制器结构与构造函数。

package period

import (
	"lina-core/pkg/plugin/capability/bizctxcap"

	periodapi "lina-plugin-linapro-attend/backend/api/period"

	periodsvc "lina-plugin-linapro-attend/backend/internal/service/period"
)

// ControllerV1 是考勤周期控制器（当前只有「当前考勤周期」）。
type ControllerV1 struct {
	// periods 是考勤周期计算服务，与手动重拉的强制刷新校验共用注册期构造的同一实例。
	periods periodsvc.Service
	// bizCtx 是宿主业务上下文能力，用于读取当前请求的租户与角色数据范围。
	bizCtx bizctxcap.Service
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ periodapi.IPeriodV1 = (*ControllerV1)(nil)

// NewV1 构造考勤周期控制器；两个依赖都由插件注册期逐项传入。
func NewV1(periods periodsvc.Service, bizCtx bizctxcap.Service) *ControllerV1 {
	return &ControllerV1{periods: periods, bizCtx: bizCtx}
}
