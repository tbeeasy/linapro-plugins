// 本文件定义管理端节假日日历控制器结构与构造函数。

package holiday

import (
	"lina-core/pkg/plugin/capability/bizctxcap"

	holidayapi "lina-plugin-linapro-attend/backend/api/holiday"

	holidaysvc "lina-plugin-linapro-attend/backend/internal/service/holiday"
)

// ControllerV1 是管理端节假日日历控制器：周期列表、周期编辑页明细、整周期保存与一致性校验。
type ControllerV1 struct {
	// holidays 是节假日日历服务。
	holidays holidaysvc.Service
	// bizCtx 是宿主业务上下文能力，用于读取当前请求的租户与角色数据范围。
	bizCtx bizctxcap.Service
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ holidayapi.IHolidayV1 = (*ControllerV1)(nil)

// NewV1 构造管理端节假日日历控制器；两个依赖都由插件注册期逐项传入。
func NewV1(holidays holidaysvc.Service, bizCtx bizctxcap.Service) *ControllerV1 {
	return &ControllerV1{holidays: holidays, bizCtx: bizCtx}
}
