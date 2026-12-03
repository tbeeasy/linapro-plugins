// 本文件定义飞书事件回调（打卡流水与员工入职）控制器结构与构造函数。
//
// 该控制器挂在插件的对外路由组 /open/v1 上（不挂宿主 Auth / Tenancy / Permission），
// 来源校验在接入服务内完成（design D2）。响应体必须由本控制器自己写：飞书要求 URL 校验
// 原样返回 {"challenge": "..."}，不能套宿主的统一响应结构。
package flowingest

import (
	"time"

	flowingestsvc "lina-plugin-linapro-attend/backend/internal/service/flowingest"
)

// callbackTimeout 是回调处理的整体时限（design D3：2 秒内返回，超时返回失败让飞书重推）。
const callbackTimeout = 2 * time.Second

// Controller 处理飞书事件回调（打卡流水与员工入职）。
type Controller struct {
	// ingest 是飞书事件接入服务，与路由注册共用注册期构造的同一实例。
	ingest flowingestsvc.Service
}

// New 构造飞书事件回调控制器。
func New(ingest flowingestsvc.Service) *Controller {
	return &Controller{ingest: ingest}
}
