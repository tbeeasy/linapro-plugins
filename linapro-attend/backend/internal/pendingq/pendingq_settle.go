// 本文件实现标记处理完后的收尾：条件删除与条件推迟。
//
// 两个操作都用 Lua 脚本在 Redis 侧原子执行「分数仍等于读到的值才动」（design D3）：
//   - worker 读到标记之后、处理完之前，同一员工同一考勤日可能又打了一次卡，Enqueue 会把分数刷成
//     新的「入队时间 + ReadyDelay」。这时直接 ZREM 会把新打卡的触发信号一起删掉，直接 ZADD 推迟
//     又会把本该 5 秒后处理的新打卡拖到推迟时刻；
//   - 所以分数已变的标记两个操作都跳过，留给下一轮按新分数处理。
//
// 一轮的全部标记合成一次 EVAL，不按条逐个往返。分数按 strconv 'f' -1 格式回传，能精确还原
// 读到的 float64；Redis 侧用 tonumber 比较，与 ZSCORE 的值同为双精度，比较是精确的。
package pendingq

import (
	"context"
	"strconv"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"
)

// removeUnchangedScript 删除分数未变的标记，返回实际删除数。
//
// KEYS[1] 是队列键；ARGV 依次为 member1, score1, member2, score2, ...
const removeUnchangedScript = `
local removed = 0
for i = 1, #ARGV, 2 do
  local current = redis.call('ZSCORE', KEYS[1], ARGV[i])
  if current and tonumber(current) == tonumber(ARGV[i + 1]) then
    removed = removed + redis.call('ZREM', KEYS[1], ARGV[i])
  end -- if
end -- for
return removed
`

// postponeUnchangedScript 把分数未变的标记改到新分数，返回实际推迟数。
//
// KEYS[1] 是队列键；ARGV[1] 是新分数，其后依次为 member, score, ...
// ZADD 带 XX：标记在处理期间已被移除时不重新加回来。
const postponeUnchangedScript = `
local postponed = 0
for i = 2, #ARGV, 2 do
  local current = redis.call('ZSCORE', KEYS[1], ARGV[i])
  if current and tonumber(current) == tonumber(ARGV[i + 1]) then
    redis.call('ZADD', KEYS[1], 'XX', ARGV[1], ARGV[i])
    postponed = postponed + 1
  end -- if
end -- for
return postponed
`

// RemoveUnchanged 删除分数仍等于读取时分数的标记，返回实际删除数。
//
// 分数已被刷新（处理期间又打卡）或标记已不存在的条目不会被删除，也不计数。entries 为空时
// 返回 0 且不报错；Redis 执行失败返回错误，标记原样保留，下一轮会再次被读到。
func (q *Queue) RemoveUnchanged(ctx context.Context, entries []Entry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(entries)*2)
	args = appendEntryArgs(args, entries)
	reply, err := q.r.GroupScript().Eval(ctx, removeUnchangedScript, 1, []string{q.key}, args)
	if err != nil {
		return 0, gerror.Wrapf(err, "条件删除待归属标记失败（%s，%d 条）", q.key, len(entries))
	}
	return reply.Int(), nil
}

// PostponeUnchanged 把分数仍等于读取时分数的标记推迟到 until，返回实际推迟数。
//
// 分数已被刷新的标记保持新分数（会更早被处理），已不存在的标记不会被重新加入。entries 为空时
// 返回 0 且不报错；Redis 执行失败返回错误，标记保持原分数，下一轮会立即再次被读到。
func (q *Queue) PostponeUnchanged(ctx context.Context, entries []Entry, until time.Time) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(entries)*2)
	args = append(args, until.UnixMilli())
	args = appendEntryArgs(args, entries)
	reply, err := q.r.GroupScript().Eval(ctx, postponeUnchangedScript, 1, []string{q.key}, args)
	if err != nil {
		return 0, gerror.Wrapf(err, "条件推迟待归属标记失败（%s，%d 条）", q.key, len(entries))
	}
	return reply.Int(), nil
}

// appendEntryArgs 按 member, score 交替追加脚本参数；分数用最短可精确还原的十进制表示。
func appendEntryArgs(args []any, entries []Entry) []any {
	for _, entry := range entries {
		args = append(args, entry.Member, strconv.FormatFloat(entry.Score, 'f', -1, 64))
	}
	return args
}
