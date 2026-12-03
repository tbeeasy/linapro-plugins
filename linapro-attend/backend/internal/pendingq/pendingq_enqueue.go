// 本文件实现待归属标记的入队。
//
// 入队语义（design D3）：
//   - ZSET 的 score 是最早可处理时间：入队时间 + ReadyDelay（毫秒），worker 按 `-inf ~ now` 取到期标记；
//   - member 是 `<app_id>:<tenant_id>:<emp_id>:<lark_user_id>:<work_date>`，同一人同一天重复入队只留一个成员，
//     score 被刷新为最新一次入队时间 + ReadyDelay（失败退避中的标记也会因新打卡提前到期）；
//   - 每次入队顺带续期队列键的安全网 TTL，避免长期无人消费时键无限增长。
package pendingq

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/database/gredis"
	"github.com/gogf/gf/v2/errors/gerror"
)

// Enqueue 投递一条待归属标记。
//
// 写入失败时返回错误，由调用方决定处理方式（回调路径：流水已落库，记日志后仍返回成功，
// 缺的实时归属由每日对账补算，design D15）。
// 本方法不重试：重试由飞书重推与每日对账覆盖，回调路径必须尽快返回。
func (q *Queue) Enqueue(ctx context.Context, marker Marker) error {
	member := gredis.ZAddMember{
		Score:  float64(time.Now().Add(ReadyDelay).UnixMilli()),
		Member: marker.String(),
	}
	if _, err := q.r.GroupSortedSet().ZAdd(ctx, q.key, &gredis.ZAddOption{}, member); err != nil {
		return gerror.Wrapf(err, "写入待归属标记失败（%s）", marker.String())
	}
	if q.ttl <= 0 {
		return nil
	}
	if _, err := q.r.GroupGeneric().Expire(ctx, q.key, int64(q.ttl.Seconds())); err != nil {
		return gerror.Wrapf(err, "设置待归属队列过期时间失败（%s）", q.key)
	}
	return nil
}
