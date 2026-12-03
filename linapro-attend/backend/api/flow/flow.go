// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是管理端打卡流水接口（列表与按日期区间重拉）的聚合契约。
package flow

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/flow/v1"
)

type IFlowV1 interface {
	List(ctx context.Context, req *v1.ListReq) (res *v1.ListRes, err error)
	Repull(ctx context.Context, req *v1.RepullReq) (res *v1.RepullRes, err error)
}
