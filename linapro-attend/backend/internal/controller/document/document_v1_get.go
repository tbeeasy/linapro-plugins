// 本文件实现管理端「单据详情」接口。

package document

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/document/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
)

// Get 在当前租户内按单据号查询一张单据；范围外与不存在都返回「单据不存在」。
func (c *ControllerV1) Get(ctx context.Context, req *v1.GetReq) (*v1.GetRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	row, err := c.docSvc.Get(ctx, scope, req.DocNo)
	if err != nil {
		return nil, err
	}
	return &v1.GetRes{DocumentItem: itemOf(row)}, nil
}
