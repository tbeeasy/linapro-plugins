// 本文件实现「手动同步考勤组与班次」接口。
package shiftsync

import (
	"context"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/api/shiftsync/v1"
)

// Sync 立即从飞书拉取全部应用的考勤组与班次并覆盖本地镜像。
//
// 部分应用失败不让整个请求失败：响应里逐应用给出成功条数或失败原因，调用方按需重试。
// 只有「全部应用都失败」或「没有配置任何应用」时返回错误。
func (c *ControllerV1) Sync(ctx context.Context, _ *v1.SyncReq) (*v1.SyncRes, error) {
	result, err := c.syncSvc.Run(ctx)
	if err != nil && (result == nil || !result.Succeeded()) {
		return nil, err
	}
	res := &v1.SyncRes{
		Items:   make([]*v1.SyncAppItem, 0, len(result.Apps)),
		Success: result.Succeeded(),
	}
	for _, app := range result.Apps {
		item := &v1.SyncAppItem{
			AppID:        app.AppID,
			AppName:      app.AppName,
			GroupCount:   app.GroupCount,
			ShiftCount:   app.ShiftCount,
			GroupDeleted: app.GroupDeleted,
			ShiftDeleted: app.ShiftDeleted,
		}
		if app.Err != nil {
			item.Error = app.Err.Error()
		}
		res.Items = append(res.Items, item)
	}
	logger.Infof(ctx, "linapro-attend：手动触发考勤组/班次同步完成，success=%t 应用数=%d",
		res.Success, len(res.Items))
	return res, nil
}
