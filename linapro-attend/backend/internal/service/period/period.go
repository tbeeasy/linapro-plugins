// Package period 负责考勤周期（上月起始日 至 本月起始日的前一天）的计算与租户配置读取。
//
// 周期口径（design D6）：起始日默认 26 日，周期名取**结束月份**——2026-11-27 落在
// 2026-11-26 至 2026-12-25 这段区间里，因此属于 2026-12 周期。飞书没有周期概念，
// 周期归属完全由本地计算。
//
// 本组件分两层：
//   - CalcPeriod 是纯函数：只接收日期与起始日，不读库、不读配置，节假日日历、每日记录、
//     月度汇总三处共用，保证口径唯一；
//   - Service.PeriodOf 先按租户从 sys_config 读出起始日，再调纯函数。配置缺失、类型不对
//     或超出 1~28 时回落默认 26 并记告警，不中断调用方。
package period

import (
	"context"
	"time"

	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// 周期配置的缺省与合法范围（design D6 / D14）。
const (
	// DefaultStartDay 是周期起始日的默认值。
	DefaultStartDay = 26
	// minStartDay / maxStartDay 是起始日的合法范围。取 1 时退化为自然月；
	// 大于 28 会让 2 月没有对应日期，按非法值处理并回落默认值。
	minStartDay = 1
	maxStartDay = 28
	// CycleStartDayKey 是周期起始日在 sys_config 中的键名（design D14）。
	CycleStartDayKey = "plugin.linapro-attend.cycle_start_day"
)

// Period 是一个考勤周期，起止日期均为当天零点（只表示日历日期）。
type Period struct {
	// Name 是周期名，格式 yyyy-MM，取周期结束月份。
	Name string
	// Start 是周期起始日（含）。
	Start time.Time
	// End 是周期结束日（含），即下一个起始日的前一天。
	End time.Time
}

// Service 提供按租户解析的考勤周期计算。
type Service interface {
	// StartDay 返回指定租户的周期起始日。配置缺失、非整数或超出 1~28 时回落默认值 26
	// 并记告警，不返回错误——周期计算不应因为一条配置没配好而中断。
	StartDay(ctx context.Context, tenantID int) int
	// PeriodOf 返回 date 所在周期（按租户配置的起始日）。
	PeriodOf(ctx context.Context, tenantID int, date time.Time) Period
}

// serviceImpl 是 Service 的默认实现，持有宿主配置能力。
type serviceImpl struct {
	// hostConfig 是宿主配置能力，用于读取租户级 sys_config。
	hostConfig hostconfigcap.Service
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造周期服务。hostConfig 由插件注册期传入，不在方法内 New。
func New(hostConfig hostconfigcap.Service) Service {
	return &serviceImpl{hostConfig: hostConfig}
}
