// 本文件定义管理端打卡流水控制器结构与构造函数。

package flow

import (
	"lina-core/pkg/plugin/capability/bizctxcap"

	flowapi "lina-plugin-linapro-attend/backend/api/flow"

	"lina-plugin-linapro-attend/backend/internal/service/daytask"
	"lina-plugin-linapro-attend/backend/internal/service/flowquery"
)

// ControllerV1 是管理端打卡流水控制器：流水列表与按日期区间重拉。
type ControllerV1 struct {
	// flows 是流水查询服务。
	flows flowquery.Service
	// dayTask 是每日记录任务编排，手动重拉与定时任务共用注册期构造的同一实例。
	dayTask daytask.Service
	// bizCtx 是宿主业务上下文能力，用于读取当前请求的租户与角色数据范围。
	bizCtx bizctxcap.Service
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ flowapi.IFlowV1 = (*ControllerV1)(nil)

// NewV1 构造管理端打卡流水控制器；三个依赖都由插件注册期逐项传入。
func NewV1(flows flowquery.Service, dayTask daytask.Service, bizCtx bizctxcap.Service) *ControllerV1 {
	return &ControllerV1{flows: flows, dayTask: dayTask, bizCtx: bizCtx}
}
