// 本文件实现按租户读取考勤周期起始日。
//
// 读取路径（design D14）：宿主 sys_config 按「租户行优先、缺失回落平台行」返回，
// 因此读取前必须把上下文切到目标租户；键不存在时宿主返回错误而不是 nil，
// 这里按「回落默认值并记告警」处理，不让一条配置缺失中断周期计算。
package period

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/util/gconv"

	"lina-core/pkg/logger"
	"lina-core/pkg/plugin/capability/bizctxcap"
	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// StartDay 返回指定租户的周期起始日，非法或缺失时回落默认值并记告警。
func (s *serviceImpl) StartDay(ctx context.Context, tenantID int) int {
	if s == nil || s.hostConfig == nil || s.hostConfig.SysConfig() == nil {
		logger.Warningf(ctx, "linapro-attend：宿主 sys_config 能力不可用，考勤周期起始日回落默认 %d", DefaultStartDay)
		return DefaultStartDay
	}
	// 切到目标租户上下文：宿主会优先返回租户覆盖行，没有时回落平台默认行。
	tenantCtx := bizctxcap.WithCurrentContext(ctx, bizctxcap.CurrentContext{TenantID: tenantID})
	info, err := s.hostConfig.SysConfig().Get(tenantCtx, hostconfigcap.SysConfigKey(CycleStartDayKey))
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：读取租户 %d 的 %s 失败，回落默认 %d：%v",
			tenantID, CycleStartDayKey, DefaultStartDay, err)
		return DefaultStartDay
	}
	if info == nil || info.Value == "" {
		logger.Warningf(ctx, "linapro-attend：租户 %d 未配置 %s，回落默认 %d",
			tenantID, CycleStartDayKey, DefaultStartDay)
		return DefaultStartDay
	}
	startDay := gconv.Int(info.Value)
	if startDay < minStartDay || startDay > maxStartDay {
		logger.Warningf(ctx, "linapro-attend：租户 %d 的 %s=%q 超出 %d~%d，回落默认 %d",
			tenantID, CycleStartDayKey, info.Value, minStartDay, maxStartDay, DefaultStartDay)
		return DefaultStartDay
	}
	return startDay
}

// PeriodOf 返回 date 所在周期（按租户配置的起始日）。
//
// 起始日已由 StartDay 归一为合法值，纯函数不会返回错误；万一边界仍失败，
// 按默认起始日再算一次，保证调用方总能拿到一个可用周期。
func (s *serviceImpl) PeriodOf(ctx context.Context, tenantID int, date time.Time) Period {
	startDay := s.StartDay(ctx, tenantID)
	result, err := CalcPeriod(date, startDay)
	if err == nil {
		return result
	}
	logger.Errorf(ctx, "linapro-attend：按起始日 %d 计算周期失败，回落默认 %d：%v",
		startDay, DefaultStartDay, err)
	result, fallbackErr := CalcPeriod(date, DefaultStartDay)
	if fallbackErr != nil {
		// 默认值本身合法，理论上不可达；返回零值周期避免 panic，由调用方按空周期处理。
		logger.Errorf(ctx, "linapro-attend：按默认起始日计算周期仍失败：%v", fallbackErr)
		return Period{}
	}
	return result
}
