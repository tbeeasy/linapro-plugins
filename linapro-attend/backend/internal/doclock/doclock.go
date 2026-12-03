// Package doclock 是单据写入的员工级 Redis 锁（design D17，2026-11-24 决策 9、10）。
//
// 目的：同一员工的两次单据写入（例如双击提交、两个终端同时提交）串行化，让「查重叠 → 写入」在
// 同一时刻只有一个执行者。锁只防并发，最终的一致性仍由事务内的重叠查询保证。
//
// 实现约束（用户确认，不得自行改动）：
//   - 不用宿主 lockcap；gredis v2.10.2 没有锁 API，只有 Set / Del / GetDel；
//   - 抢锁 `SET doc:<tenant_id>:<emp_id> 1 NX PX 30000`；抢不到短重试 3 次、每次间隔 200ms，
//     仍失败返回 CodeDocBusy「单据正在处理，请稍后再试」；
//   - 临界区（开事务 → 校验重叠 → 写入 → 提交）放在 10 秒超时的 ctx 里执行；
//   - 释放直接 Del，**不用 Lua 比对持有者**；从抢锁起算超过 25 秒仍未释放的不再 Del，等 30 秒过期，
//     避免临界区异常拖长后删掉别人新抢到的锁。10 秒超时 + 25 秒阈值保证正常路径一定在过期前释放；
//   - 顺序固定：抢锁 → 开事务 → 提交 → 释放锁。锁必须包住整个事务，提交之后才释放，
//     否则并发的第二次写入可能读不到第一次尚未提交的行。
//
// 连接池由 internal/redisconn 在插件注册期构造一次，与待归属队列共用；本组件不负责关闭。
package doclock

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/database/gredis"
	"github.com/gogf/gf/v2/errors/gerror"
)

// 锁参数（design D17）。
const (
	// keyPrefix 是锁键前缀，完整键为 doc:<tenant_id>:<emp_id>。
	keyPrefix = "doc:"
	// lockTTL 是锁的自动过期时间。
	lockTTL = 30 * time.Second
	// retryTimes 是首次抢不到之后的重试次数。
	retryTimes = 3
	// retryInterval 是两次抢锁之间的等待时长。
	retryInterval = 200 * time.Millisecond
	// criticalTimeout 是临界区的执行时限。
	criticalTimeout = 10 * time.Second
	// releaseDeadline 是从抢到锁起算的释放期限；超过它不再 Del，等锁自然过期。
	releaseDeadline = 25 * time.Second
	// releaseTimeout 是释放锁这一次 Redis 调用的时限，与业务 ctx 是否已取消无关。
	releaseTimeout = 2 * time.Second
)

// Locker 是单据员工锁。
type Locker struct {
	// r 是插件共享的 Redis 连接池。
	r *gredis.Redis
	// now 返回当前时间，测试可替换。
	now func() time.Time
	// sleep 等待一段时间，测试可替换；ctx 取消时提前返回 ctx 的错误。
	sleep func(ctx context.Context, d time.Duration) error
}

// New 用插件共享的 Redis 连接池构造单据锁；client 为 nil 时返回错误（Redis 是硬依赖）。
func New(client *gredis.Redis) (*Locker, error) {
	if client == nil {
		return nil, gerror.New("linapro-attend：单据锁需要 Redis 连接池")
	}
	return &Locker{r: client, now: time.Now, sleep: sleepCtx}, nil
}

// Do 在员工 (tenantID, empID) 的锁内执行 fn。
//
// fn 收到的 ctx 带 10 秒超时，fn 内必须用它开事务；fn 返回后（无论成败）才释放锁。
// 返回值：抢锁 3 次重试后仍失败返回 CodeDocBusy；Redis 不可用返回 CodeLockUnavailable；
// 其余情况原样返回 fn 的错误。
func (l *Locker) Do(ctx context.Context, tenantID int, empID int64, fn func(ctx context.Context) error) error {
	key := lockKey(tenantID, empID)
	acquiredAt, err := l.acquire(ctx, key)
	if err != nil {
		return err
	}
	criticalCtx, cancel := context.WithTimeout(ctx, criticalTimeout)
	defer cancel()
	defer l.release(ctx, key, acquiredAt)
	return fn(criticalCtx)
}
