// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

// 本文件是管理端节假日日历接口（周期列表、周期编辑页明细、整周期保存、一致性校验）的聚合契约。
package holiday

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/holiday/v1"
)

type IHolidayV1 interface {
	Check(ctx context.Context, req *v1.CheckReq) (res *v1.CheckRes, err error)
	Get(ctx context.Context, req *v1.GetReq) (res *v1.GetRes, err error)
	List(ctx context.Context, req *v1.ListReq) (res *v1.ListRes, err error)
	Save(ctx context.Context, req *v1.SaveReq) (res *v1.SaveRes, err error)
}
