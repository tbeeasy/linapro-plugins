// 本文件实现「整周期覆盖保存」接口。

package holiday

import (
	"context"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/api/holiday/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	holidaysvc "lina-plugin-linapro-attend/backend/internal/service/holiday"
)

// Save 以提交的明细整周期覆盖该周期的日历。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) Save(ctx context.Context, req *v1.SaveReq) (*v1.SaveRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	days := make([]holidaysvc.Day, 0, len(req.Days))
	for _, item := range req.Days {
		if item == nil {
			continue
		}
		workDate, err := time.Parse(time.DateOnly, item.WorkDate)
		if err != nil {
			return nil, bizerr.NewCode(CodeDateInvalid, bizerr.P("value", item.WorkDate))
		}
		days = append(days, holidaysvc.Day{
			WorkDate:           workDate,
			IsWork:             item.IsWork,
			IsAttendance:       item.IsAttendance,
			IsStatutoryHoliday: item.IsStatutoryHoliday,
			Remark:             item.Remark,
		})
	}
	result, err := c.holidays.Save(ctx, scope.TenantID(), req.Name, days)
	if err != nil {
		return nil, err
	}
	return &v1.SaveRes{Inserted: result.Inserted, Updated: result.Updated, Deleted: result.Deleted}, nil
}
