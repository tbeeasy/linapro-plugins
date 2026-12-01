// Package backend 是 linapro-recruit-pipeline 源插件的入口。
// 它负责注册：
//   - 候选人轮询定时任务（需求1.1~1.4：从 Moka 拉取初筛阶段候选人、简历/附件/归属者写表入队）
//   - 每分钟一次的 AI 判定定时任务（需求1.5：ai_verdict 扫描推进）
//   - 面试状态同步定时任务（需求2）
//   - 人才台账报表回写定时任务（需求3）
//
// 每个任务受 sync_enabled 总开关与各自 <job>_enabled 开关共同控制，具体注册逻辑见 jobs.go。
package backend

import (
	"context"
	"fmt"
	"lina-core/pkg/logger"
	"sync"

	recruitpipeline "lina-plugin-linapro-recruit-pipeline"
	"lina-plugin-linapro-recruit-pipeline/backend/config"
	"lina-plugin-linapro-recruit-pipeline/backend/state"

	mokabackend "linapro-moka-recruit/moka"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/pluginhost"
)

const pluginID = "linapro-recruit-pipeline"

var (
	mokaClientMu sync.Mutex
	sharedMoka   *mokabackend.Client

	redisStoreMu sync.Mutex
	sharedRedis  *state.Store
)

func init() {
	plugin := pluginhost.NewDeclarations(pluginID)
	plugin.Assets().UseEmbeddedFiles(recruitpipeline.EmbeddedFiles)

	// 四个定时任务全部注册。
	if err := plugin.Jobs().RegisterJobs(
		pluginhost.ExtensionPointJobsRegister,
		pluginhost.CallbackExecutionModeBlocking,
		registerJobs,
	); err != nil {
		panic(err)
	}

	if err := pluginhost.RegisterSourcePlugin(plugin); err != nil {
		panic(err)
	}
}

// registerJobs 按开关注册四个流水线定时任务。
// sync_enabled=false 时一个任务都不声明（插件本身仍正常加载）；总开关打开时，
// 再按各任务的 <job>_enabled 单独决定是否声明，便于部分任务开启、部分关闭。
// 注意 AI 判定消费候选人轮询写入的 Redis 队列：只关候选人轮询时 AI 判定仍会把存量队列处理完。
func registerJobs(ctx context.Context, registrar pluginhost.JobsRegistrar) error {
	services := registrar.Services()
	if !config.SyncEnabled(ctx, services) {
		logger.Infof(ctx, "recruit-pipeline: sync_enabled=false，跳过全部定时任务注册")
		return nil
	}

	jobs := []struct {
		job      config.Job
		register jobRegisterFunc
	}{
		{config.JobCandidatePoll, registerCandidatePoll},
		{config.JobAIVerdict, registerAIVerdict},
		{config.JobInterviewSync, registerInterviewSync},
		{config.JobReportSync, registerReportSync},
	}
	for _, item := range jobs {
		if !config.JobEnabled(ctx, services, item.job) {
			logger.Infof(ctx, "recruit-pipeline: %s_enabled=false，跳过该定时任务注册", item.job)
			continue
		}
		if err := item.register(ctx, registrar, services); err != nil {
			return err
		}
	}
	return nil
}

// runWithConfig 在每次任务执行时重新加载配置并调用 fn。
// 配置错误会被记录日志并视为非致命错误，避免单个坏周期阻止调度器重试。
func runWithConfig(ctx context.Context, services capability.Services, fn func(*config.Config) error) error {
	cfg, err := config.Load(ctx, services)
	if err != nil {
		logger.Warningf(ctx, "recruit-pipeline: 配置不可用, 本轮任务跳过: %v", err)
		return nil
	}
	return fn(cfg)
}

// mokaClient 返回给定配置下的共享 Moka BasicAuth 客户端。
// 凭证变化时客户端会被重建。
func mokaClient(cfg *config.Config) *mokabackend.Client {
	mokaClientMu.Lock()
	defer mokaClientMu.Unlock()
	if sharedMoka == nil {
		auth := mokabackend.NewBasicAuth(mokabackend.BasicCredential{
			APIKey: cfg.MokaAPIKey,
		})
		sharedMoka = mokabackend.NewClient(cfg.MokaBaseURL, auth)
	}
	return sharedMoka
}

// getRedisStore 返回共享的 Redis 状态存储，首次调用时初始化。
// 当 Redis 未配置或不可用时返回 nil + error；调用方应优雅降级而非硬失败。
func getRedisStore(ctx context.Context, services capability.Services) (*state.Store, error) {
	redisStoreMu.Lock()
	defer redisStoreMu.Unlock()
	if sharedRedis != nil {
		return sharedRedis, nil
	}
	if services == nil || services.HostConfig() == nil {
		return nil, fmt.Errorf("recruit-pipeline: 宿主服务不可用")
	}
	redisCfg := state.LoadRedisConfig(ctx, services.HostConfig())
	s, err := state.New(redisCfg)
	if err != nil {
		return nil, err
	}
	sharedRedis = s
	return s, nil
}
