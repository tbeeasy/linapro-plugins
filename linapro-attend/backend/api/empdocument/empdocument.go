// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是员工端「我的单据」接口的聚合契约。
package empdocument

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/empdocument/v1"
)

type IEmpdocumentV1 interface {
	Get(ctx context.Context, req *v1.GetReq) (res *v1.GetRes, err error)
	List(ctx context.Context, req *v1.ListReq) (res *v1.ListRes, err error)
}
