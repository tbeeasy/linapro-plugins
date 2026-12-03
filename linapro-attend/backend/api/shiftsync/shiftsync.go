// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是考勤组与班次接口的聚合契约。
package shiftsync

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/shiftsync/v1"
)

type IShiftsyncV1 interface {
	Sync(ctx context.Context, req *v1.SyncReq) (res *v1.SyncRes, err error)
}
