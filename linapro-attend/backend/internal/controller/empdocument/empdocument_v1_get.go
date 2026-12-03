// 本文件实现员工端「我的单据」详情接口。

package empdocument

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/empdocument/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
)

// Get 按单据号查询员工本人的一张单据；他人的与不存在的单据都返回「单据不存在」。
func (c *ControllerV1) Get(ctx context.Context, req *v1.GetReq) (*v1.GetRes, error) {
	scope, err := empscope.ForEmployee(ctx)
	if err != nil {
		return nil, err
	}
	row, err := c.docSvc.Get(ctx, scope, req.DocNo)
	if err != nil {
		return nil, err
	}
	return &v1.GetRes{DocumentItem: itemOf(row)}, nil
}
