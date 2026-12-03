// 本文件实现管理端「打卡流水列表」接口。

package flow

import (
	"context"

	"lina-plugin-linapro-attend/backend/api/flow/v1"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/service/flowquery"
)

// List 按当前租户分页查询打卡流水。数据范围不是「全部 / 本租户」时返回 empscope.CodeScopeUnsupported。
func (c *ControllerV1) List(ctx context.Context, req *v1.ListReq) (*v1.ListRes, error) {
	scope, err := empscope.ForAdmin(c.bizCtx.Current(ctx))
	if err != nil {
		return nil, err
	}
	from, to, err := parseDateRange(req.DateFrom, req.DateTo)
	if err != nil {
		return nil, err
	}
	result, err := c.flows.List(ctx, scope, flowquery.ListQuery{
		From:       from,
		To:         to,
		EmployeeNo: req.EmployeeNo,
		Page:       req.PageNum,
		Size:       req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	res := &v1.ListRes{List: make([]*v1.FlowItem, 0, len(result.Items)), Total: result.Total}
	for _, item := range result.Items {
		res.List = append(res.List, flowItemOf(item))
	}
	return res, nil
}

// flowItemOf 把流水与员工信息投影成响应项，时间点统一转成 Unix 毫秒。
func flowItemOf(item *flowquery.Item) *v1.FlowItem {
	flow := item.Flow
	out := &v1.FlowItem{
		Id:           flow.Id,
		RecordId:     flow.RecordId,
		AppId:        flow.AppId,
		EmpId:        flow.EmpId,
		EmployeeNo:   item.Employee.EmployeeNo,
		EmployeeName: item.Employee.Name,
		FlowType:     flow.FlowType,
		IsField:      flow.IsField,
		IsWifi:       flow.IsWifi,
		Ssid:         flow.Ssid,
		LocationName: flow.LocationName,
		Comment:      flow.Comment,
	}
	if flow.CheckTime != nil {
		out.CheckTime = flow.CheckTime.UnixMilli()
	}
	if flow.CreatedAt != nil {
		out.CreatedAt = flow.CreatedAt.UnixMilli()
	}
	return out
}
