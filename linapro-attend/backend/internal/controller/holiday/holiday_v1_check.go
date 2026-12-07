// 本文件实现「日历与排班一致性校验」接口。

package holiday

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/holiday/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	holidaysvc "lina-plugin-linapro-attend/backend/internal/service/holiday"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// Check 列出该周期里日历与飞书排班不一致的日期。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) Check(ctx context.Context, req *v1.CheckReq) (*v1.CheckRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	result, err := c.holidays.Check(ctx, scope.TenantID(), req.Name)
	if err != nil {
		return nil, err
	}
	return &v1.CheckRes{
		Name:        result.Period.Name,
		StartDate:   period.FormatDate(result.Period.Start),
		EndDate:     period.FormatDate(result.Period.End),
		CheckedDays: result.CheckedDays,
		WorkButRest: mismatchItems(result.WorkButRest),
		RestButWork: mismatchItems(result.RestButWork),
	}, nil
}

// mismatchItems 把不一致日期投影成响应项；始终返回 JSON 数组（不是 null）。
func mismatchItems(mismatches []*holidaysvc.Mismatch) []*v1.MismatchItem {
	items := make([]*v1.MismatchItem, 0, len(mismatches))
	for _, mismatch := range mismatches {
		items = append(items, &v1.MismatchItem{
			WorkDate:     period.FormatDate(mismatch.WorkDate),
			InCalendar:   mismatch.InCalendar,
			Remark:       mismatch.Remark,
			ShiftMembers: mismatch.ShiftMembers,
			RestMembers:  mismatch.RestMembers,
		})
	}
	return items
}
