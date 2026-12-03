// 本文件定义考勤组与班次控制器结构与构造函数。
package shiftsync

import (
	shiftsyncapi "lina-plugin-linapro-attend/backend/api/shiftsync"

	shiftsyncsvc "lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// ControllerV1 是考勤组与班次管理控制器（当前只有「手动同步」）。
type ControllerV1 struct {
	// syncSvc 是考勤组与班次同步服务，与定时任务、启用后同步共用同一实例。
	syncSvc shiftsyncsvc.Service
}

// NewV1 构造考勤组与班次控制器。
func NewV1(syncSvc shiftsyncsvc.Service) *ControllerV1 {
	return &ControllerV1{syncSvc: syncSvc}
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ shiftsyncapi.IShiftsyncV1 = (*ControllerV1)(nil)
