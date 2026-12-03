// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是考勤周期接口的聚合契约。
package period

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/period/v1"
)

type IPeriodV1 interface {
	Current(ctx context.Context, req *v1.CurrentReq) (res *v1.CurrentRes, err error)
}
