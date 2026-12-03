// 本文件实现锁的抢占与释放：SET NX PX 抢锁、固定间隔短重试、按持有时长决定是否 Del。

package doclock

import (
	"context"
	"strconv"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"
)

// acquire 抢锁：首次失败后按固定间隔再试 retryTimes 次，返回抢到锁的时刻。
func (l *Locker) acquire(ctx context.Context, key string) (time.Time, error) {
	for attempt := 0; ; attempt++ {
		ok, err := l.trySet(ctx, key)
		if err != nil {
			return time.Time{}, bizerr.WrapCode(err, CodeLockUnavailable)
		}
		if ok {
			return l.now(), nil
		}
		if attempt >= retryTimes {
			return time.Time{}, bizerr.NewCode(CodeDocBusy)
		}
		if err = l.sleep(ctx, retryInterval); err != nil {
			return time.Time{}, bizerr.WrapCode(err, CodeDocBusy)
		}
	}
}

// trySet 执行一次 `SET key 1 NX PX 30000`，返回是否抢到。
//
// 用 Do 发原生命令而不是 gredis 的 Set 选项封装：与待归属队列的读法一致，命令形态一目了然。
// 键已存在时 Redis 回复 nil；抢到时回复 OK。
func (l *Locker) trySet(ctx context.Context, key string) (bool, error) {
	reply, err := l.r.Do(ctx, "SET", key, "1", "NX", "PX", lockTTL.Milliseconds())
	if err != nil {
		return false, gerror.Wrapf(err, "抢单据锁失败（%s）", key)
	}
	return reply != nil && !reply.IsNil(), nil
}

// release 释放锁：抢锁起 25 秒内直接 Del；超过则不 Del，等 30 秒过期（决策 9）。
//
// 用脱离业务取消的 ctx 执行：请求被取消时也要尽量把锁放掉。Del 失败只记日志，锁最多 30 秒后自动过期。
func (l *Locker) release(ctx context.Context, key string, acquiredAt time.Time) {
	if held := l.now().Sub(acquiredAt); held > releaseDeadline {
		logger.Warningf(ctx, "linapro-attend：单据锁 %s 持有 %s 超过 %s，不再主动释放，等待自动过期",
			key, held, releaseDeadline)
		return
	}
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if _, err := l.r.Del(releaseCtx, key); err != nil {
		logger.Warningf(ctx, "linapro-attend：释放单据锁 %s 失败，等待自动过期：%v", key, err)
	}
}

// lockKey 返回员工锁键 doc:<tenant_id>:<emp_id>。
func lockKey(tenantID int, empID int64) string {
	return keyPrefix + strconv.Itoa(tenantID) + ":" + strconv.FormatInt(empID, 10)
}

// sleepCtx 等待 d；ctx 先取消时提前返回。
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
