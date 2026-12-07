// 本文件实现「节假日日历周期列表」接口。

package holiday

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/holiday/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// List 按年列出当前租户的 12 个考勤周期。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) List(ctx context.Context, req *v1.ListReq) (*v1.ListRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	summaries, err := c.holidays.ListPeriods(ctx, scope.TenantID(), req.Year)
	if err != nil {
		return nil, err
	}
	res := &v1.ListRes{List: make([]*v1.PeriodItem, 0, len(summaries))}
	for _, summary := range summaries {
		res.List = append(res.List, &v1.PeriodItem{
			Name:          summary.Period.Name,
			StartDate:     period.FormatDate(summary.Period.Start),
			EndDate:       period.FormatDate(summary.Period.End),
			Days:          summary.Days,
			RestDays:      summary.RestDays,
			WorkDays:      summary.WorkDays,
			StatutoryDays: summary.StatutoryDays,
		})
	}
	return res, nil
}
