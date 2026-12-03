// 本文件实现飞书接口的固定间隔重试，口径与 shiftsync 的镜像同步完全一致（design D16）：
// 只重试失败的这一个接口，最多重试 retryTimes 次、每次间隔 retryDelay，ctx 取消时立即结束。
package daytask

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"
)

// withRetry 调用一次飞书接口，失败后按固定间隔最多重试 retryTimes 次，返回最后一次的结果。
//
// label 与 appID 只用于日志；等待期间 ctx 取消时立即返回最后一次的错误。
func withRetry[T any](
	ctx context.Context, delay time.Duration, label, appID string, call func(context.Context) (T, error),
) (T, error) {
	value, err := call(ctx)
	for attempt := 1; err != nil && attempt <= retryTimes; attempt++ {
		logger.Warningf(ctx, "linapro-attend：应用 %s %s 拉取失败，%s 后第 %d 次重试：%v",
			appID, label, delay, attempt, err)
		if waitErr := sleepContext(ctx, delay); waitErr != nil {
			return value, gerror.Wrapf(err, "等待重试时已取消（%v）", waitErr)
		}
		value, err = call(ctx)
	}
	return value, err
}

// sleepContext 等待 delay；ctx 先结束时返回 ctx 的错误。
func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
