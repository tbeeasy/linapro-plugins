// 本文件实现员工端「我的单据」列表接口。

package empdocument

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/empdocument/v1"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	documentsvc "lina-plugin-linapro-attend/backend/internal/service/document"
)

// List 分页查询员工本人的单据。缺员工身份时返回 empscope.CodeEmployeeContextMissing。
func (c *ControllerV1) List(ctx context.Context, req *v1.ListReq) (*v1.ListRes, error) {
	scope, err := empscope.ForEmployee(ctx)
	if err != nil {
		return nil, err
	}
	result, err := c.docSvc.List(ctx, scope, documentsvc.ListQuery{
		DocType: docenum.DocType(req.DocType),
		Status:  docenum.DocStatus(req.Status),
		Page:    req.PageNum,
		Size:    req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	res := &v1.ListRes{List: make([]*v1.DocumentItem, 0, len(result.Items)), Total: result.Total}
	for _, row := range result.Items {
		res.List = append(res.List, itemOf(row))
	}
	return res, nil
}
