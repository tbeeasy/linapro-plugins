// Package shiftsync 把飞书考勤组与班次同步到本插件自己的只读镜像表。
//
// 三处触发共用同一个 Run 方法（design D16）：插件启用后一次、预建的第一步、手动重拉的第一步。
// 同步语义是「按应用覆盖 + 软删除」：
//   - 拉取该应用的考勤组列表、各组详情与班次列表，按唯一键 (app_id, group_id / shift_id)
//     批量 upsert，并清空重新出现的行的 deleted_at；
//   - 该应用下本次没有出现的行不硬删，只把 deleted_at 置为当前时间：班次可能仍被历史每日记录
//     引用，强制刷新与排班变更重算还要按 id 读它；
//   - upsert 与标记删除在同一个事务里，避免并发读看到半份镜像；
//   - 某个飞书接口失败只重试该接口（最多 3 次、间隔 30 秒），仍失败则跳过对应部分并告警，
//     被跳过部分的已有镜像保持不动，其余部分照常写入，不因一个接口失败放弃整个应用。
//
// 镜像表不设 tenant_id：考勤组与班次是飞书企业（应用）级配置，起区分作用的是 app_id；
// 租户隔离由每日记录的班次快照承担（design D16、D5）。
//
// 并发：三处触发可能重叠，但写入的是同一份飞书数据，按唯一键 upsert 的结果一致，
// 因此不加分布式锁。插件按单节点部署设计，定时任务不做主节点判断（见 service/cron）。
package shiftsync

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	shiftsvclark "lina-plugin-linapro-attend/backend/internal/service/larksvc"
)

// 飞书接口重试参数（design D16）。
const (
	// retryTimes 是单个飞书接口失败后的最多重试次数（不含首次调用）。
	retryTimes = 3
	// defaultRetryDelay 是两次重试之间的固定间隔。
	defaultRetryDelay = 30 * time.Second
)

// Service 把飞书考勤组与班次同步进镜像表。
type Service interface {
	// Run 同步配置中全部应用的考勤组与班次，返回各应用的同步结果。
	//
	// 单个接口重试用尽时只跳过对应部分（考勤组列表 / 某个考勤组详情 / 班次列表），记入
	// AppResult.Skipped 并发运维告警，该应用其余部分照常写入，Err 保持为 nil；
	// 考勤组列表与班次列表都失败、或写库失败时该应用记为失败（Err 非 nil）。
	// 只有「全部应用都失败」或「没有任何应用被配置」时才返回错误，让调用方据此告警；
	// 调用方可以同时读取返回的结果明细做展示。ctx 取消会让等待中的重试立即结束并按失败处理。
	Run(ctx context.Context) (*RunResult, error)

	// LoadShift 按 id 取班次：先查本地镜像，镜像没有就按 id 调飞书班次详情补进镜像再返回。
	//
	// 供「按人预建」「刷新排班快照」在镜像缺行时补拉（design D22，任务 8.4f）。补不进镜像
	// （飞书接口失败、应用未配置）时返回错误，调用方据此不建、不改这一行并告警。
	LoadShift(ctx context.Context, appID, shiftID string) (*entity.Shift, error)
}

// RunResult 是一次同步的汇总结果。
type RunResult struct {
	// Apps 是各应用的同步结果，顺序与配置中的应用顺序一致。
	Apps []AppResult
}

// AppResult 是单个应用的同步结果。
type AppResult struct {
	// AppID 是飞书应用 app_id。
	AppID string
	// AppName 是配置里的显示名，仅用于日志与页面展示。
	AppName string
	// GroupCount 是本次写入镜像的考勤组数。
	GroupCount int
	// ShiftCount 是本次写入镜像的班次数。
	ShiftCount int
	// GroupDeleted 是本次新标记删除的考勤组数（飞书侧已不存在；此前已标记的不重复计数）。
	GroupDeleted int
	// ShiftDeleted 是本次新标记删除的班次数（飞书侧已不存在；此前已标记的不重复计数）。
	ShiftDeleted int
	// Skipped 是重试用尽后被跳过的部分及原因，每项一句中文说明；为空表示没有跳过。
	Skipped []string
	// Err 是该应用同步失败的原因；为 nil 表示成功（可能带有 Skipped 的部分跳过）。
	Err error
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// lark 提供按应用路由的飞书考勤只读接口（共享客户端实例）。
	lark shiftsvclark.Service
	// alert 是运维告警出口：接口重试用尽、部分被跳过时告警。
	alert opsalert.Service
	// retryDelay 是飞书接口两次重试之间的间隔，生产固定为 defaultRetryDelay。
	retryDelay time.Duration
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造同步服务。lark 与 alert 由插件注册期创建并逐项传入，不在方法内 New。
func New(lark shiftsvclark.Service, alert opsalert.Service) Service {
	return &serviceImpl{lark: lark, alert: alert, retryDelay: defaultRetryDelay}
}

// Succeeded 报告本次同步是否至少有一个应用成功。
func (r *RunResult) Succeeded() bool {
	if r == nil {
		return false
	}
	for _, app := range r.Apps {
		if app.Err == nil {
			return true
		}
	}
	return false
}
