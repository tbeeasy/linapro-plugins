// jobs.go 声明本插件四个定时任务各自的注册函数（cron 表达式、名称与执行回调）。
// 是否注册由 plugin.go 的 registerJobs 按 sync_enabled 总开关与 <job>_enabled 单任务开关决定，
// 本文件只负责「怎么注册」；轮询间隔与超时在注册时读取一次，改值需重启。

package backend

import (
	"context"
	"fmt"
	"lina-core/pkg/logger"
	"time"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	"lina-plugin-linapro-recruit-pipeline/backend/job"
	lark "linapro-lark-sdk/larkbitable"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/pluginhost"
)

// jobRegisterFunc 向宿主声明单个定时任务。
type jobRegisterFunc func(ctx context.Context, registrar pluginhost.JobsRegistrar, services capability.Services) error

// registerCandidatePoll 注册需求1.1 候选人轮询 —— 拉取初筛阶段候选人。
func registerCandidatePoll(ctx context.Context, registrar pluginhost.JobsRegistrar, services capability.Services) error {
	var (
		interval = config.CandidatePollIntervalMinutes(ctx, services)
		timeout  = time.Duration(config.CandidatePollTimeoutMinutes(ctx, services)) * time.Minute
	)
	return registrar.AddWithMetadata(ctx,
		fmt.Sprintf("0 */%d * * * *", interval),
		"linapro-recruit-pipeline-candidate-poll",
		"候选人轮询",
		"定时从 Moka 拉取初筛阶段候选人，写入 Bitable 并入 Redis 待 AI 判定队列",
		func(jobCtx context.Context) error {
			// 候选人轮询需串行下载简历、上传飞书附件、写 Bitable，积压时远超宿主 5 分钟默认 deadline。
			// 用 WithoutCancel 解绑宿主 deadline（保留日志/追踪 value），再套插件自控的更长超时。
			runCtx, cancel := context.WithTimeout(context.WithoutCancel(jobCtx), timeout)
			defer cancel()
			return runWithConfig(runCtx, services, func(cfg *config.Config) error {
				rs, rsErr := getRedisStore(runCtx, services)
				if rsErr != nil {
					logger.Warningf(runCtx, "recruit-pipeline: candidate-poll: Redis 不可用, 禁用 AI 待判定队列: %v", rsErr)
					// Redis 不可用时仍尝试写 Bitable，仅跳过入队
				}
				if err := job.RunCandidatePoll(runCtx, cfg, mokaClient(cfg), rs); err != nil {
					logger.Errorf(runCtx, "RunCandidatePoll 执行失败: %v", err)
					return err
				}

				logger.Info(runCtx, "RunCandidatePoll 执行完成")

				return nil
			})
		},
	)
}

// registerAIVerdict 注册需求1.5 AI 判定扫描 —— 每分钟一次。
func registerAIVerdict(ctx context.Context, registrar pluginhost.JobsRegistrar, services capability.Services) error {
	return registrar.AddWithMetadata(ctx,
		"0 * * * * *",
		"linapro-recruit-pipeline-ai-verdict",
		"招聘 AI 判定",
		"扫描 Redis pending 队列，读取 ai_verdict 并推进面试阶段",
		func(jobCtx context.Context) error {
			return runWithConfig(jobCtx, services, func(cfg *config.Config) error {
				rs, rsErr := getRedisStore(jobCtx, services)
				if rsErr != nil {
					logger.Warningf(jobCtx, "recruit-pipeline: ai-verdict: Redis 不可用, 本轮跳过: %v", rsErr)
					return nil
				}
				lc := lark.NewClient(cfg.LarkAppID, cfg.LarkAppSecret)
				if err := job.RunAIVerdict(jobCtx, cfg, mokaClient(cfg), rs, lc); err != nil {
					logger.Errorf(jobCtx, "RunAIVerdict 执行失败: %v", err)
					return err
				}

				logger.Info(jobCtx, "RunAIVerdict 执行完成")

				return nil
			})
		},
	)
}

// registerInterviewSync 注册需求2 面试状态同步。
func registerInterviewSync(ctx context.Context, registrar pluginhost.JobsRegistrar, services capability.Services) error {
	return registrar.AddWithMetadata(ctx,
		fmt.Sprintf("0 */%d * * * *", config.InterviewSyncIntervalMinutes(ctx, services)),
		"linapro-recruit-pipeline-interview-sync",
		"面试状态同步",
		"定时拉取面试阶段候选人面试信息，回写应约状态/到场状态到 Bitable",
		func(jobCtx context.Context) error {
			return runWithConfig(jobCtx, services, func(cfg *config.Config) error {
				if err := job.RunInterviewSync(jobCtx, cfg, mokaClient(cfg)); err != nil {
					logger.Errorf(jobCtx, "RunInterviewSync 执行失败: %v", err)
					return err
				}

				logger.Info(jobCtx, "RunInterviewSync 执行完成")

				return nil
			})
		},
	)
}

// registerReportSync 注册需求3 人才台账报表回写。
func registerReportSync(ctx context.Context, registrar pluginhost.JobsRegistrar, services capability.Services) error {
	return registrar.AddWithMetadata(ctx,
		fmt.Sprintf("0 */%d * * * *", config.ReportSyncIntervalMinutes(ctx, services)),
		"linapro-recruit-pipeline-report-sync",
		"人才台账报表回写",
		"定时从 Moka 拉取面试阶段申请（未归档与已归档），合并报表评分后回写人才台账报表",
		func(jobCtx context.Context) error {
			return runWithConfig(jobCtx, services, func(cfg *config.Config) error {
				if err := job.RunReportSync(jobCtx, cfg, mokaClient(cfg)); err != nil {
					logger.Errorf(jobCtx, "RunReportSync 执行失败: %v", err)
					return err
				}

				logger.Info(jobCtx, "RunReportSync 执行完成")

				return nil
			})
		},
	)
}
