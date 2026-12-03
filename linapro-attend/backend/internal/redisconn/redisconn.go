// Package redisconn 读取 linapro-attend 的 Redis 连接配置并构造全插件唯一的连接池。
//
// Redis 是本插件的**硬依赖**（design D15，2026-11-24 决策 8）：`plugin.linapro-attend.redis.address`
// 为空时 LoadConfig 返回错误，插件注册随之失败，不再降级为「只落库 + 每日对账」。
//
// 连接池只在插件注册期（backend/plugin.go 的 pluginServices）构造一次，同时注入待归属队列
// （internal/pendingq）与单据员工锁（internal/doclock），两者不各建一个。禁止在请求路径或任务
// 处理函数里调用 New——每次 New 都会新建一个连接池。
//
// 协议固定为 RESP2：gf 的 redis 适配器默认 RESP3，此时 ZRANGEBYSCORE ... WITHSCORES 返回
// [member, score] 对；连到只支持 RESP2 的 Redis 5.0 又会回落成扁平列表。固定 RESP2 后两种服务端版本的
// 回复形态一致（2026-11-20 本地 6.2.0 实测，见 design D3「队列读写与重试口径」）。
package redisconn

import (
	"context"

	// 空白导入在 init 阶段把 go-redis 适配器注册到 gredis；
	// 缺少它时 gredis.New 会返回 "redis adapter is not set"。
	_ "github.com/gogf/gf/contrib/nosql/redis/v2"
	"github.com/gogf/gf/v2/database/gredis"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// 配置键：与 linapro-recruit-pipeline 同构的插件私有静态配置段。
const (
	// KeyAddress 是 Redis 地址配置键，必填。
	KeyAddress = "plugin.linapro-attend.redis.address"
	// keyPass 是 Redis AUTH 密码配置键，可选。
	keyPass = "plugin.linapro-attend.redis.pass"
	// keyDB 是 Redis 逻辑库配置键，可选，默认 0。
	keyDB = "plugin.linapro-attend.redis.db"
)

// respProtocol 固定为 RESP2，原因见包注释。
const respProtocol = 2

// Config 是 Redis 连接参数，属于纯值配置。
type Config struct {
	// Address 是 Redis 地址，例如 127.0.0.1:6379；必填。
	Address string
	// Pass 是 Redis AUTH 密码；无需鉴权时为空串。
	Pass string
	// DB 是 Redis 逻辑数据库索引，用于隔离不同环境。
	DB int
}

// LoadConfig 从宿主静态配置读取 Redis 连接参数。
//
// 地址为空或读取失败时返回错误：Redis 是硬依赖，缺配置属于部署缺陷，必须在注册期暴露，
// 不能等到第一笔单据提交时才发现锁不可用。
func LoadConfig(ctx context.Context, hostConfig hostconfigcap.Service) (Config, error) {
	if hostConfig == nil {
		return Config{}, gerror.New("linapro-attend：宿主配置能力不可用，无法读取 Redis 配置")
	}
	address, err := hostConfig.String(ctx, KeyAddress, "")
	if err != nil {
		return Config{}, gerror.Wrapf(err, "linapro-attend：读取 %s 失败", KeyAddress)
	}
	if address == "" {
		return Config{}, gerror.Newf("linapro-attend：%s 未配置；Redis 是本插件的必需依赖（待归属队列与单据锁）", KeyAddress)
	}
	pass, err := hostConfig.String(ctx, keyPass, "")
	if err != nil {
		return Config{}, gerror.Wrapf(err, "linapro-attend：读取 %s 失败", keyPass)
	}
	db, err := hostConfig.Int(ctx, keyDB, 0)
	if err != nil {
		return Config{}, gerror.Wrapf(err, "linapro-attend：读取 %s 失败", keyDB)
	}
	return Config{Address: address, Pass: pass, DB: db}, nil
}

// New 按配置创建连接池，连接在首次使用时惰性建立。
//
// 地址为空时返回错误（硬依赖）；gredis 客户端构造失败（例如地址格式非法）时返回错误。
func New(cfg Config) (*gredis.Redis, error) {
	if cfg.Address == "" {
		return nil, gerror.New("linapro-attend：Redis 地址为空，无法创建连接池")
	}
	client, err := gredis.New(&gredis.Config{
		Address:  cfg.Address,
		Pass:     cfg.Pass,
		Db:       cfg.DB,
		Protocol: respProtocol,
	})
	if err != nil {
		return nil, gerror.Wrap(err, "linapro-attend：创建 Redis 连接池失败")
	}
	return client, nil
}
