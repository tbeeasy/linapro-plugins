// 本文件定义管理端考勤单据控制器结构与构造函数。

package document

import (
	"lina-core/pkg/plugin/capability/bizctxcap"

	documentapi "lina-plugin-linapro-attend/backend/api/document"

	documentsvc "lina-plugin-linapro-attend/backend/internal/service/document"
)

// ControllerV1 是管理端考勤单据控制器。
type ControllerV1 struct {
	// docSvc 是单据服务，与插件其他路由共用注册期构造的同一实例。
	docSvc documentsvc.Service
	// bizCtx 是宿主业务上下文能力，用于读取当前请求的租户与角色数据范围。
	bizCtx bizctxcap.Service
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ documentapi.IDocumentV1 = (*ControllerV1)(nil)

// NewV1 构造管理端考勤单据控制器；两个依赖都由插件注册期逐项传入。
func NewV1(docSvc documentsvc.Service, bizCtx bizctxcap.Service) *ControllerV1 {
	return &ControllerV1{docSvc: docSvc, bizCtx: bizCtx}
}
