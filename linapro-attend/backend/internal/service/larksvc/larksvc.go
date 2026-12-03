// Package larksvc 是本插件对飞书考勤接口的按应用路由层。
//
// 飞书假勤接口本身的封装（类型化调用、自动翻页、50 人分批、429 与业务码退避、
// 结构化错误）由共享库 linapro-lark-sdk/larkattend 提供；本组件只负责：
//   - 从 plugin.linapro-attend.lark_apps 读取应用凭据；
//   - 在插件注册期为每个应用各建一个 larkattend.Client 并持有，作为共享实例注入上层；
//   - 把「app_id → 客户端」的路由做掉，调用方不必关心凭据与实例。
//
// 客户端是多应用共享实例：构造一次，同步服务、归属 worker、每日对账都复用同一份，
// 禁止在请求路径里重新 New。凭据变更需要重启宿主（design D14）。
package larksvc

import (
	"context"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/plugin/capability/hostconfigcap"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
)

// Service 按应用路由飞书考勤只读接口，供考勤组/班次同步、归属与对账调用。
//
// 每个方法都以 appID 区分飞书企业（应用）：两个应用各自有凭据、各自有考勤组与班次，
// 镜像表按 (app_id, 业务 id) 归属。返回的投影结构体来自 larkattend，只包含考勤场景
// 需要的字段，不含飞书判定结果。
type Service interface {
	// Apps 返回已配置的应用清单（顺序与配置一致）。同步服务据此逐应用拉取。
	Apps() []larkcfg.App
	// ListGroups 返回指定应用下全部考勤组的 id 与名称。
	ListGroups(ctx context.Context, appID string) ([]larkattend.GroupMeta, error)
	// GetGroup 返回指定应用下某个考勤组的完整配置。
	GetGroup(ctx context.Context, appID, groupID string) (*larkattend.GroupDetail, error)
	// ListGroupMembers 返回指定考勤组的成员飞书 user_id 列表（自动翻页）。
	//
	// clockType 筛选打卡类型，预建与排班刷新任务传 larkattend.MemberClockTypeNeedPunch，
	// 只取需要打卡的成员（考勤组详情的 need_punch_members 不代表需打卡名单，已实测）。
	ListGroupMembers(ctx context.Context, appID, groupID string, clockType larkattend.MemberClockType) ([]string, error)
	// ListShifts 返回指定应用下全部班次。
	ListShifts(ctx context.Context, appID string) ([]larkattend.Shift, error)
	// GetShift 按 ID 返回指定应用下的单个班次。
	//
	// 供本地班次镜像缺行时当场补拉（design D22，任务 8.4f），调用方拿到后负责写进镜像。
	GetShift(ctx context.Context, appID, shiftID string) (*larkattend.Shift, error)
	// QueryUserTasks 按人批量查询打卡结果（上下班卡归属），日期为 yyyyMMdd 整数。
	//
	// userIDs 是飞书 user_id。批内个别人员无效或无权限不会让整批失败，这些人列在结果的
	// InvalidUserIDs / UnauthorizedUserIDs；返回错误表示整批调用失败（限流重试用尽、网络、取 token 失败等），
	// 应用未配置时返回 CodeAppNotConfigured。
	QueryUserTasks(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) (*larkattend.UserTaskQueryResult, error)
	// QueryUserDailyShifts 按人批量查询排班，日期为 yyyyMMdd 整数。
	QueryUserDailyShifts(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) ([]larkattend.UserDailyShift, error)
	// QueryUserFlows 按人批量查询打卡流水，区间左闭右开。
	QueryUserFlows(ctx context.Context, appID string, userIDs []string, checkTimeFromUnix, checkTimeToUnix int64) ([]larkattend.UserFlow, error)
}

// serviceImpl 是 Service 的默认实现：持有配置清单与各应用的客户端。
type serviceImpl struct {
	// apps 是配置中的应用清单，顺序即同步顺序。
	apps []larkcfg.App
	// clients 以 app_id 为键持有共享客户端实例。
	clients map[string]*larkattend.Client
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 读取 plugin.linapro-attend.lark_apps，为每个应用各建一个客户端，返回共享实例。
//
// 配置读取失败或凭据缺失时返回错误，由插件注册入口决定是否中止进程。
func New(ctx context.Context, hostConfig hostconfigcap.Service) (Service, error) {
	apps, err := larkcfg.Load(ctx, hostConfig)
	if err != nil {
		return nil, err
	}
	clients := make(map[string]*larkattend.Client, len(apps))
	for _, app := range apps {
		clients[app.AppID] = larkattend.NewClient(app.AppID, app.SecretKey)
	}
	return &serviceImpl{apps: apps, clients: clients}, nil
}

// Apps 返回已配置的应用清单。
func (s *serviceImpl) Apps() []larkcfg.App {
	return append([]larkcfg.App(nil), s.apps...)
}

// ListGroups 返回指定应用下全部考勤组。
func (s *serviceImpl) ListGroups(ctx context.Context, appID string) ([]larkattend.GroupMeta, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.ListGroups(ctx)
}

// GetGroup 返回指定应用下某个考勤组的完整配置。
func (s *serviceImpl) GetGroup(ctx context.Context, appID, groupID string) (*larkattend.GroupDetail, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.GetGroup(ctx, groupID)
}

// ListGroupMembers 返回指定考勤组的成员飞书 user_id 列表。
func (s *serviceImpl) ListGroupMembers(
	ctx context.Context, appID, groupID string, clockType larkattend.MemberClockType,
) ([]string, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.ListGroupMembers(ctx, groupID, clockType)
}

// ListShifts 返回指定应用下全部班次。
func (s *serviceImpl) ListShifts(ctx context.Context, appID string) ([]larkattend.Shift, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.ListShifts(ctx)
}

// GetShift 按 ID 返回指定应用下的单个班次。
func (s *serviceImpl) GetShift(ctx context.Context, appID, shiftID string) (*larkattend.Shift, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.GetShift(ctx, shiftID)
}

// QueryUserTasks 按人批量查询打卡结果。
func (s *serviceImpl) QueryUserTasks(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) (*larkattend.UserTaskQueryResult, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.QueryUserTasks(ctx, userIDs, dateFrom, dateTo)
}

// QueryUserDailyShifts 按人批量查询排班。
func (s *serviceImpl) QueryUserDailyShifts(ctx context.Context, appID string, userIDs []string, dateFrom, dateTo int) ([]larkattend.UserDailyShift, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.QueryUserDailyShifts(ctx, userIDs, dateFrom, dateTo)
}

// QueryUserFlows 按人批量查询打卡流水。
func (s *serviceImpl) QueryUserFlows(ctx context.Context, appID string, userIDs []string, checkTimeFromUnix, checkTimeToUnix int64) ([]larkattend.UserFlow, error) {
	client, err := s.client(appID)
	if err != nil {
		return nil, err
	}
	return client.QueryUserFlows(ctx, userIDs,
		timeFromUnix(checkTimeFromUnix), timeFromUnix(checkTimeToUnix))
}

// client 返回某个应用共享客户端；未配置该应用时返回 CodeAppNotConfigured。
func (s *serviceImpl) client(appID string) (*larkattend.Client, error) {
	client, ok := s.clients[appID]
	if !ok {
		return nil, bizerr.NewCode(CodeAppNotConfigured)
	}
	return client, nil
}
