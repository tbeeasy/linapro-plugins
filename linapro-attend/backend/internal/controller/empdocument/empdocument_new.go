// 本文件定义员工端「我的单据」控制器结构与构造函数。

package empdocument

import (
	empdocumentapi "lina-plugin-linapro-attend/backend/api/empdocument"

	documentsvc "lina-plugin-linapro-attend/backend/internal/service/document"
)

// ControllerV1 是员工端「我的单据」控制器。
type ControllerV1 struct {
	// docSvc 是单据服务，与管理端控制器共用注册期构造的同一实例。
	docSvc documentsvc.Service
}

// 编译期断言：控制器实现生成的接口契约，接口增删方法时在此处暴露。
var _ empdocumentapi.IEmpdocumentV1 = (*ControllerV1)(nil)

// NewV1 构造员工端「我的单据」控制器；单据服务由插件注册期传入。
func NewV1(docSvc documentsvc.Service) *ControllerV1 {
	return &ControllerV1{docSvc: docSvc}
}
