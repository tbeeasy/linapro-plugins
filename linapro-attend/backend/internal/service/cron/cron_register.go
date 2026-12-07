// 本文件实现定时任务的注册：每天 00:05 的考勤日预建、每分钟一轮的打卡归属 worker、
// 每 30 分钟一轮的窗口关闭结算、每小时 :15 与 :45 的排班刷新、每天 04:10 的每日对账。
//
// 处理函数不做主节点判断（插件按单节点部署设计，见 cron.go 组件说明），业务逻辑委托给对应服务。
// 每日考勤组与班次同步不再单独注册：它已由预建任务的第一步承担（design D16，2026-11-26 用户确认）。
package cron

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"
	"lina-core/pkg/plugin/capability/hostconfigcap"
	"lina-core/pkg/plugin/pluginhost"
)

// 考勤日预建任务的注册参数（design D22 时间表，任务 8.4b）。
const (
	// prebuildJobName 是管理端任务面板中展示的规范任务名。
	prebuildJobName = "linapro-attend-prebuild"
	// prebuildJobPattern 是每天 00:05 执行：先同步镜像，再为各考勤组的需打卡成员预建当天记录。
	// 六段 gcron 表达式，秒在首位。
	prebuildJobPattern = "0 5 0 * * *"
)

// 打卡归属 worker 任务的注册参数（design D3「到期延迟与 tick」）。
const (
	// attributionJobName 是管理端任务面板中展示的规范任务名。
	attributionJobName = "linapro-attend-attribution"
	// attributionJobPattern 是每分钟第 0 秒跑一轮。宿主每执行一次托管任务写一行 sys_job_log，
	// 每分钟一轮约每天 1440 行（5 秒一轮约 17280 行）。配合标记的 5 秒到期延迟，归属延迟最好约 5 秒、
	// 最坏约 65 秒（不含处理耗时）；上一分钟内到期的标记在同一轮被取走，按（应用, 考勤日）合成批。
	// 宿主托管任务按单实例并发执行，某一轮超过 1 分钟时下一轮直接跳过，不会重叠。
	attributionJobPattern = "0 * * * * *"
)

// 窗口关闭结算任务的注册参数（任务 5.8）。
const (
	// settleJobName 是管理端任务面板中展示的规范任务名。
	settleJobName = "linapro-attend-settle-window"
	// settleJobPattern 是每小时的 0 分与 30 分各跑一轮：下班窗口关闭后最多 30 分钟出缺卡结果，
	// 对员工查看足够及时；与归属任务（每分钟）错开，避免抢占同一时刻的数据库连接。
	settleJobPattern = "0 0,30 * * * *"
)

// 排班刷新任务的注册参数（design D22 时间表，任务 8.4c）。
const (
	// refreshJobName 是管理端任务面板中展示的规范任务名。
	refreshJobName = "linapro-attend-schedule-refresh"
	// refreshJobPattern 是每小时的 15 分与 45 分各跑一轮：HR 在飞书改完排班后最多 30 分钟落到本地；
	// 与窗口关闭结算（0 / 30 分）错开，减少同一时刻写同一批行的碰撞。
	refreshJobPattern = "0 15,45 * * * *"
)

// 每日对账任务的注册参数（design D22 时间表，任务 8.4）。
const (
	// reconcileJobName 是管理端任务面板中展示的规范任务名。
	reconcileJobName = "linapro-attend-reconcile"
	// reconcileJobPattern 是每天 04:10 执行：必须在 0 点之后，让归属 worker 当天放弃的标记（实时范围只含
	// 考勤日当天）在下一个工作日之前补回（design D3「重试」）；与预建（00:05）、结算（:00 / :30）、
	// 排班刷新（:15 / :45）都错开。
	reconcileJobPattern = "0 10 4 * * *"
)

// Register 注册本插件的全部定时任务。
//
// 先看 jobs_enabled 总开关（缺省 true）：关闭时一个任务都不声明，插件其余能力不受影响。
// 总开关打开时再按各任务的 <job>_enabled 开关逐项决定是否声明，便于只停其中一部分。
func (s *serviceImpl) Register(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if registrar == nil {
		return gerror.New("linapro-attend：注册定时任务需要宿主任务注册器")
	}
	// 配置能力缺失或读取失败时按缺省 true 处理，保证线上漏配开关不会停掉全部任务。
	var hc hostconfigcap.Service
	if services := registrar.Services(); services != nil {
		hc = services.HostConfig()
	}
	if !jobsEnabled(ctx, hc) {
		logger.Infof(ctx, "linapro-attend：%s=false，跳过全部定时任务注册", jobsEnabledKey)
		return nil
	}

	// 注册顺序只决定声明顺序，与各任务的执行时间表无关。
	jobs := []struct {
		job      job
		register func(context.Context, pluginhost.JobsRegistrar) error
	}{
		{jobPrebuild, s.registerPrebuild},
		{jobAttribution, s.registerAttribution},
		{jobSettle, s.registerSettle},
		{jobRefresh, s.registerRefresh},
		{jobReconcile, s.registerReconcile},
	}
	for _, item := range jobs {
		if !jobEnabled(ctx, hc, item.job) {
			logger.Infof(ctx, "linapro-attend：%s%s=false，跳过该定时任务注册", jobEnabledKeyPrefix, item.job)
			continue
		}
		if err := item.register(ctx, registrar); err != nil {
			return err
		}
	}
	return nil
}

// registerReconcile 注册每天 04:10 的每日对账；未装配任务编排服务时不注册。
//
// 处理函数返回错误以便宿主把这一轮记为失败：对账在全部应用对完之后，只要有应用没对完就返回错误
// （已在任务内部告警），其余应用的结果照常写入。
func (s *serviceImpl) registerReconcile(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if s.dayTask == nil {
		logger.Infof(ctx, "linapro-attend：每日记录任务未装配，跳过注册每日对账任务")
		return nil
	}
	return registrar.AddWithMetadata(
		ctx,
		reconcileJobPattern,
		reconcileJobName,
		"每日对账",
		"每天先回填身份未解析的打卡流水，再为各考勤组的需打卡成员重拉最近 7 天与今天的排班和打卡归属，"+
			"班次变了才重写快照，今天缺记录时补建",
		func(jobCtx context.Context) error {
			result, err := s.dayTask.Reconcile(jobCtx)
			if err != nil {
				logger.Errorf(jobCtx, "linapro-attend：每日对账有部分没对完：%v", err)
				return err
			}
			logger.Infof(jobCtx, "linapro-attend：每日对账完成，回填流水=%d 成员=%d 重写快照=%d 补建=%d 刷新归属=%d",
				result.BackfilledFlows, result.Members, result.Rewritten, result.Prebuilt, result.Attributed)
			return nil
		},
	)
}

// registerPrebuild 注册每天 00:05 的考勤日预建；未装配任务编排服务时不注册。
//
// 处理函数返回错误以便宿主把这一轮记为失败：预建只在数据库读写失败时返回错误，
// 飞书接口失败已在任务内部重试、告警并跳过对应部分。
func (s *serviceImpl) registerPrebuild(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if s.dayTask == nil {
		logger.Infof(ctx, "linapro-attend：每日记录任务未装配，跳过注册考勤日预建任务")
		return nil
	}
	return registrar.AddWithMetadata(
		ctx,
		prebuildJobPattern,
		prebuildJobName,
		"考勤日预建",
		"每天先同步考勤组与班次镜像，再为各考勤组的需打卡成员建好当天的每日考勤记录（只补缺行，不覆盖已有记录）",
		func(jobCtx context.Context) error {
			result, err := s.dayTask.Prebuild(jobCtx)
			if err != nil {
				logger.Errorf(jobCtx, "linapro-attend：考勤日预建失败：%v", err)
				return err
			}
			logger.Infof(jobCtx, "linapro-attend：考勤日预建完成，考勤组=%d 成员=%d 新建=%d 已存在=%d 跳过=%d",
				result.Groups, result.Members, result.Created, result.Existing, result.Skipped)
			return nil
		},
	)
}

// registerRefresh 注册每小时 :15 / :45 的排班刷新；未装配任务编排服务时不注册。
//
// 处理函数永远返回 nil：失败在任务内部只记日志，下一轮会重新处理同一批人。
func (s *serviceImpl) registerRefresh(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if s.dayTask == nil {
		logger.Infof(ctx, "linapro-attend：每日记录任务未装配，跳过注册排班刷新任务")
		return nil
	}
	return registrar.AddWithMetadata(
		ctx,
		refreshJobPattern,
		refreshJobName,
		"排班刷新",
		"每 30 分钟为排班制考勤组的需打卡成员刷新今天与昨天的班次快照，班次变了才重写并重算，当天缺记录时补建",
		func(jobCtx context.Context) error {
			if _, err := s.dayTask.RefreshShifts(jobCtx); err != nil {
				logger.Warningf(jobCtx, "linapro-attend：排班刷新本轮失败，等下一轮：%v", err)
			}
			return nil
		},
	)
}

// registerSettle 注册窗口关闭结算；未装配每日记录服务时不注册。
//
// 处理函数返回错误以便宿主把这一轮记为失败并在任务日志里留下原因；查询本身失败属于真故障，
// 下一轮会重新扫描同一批记录，不会丢数据。
func (s *serviceImpl) registerSettle(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if s.daily == nil {
		logger.Infof(ctx, "linapro-attend：每日记录服务未装配，跳过注册窗口关闭结算任务")
		return nil
	}
	return registrar.AddWithMetadata(
		ctx,
		settleJobPattern,
		settleJobName,
		"窗口关闭结算",
		"每 30 分钟挑出下班打卡窗口已关闭、仍待处理的记录，先重拉排班与打卡归属，再给没打卡的一端记缺卡",
		func(jobCtx context.Context) error {
			if _, err := s.daily.SettleUndecided(jobCtx); err != nil {
				return err
			}
			return nil
		},
	)
}

// registerAttribution 注册打卡归属 worker（每分钟一轮）。
//
// 处理函数永远返回 nil：Redis 不可用、飞书失败等都已在 worker 内部降级、推迟或告警，
// 不需要宿主把这一轮记为失败。
func (s *serviceImpl) registerAttribution(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	if s.attribution == nil {
		logger.Infof(ctx, "linapro-attend：归属 worker 未装配，跳过注册打卡归属任务")
		return nil
	}
	return registrar.AddWithMetadata(
		ctx,
		attributionJobPattern,
		attributionJobName,
		"打卡归属",
		"每分钟取一次到期的待归属标记，批量查询飞书 user_tasks 并写入每日考勤记录",
		func(jobCtx context.Context) error {
			s.attribution.Run(jobCtx)
			return nil
		},
	)
}
