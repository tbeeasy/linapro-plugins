// 本文件实现管理端「按日期区间重拉」接口，并提供本控制器共用的日期解析。

package flow

import (
	"context"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/api/flow/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
)

// dateLayout 是请求与响应里 date-only 字段的格式。
const dateLayout = "2006-01-02"

// Repull 对当前租户的需打卡成员按日期区间重拉。
//
// 数据范围先于任何飞书调用校验（design D10）：不是「全部 / 本租户」时直接拒绝；只处理当前租户的员工。
// 区间、工号数、强制刷新是否落在当前考勤周期由 daytask 校验并返回业务错误。
func (c *ControllerV1) Repull(ctx context.Context, req *v1.RepullReq) (*v1.RepullRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	from, to, err := parseDateRange(req.DateFrom, req.DateTo)
	if err != nil {
		return nil, err
	}
	result, err := c.dayTask.Repull(ctx, daytask.RepullInput{
		TenantID:    scope.TenantID(),
		From:        from,
		To:          to,
		EmployeeNos: req.EmployeeNos,
		Force:       req.ForceRefreshSnapshot,
	})
	if err != nil {
		return nil, err
	}
	res := &v1.RepullRes{
		DateFrom:             result.From.Format(dateLayout),
		DateTo:               result.To.Format(dateLayout),
		ForceRefreshSnapshot: req.ForceRefreshSnapshot,
		MirrorFailedApps:     nonNilStrings(result.MirrorFailedApps),
		Members:              result.Members,
		FetchedFlows:         result.FetchedFlows,
		InsertedFlows:        result.InsertedFlows,
		Rewritten:            result.Rewritten,
		Unchanged:            result.Unchanged,
		Skipped:              result.Skipped,
		MissingPast:          result.MissingPast,
		Prebuilt:             result.Prebuilt,
		Attributed:           result.Attributed,
		NotFoundEmployeeNos:  nonNilStrings(result.NotFoundEmployeeNos),
		Failures:             make([]*v1.RepullFailure, 0, len(result.Failures)),
	}
	for _, failure := range result.Failures {
		res.Failures = append(res.Failures, &v1.RepullFailure{AppId: failure.AppID, Reason: failure.Reason})
	}
	return res, nil
}

// parseDateRange 把 date-only 的起止日期解析为本地时区的当天 0 点。
//
// 格式已由 DTO 的 v:"date" 校验，这里仍按 YYYY-MM-DD 严格解析：其他写法（如 20261130）返回参数错误。
func parseDateRange(fromText, toText string) (time.Time, time.Time, error) {
	from, err := time.ParseInLocation(dateLayout, fromText, time.Local)
	if err != nil {
		return time.Time{}, time.Time{}, bizerr.NewCode(CodeDateInvalid, bizerr.P("field", "开始日期"))
	}
	to, err := time.ParseInLocation(dateLayout, toText, time.Local)
	if err != nil {
		return time.Time{}, time.Time{}, bizerr.NewCode(CodeDateInvalid, bizerr.P("field", "结束日期"))
	}
	return from, to, nil
}

// nonNilStrings 把 nil 切片换成空切片，让响应里始终是 JSON 数组。
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
