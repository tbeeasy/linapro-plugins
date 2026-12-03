// 本文件实现「当前考勤周期」查询接口。

package period

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/api/period/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	periodsvc "lina-plugin-linapro-attend/backend/internal/service/period"
)

// Current 返回当前租户今天所在的考勤周期；数据范围不是「全部 / 本租户」时拒绝。
//
// 与手动重拉的强制刷新校验用同一个周期服务与同一个「今天」口径（服务端本地日期），前端据此置灰的区间
// 与后端拒绝的区间一致。
func (c *ControllerV1) Current(ctx context.Context, _ *v1.CurrentReq) (*v1.CurrentRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	today := time.Now()
	current := c.periods.PeriodOf(ctx, scope.TenantID(), today)
	return &v1.CurrentRes{
		Name:      current.Name,
		StartDate: periodsvc.FormatDate(current.Start),
		EndDate:   periodsvc.FormatDate(current.End),
		Today:     periodsvc.FormatDate(today),
	}, nil
}
