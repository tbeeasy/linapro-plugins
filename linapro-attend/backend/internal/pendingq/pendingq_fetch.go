// 本文件实现到期标记的读取与 member 反解。
//
// 读取用 Do 发原生命令 `ZRANGEBYSCORE <key> -inf <now> WITHSCORES LIMIT 0 <n>`（design D3）：
// gredis v2.10.2 的 ZRange 带 Limit 会把外层 option 一并展开、拼出非法命令，上下限又是 int64
// 写不了 -inf；ZRANGEBYSCORE 在 Redis 5.0 与 6.2 上都可用。连接固定 RESP2（见 respProtocol），
// 回复是扁平的 [member1 score1 member2 score2 ...]。
//
// 读取不改动队列：标记在处理成功后由条件删除移除，失败时由条件推迟改分数（见 pendingq_settle.go）。
package pendingq

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"
)

// markerFieldCount 是 member 按冒号切分后的字段数：app_id、tenant_id、emp_id、lark_user_id、work_date。
const markerFieldCount = 5

// FetchDue 读取分数不晚于 now 的标记，按分数升序，最多 limit 条。
//
// limit 必须为正数。Redis 不可用或回复格式异常时返回错误，调用方据此跳过本轮（design D15），
// 队列内容不受影响。
func (q *Queue) FetchDue(ctx context.Context, now time.Time, limit int) ([]Entry, error) {
	if limit <= 0 {
		return nil, gerror.Newf("读取待归属标记的条数上限必须为正数，实际 %d", limit)
	}
	reply, err := q.r.Do(ctx, "ZRANGEBYSCORE", q.key, "-inf", now.UnixMilli(), "WITHSCORES", "LIMIT", 0, limit)
	if err != nil {
		return nil, gerror.Wrapf(err, "读取到期待归属标记失败（%s）", q.key)
	}
	if reply == nil || reply.IsNil() {
		return nil, nil
	}
	return parseScoredReply(reply.Strings())
}

// parseScoredReply 把 RESP2 的 WITHSCORES 扁平回复解析为 Entry 列表。
func parseScoredReply(values []string) ([]Entry, error) {
	if len(values)%2 != 0 {
		return nil, gerror.Newf("待归属标记回复的元素数应为偶数，实际 %d", len(values))
	}
	entries := make([]Entry, 0, len(values)/2)
	for i := 0; i < len(values); i += 2 {
		score, err := strconv.ParseFloat(values[i+1], 64)
		if err != nil {
			return nil, gerror.Wrapf(err, "待归属标记 %s 的分数 %q 无法解析", values[i], values[i+1])
		}
		entries = append(entries, Entry{Member: values[i], Score: score})
	}
	return entries, nil
}

// ParseMarker 把 ZSET member 反解为 Marker，是 Marker.String 的逆操作。
//
// member 必须恰好有 5 段（app_id、lark_user_id、work_date 都不含冒号）；app_id 与 lark_user_id
// 不能为空，tenant_id 不能为负，emp_id 必须是正整数，work_date 必须是 yyyy-MM-dd。不满足时返回错误：
// 这类标记无法处理也无法修复，调用方应移出队列并告警（旧的四段格式也走这条路径）。
func ParseMarker(member string) (Marker, error) {
	fields := strings.Split(member, ":")
	if len(fields) != markerFieldCount {
		return Marker{}, gerror.Newf("待归属标记 %q 应有 %d 段，实际 %d 段", member, markerFieldCount, len(fields))
	}
	var (
		appID      = fields[0]
		larkUserID = fields[3]
		workDate   = fields[4]
	)
	if appID == "" || larkUserID == "" {
		return Marker{}, gerror.Newf("待归属标记 %q 缺少 app_id 或 lark_user_id", member)
	}
	tenantID, err := strconv.Atoi(fields[1])
	if err != nil || tenantID < 0 {
		return Marker{}, gerror.Newf("待归属标记 %q 的 tenant_id 不是非负整数", member)
	}
	empID, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || empID <= 0 {
		return Marker{}, gerror.Newf("待归属标记 %q 的 emp_id 不是正整数", member)
	}
	if _, err = time.Parse(WorkDateLayout, workDate); err != nil {
		return Marker{}, gerror.Newf("待归属标记 %q 的考勤日不是 yyyy-MM-dd", member)
	}
	return Marker{AppID: appID, TenantID: tenantID, EmpID: empID, LarkUserID: larkUserID, WorkDate: workDate}, nil
}
