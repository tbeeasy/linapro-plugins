// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是管理端考勤单据接口的聚合契约。
package document

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/document/v1"
)

type IDocumentV1 interface {
	Get(ctx context.Context, req *v1.GetReq) (res *v1.GetRes, err error)
	List(ctx context.Context, req *v1.ListReq) (res *v1.ListRes, err error)
}
