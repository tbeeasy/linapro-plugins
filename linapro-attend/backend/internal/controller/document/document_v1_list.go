// 本文件实现管理端「单据列表」接口。

package document

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/api/document/v1"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	documentsvc "lina-plugin-linapro-attend/backend/internal/service/document"
)

// List 按当前租户分页查询单据。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) List(ctx context.Context, req *v1.ListReq) (*v1.ListRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	query := documentsvc.ListQuery{
		EmpID:   req.EmpId,
		DocType: docenum.DocType(req.DocType),
		Status:  docenum.DocStatus(req.Status),
		Page:    req.PageNum,
		Size:    req.PageSize,
	}
	if req.From > 0 {
		query.From = time.UnixMilli(req.From)
	}
	if req.To > 0 {
		query.To = time.UnixMilli(req.To)
	}
	result, err := c.docSvc.List(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	res := &v1.ListRes{List: make([]*v1.DocumentItem, 0, len(result.Items)), Total: result.Total}
	for _, row := range result.Items {
		res.List = append(res.List, itemOf(row))
	}
	return res, nil
}
