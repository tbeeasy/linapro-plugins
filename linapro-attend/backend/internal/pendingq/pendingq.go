// Package pendingq 是打卡流水的「待归属」Redis 队列。
//
// 回调只落库、不查飞书接口（design D3）：落库成功后往这里投一个标记，归属 worker 每分钟
// 取「最早可处理时间已到」的标记批量查询 user_tasks。用 Redis 而非进程内队列，是因为宿主可能多实例
// 部署，事件到达的实例与处理实例不一定是同一个（design D3）。
//
// 结构：`ZSET`，键为 plugin_linapro_attend.pending（按 Redis db 隔离环境），
// score = 最早可处理时间（毫秒），member = `<app_id>:<emp_id>:<lark_user_id>:<work_date>`。
// 用 ZSET 而非 LIST 是为了：天然去重（同一人同一天重复入队只有一个 member）、按 score 取到期标记、
// 失败时改 score 推迟重试。入队时 score = 入队时间 + ReadyDelay，等飞书先更新 user_tasks。
// member 带上 lark_user_id，worker 拿到标记即可直接调 user_tasks，无需再反查身份。
//
// 读写原语（design D3「队列读写与重试口径」）：
//   - 入队 Enqueue：ZADD 刷新分数，见 pendingq_enqueue.go；
//   - 取到期 FetchDue：用 Do 发原生 ZRANGEBYSCORE ... WITHSCORES LIMIT（gredis v2.10.2 的 ZRange 带 Limit
//     会拼错命令，且上下限是 int64 写不了 -inf）；
//   - 条件删除 RemoveUnchanged / 条件推迟 PostponeUnchanged：Lua 脚本，分数仍等于读到的值才动，
//     处理期间因新打卡刷新过分数的标记保持原样；
//   - 解析 ParseMarker：把 member 反解为 Marker。
//
// 本组件只提供 Redis 原语，取多少、何时删、何时推迟由归属 worker（service/attribution）决定。
//
// Redis 是硬依赖（design D15，2026-11-24 决策 8）：连接池由 internal/redisconn 在插件注册期构造一次，
// 本组件与单据员工锁（internal/doclock）共用同一个池，New 收到 nil 客户端时返回错误。运行中写入失败
// 只返回错误，由调用方决定处理方式（回调路径记日志后仍返回成功，流水已落库，缺的实时归属由每日对账补算）。
//
// 实例生命周期：队列只在插件注册期构造一次并注入（见 backend/plugin.go），
// 禁止在请求路径里 New。连接池归 plugin.go 所有，本组件不负责关闭。
package pendingq

import (
	"context"
	"strconv"
	"time"

	"github.com/gogf/gf/v2/database/gredis"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"
	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// queueKey 是待归属标记的 ZSET 键（design D3）；键布局只在本包维护。
const queueKey = "plugin_linapro_attend.pending"

// 队列配置键与默认值。连接参数（地址、密码、库）由 internal/redisconn 读取，这里只读队列自己的两项。
const (
	keyPendingTTL     = "plugin.linapro-attend.redis.pending_ttl"
	keyRetryDelay     = "plugin.linapro-attend.redis.retry_delay"
	defaultPendingTTL = 72 * time.Hour
)

// DefaultRetryDelay 是归属失败后的默认固定推迟时长（design D3），配置项 redis.retry_delay 缺省时使用。
//
// 取 30 秒：飞书客户端在一次调用内已按 2/4/8 秒退避重试过 3 次，走到推迟说明是持续性故障；
// worker 每分钟一轮，推迟 30 秒的标记在下一轮即到期，所以故障期间每个（应用, 考勤日）分组每分钟最多再调
// 1 次 user_tasks；恢复后最多再等一轮（约 1 分钟）即可归属。
const DefaultRetryDelay = 30 * time.Second

// WorkDateLayout 是标记中考勤日的格式（yyyy-MM-dd）。
const WorkDateLayout = "2006-01-02"

// ReadyDelay 是标记入队后到可被 worker 处理的等待时长（design D3）。
//
// 飞书在打卡后约 5 秒才更新 user_tasks 的归属，过早查询拿到的是旧归属。
const ReadyDelay = 5 * time.Second

// Config 是队列参数，属于纯值配置，不混入接口型运行期依赖。连接参数见 internal/redisconn。
//
// 回复解析依赖连接池固定为 RESP2（redisconn 负责），见 FetchDue。
type Config struct {
	// TTL 是队列键的安全网过期时间，防止长期无人消费时键无限增长。
	TTL time.Duration
	// RetryDelay 是归属失败后标记的固定推迟时长，供归属 worker 使用；配置在 Redis 段是因为它描述的是
	// 队列分数怎么推（design D3）。
	RetryDelay time.Duration
}

// Marker 是一条待归属标记：哪个飞书应用下的哪名员工、哪个考勤日需要重新归属。
type Marker struct {
	// AppID 是推送该流水的飞书应用 app_id。
	AppID string
	// TenantID 是落库时流水行上的租户，写每日记录时直接用；未解析的流水不入队，因此正常为正数。
	TenantID int
	// EmpID 是员工内部 EmpID，写每日记录时定员工；为 0 表示身份未解析，调用方不应入队。
	EmpID int64
	// LarkUserID 是该员工在 AppID 所属企业的飞书 user_id，worker 用它调 user_tasks。
	LarkUserID string
	// WorkDate 是考勤日，格式 yyyy-MM-dd，按打卡时间推算。
	WorkDate string
}

// String 返回 ZSET member：<app_id>:<tenant_id>:<emp_id>:<lark_user_id>:<work_date>。
//
// 带上 tenant_id 是因为每日记录按 (tenant_id, emp_id, work_date) 唯一，worker 写记录时
// 不必再反查身份映射；带上 lark_user_id 是为了让 worker 直接调 user_tasks。
// 同一应用下一名员工只有一个 user_id，所以这两项都不改变「同一人同一天只留一个 member」的去重效果。
func (m Marker) String() string {
	return m.AppID + ":" + strconv.Itoa(m.TenantID) + ":" + strconv.FormatInt(m.EmpID, 10) + ":" +
		m.LarkUserID + ":" + m.WorkDate
}

// Entry 是从队列读出的一条到期标记的原样形态。
type Entry struct {
	// Member 是 ZSET member 原文，用 ParseMarker 反解为 Marker。
	Member string
	// Score 是读取时的分数（毫秒）。条件删除与条件推迟用它判断标记在处理期间是否被新打卡刷新过。
	Score float64
}

// Queue 是 Redis ZSET 实现的待归属队列。
type Queue struct {
	// r 是插件共享的 Redis 连接池（与单据锁共用），由 New 校验非空。
	r *gredis.Redis
	// key 是队列 ZSET 键，生产固定为 queueKey；同包测试可替换为带随机后缀的键以隔离数据。
	key string
	// ttl 是队列键的安全网过期时间。
	ttl time.Duration
}

// LoadConfig 从宿主静态配置读取队列参数（安全网 TTL 与失败推迟时长）。
//
// 两项都有安全默认值；单项缺省、非法或读取失败时回落默认值并记告警，不阻断插件注册。
// Redis 连接参数是硬依赖，由 internal/redisconn.LoadConfig 读取并在缺失时报错。
func LoadConfig(ctx context.Context, hostConfig hostconfigcap.Service) Config {
	cfg := Config{TTL: defaultPendingTTL, RetryDelay: DefaultRetryDelay}
	if hostConfig == nil {
		logger.Warningf(ctx, "linapro-attend：宿主配置能力不可用，待归属队列参数使用默认值")
		return cfg
	}
	cfg.TTL = durationOrDefault(ctx, hostConfig, keyPendingTTL, defaultPendingTTL)
	cfg.RetryDelay = durationOrDefault(ctx, hostConfig, keyRetryDelay, DefaultRetryDelay)
	return cfg
}

// durationOrDefault 读取一项带单位的时长配置（如 30s、72h）；缺省、非法或非正数时按默认值处理，
// 非法值记告警。
func durationOrDefault(ctx context.Context, hostConfig hostconfigcap.Service, key string, fallback time.Duration) time.Duration {
	raw := stringOrEmpty(ctx, hostConfig, key)
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		logger.Warningf(ctx, "linapro-attend：%s 的值 %q 不是合法时长，按默认 %s 处理", key, raw, fallback)
		return fallback
	}
	return value
}

// stringOrEmpty 读取一项字符串配置；读取失败按空值处理并记告警。
func stringOrEmpty(ctx context.Context, hostConfig hostconfigcap.Service, key string) string {
	value, err := hostConfig.String(ctx, key, "")
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：读取配置 %s 失败，按未配置处理：%v", key, err)
		return ""
	}
	return value
}

// New 用插件共享的 Redis 连接池创建队列。
//
// client 为 nil 时返回错误：Redis 是硬依赖（design D15），不存在「未配置时降级」的队列。
// 连接池归调用方（backend/plugin.go）所有，队列不负责关闭。
func New(client *gredis.Redis, cfg Config) (*Queue, error) {
	if client == nil {
		return nil, gerror.New("linapro-attend：待归属队列需要 Redis 连接池")
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = defaultPendingTTL
	}
	return &Queue{r: client, key: queueKey, ttl: ttl}, nil
}
