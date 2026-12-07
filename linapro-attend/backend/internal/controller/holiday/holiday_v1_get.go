// 本文件实现「周期编辑页明细」接口。

package holiday

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/holiday/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// Get 返回某个周期的已保存日期与预填的周六日。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) Get(ctx context.Context, req *v1.GetReq) (*v1.GetRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	detail, err := c.holidays.Open(ctx, scope.TenantID(), req.Name)
	if err != nil {
		return nil, err
	}
	res := &v1.GetRes{
		Name:      detail.Period.Name,
		StartDate: period.FormatDate(detail.Period.Start),
		EndDate:   period.FormatDate(detail.Period.End),
		Days:      make([]*v1.DayItem, 0, len(detail.Days)),
	}
	for _, day := range detail.Days {
		res.Days = append(res.Days, &v1.DayItem{
			WorkDate:           period.FormatDate(day.WorkDate),
			IsWork:             day.IsWork,
			IsAttendance:       day.IsAttendance,
			IsStatutoryHoliday: day.IsStatutoryHoliday,
			Remark:             day.Remark,
			Saved:              day.Saved,
		})
	}
	return res, nil
}
