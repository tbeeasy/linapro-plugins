// 本文件覆盖条件删除与条件推迟，全部连真实本地 Redis（见 newRedisTestQueue）。
package pendingq

import (
	"context"
	"testing"
	"time"
)

// TestRemoveUnchangedKeepsRefreshedMarker 校验处理期间分数被刷新（又打了一次卡）的标记不被删除，
// 分数没变的标记被删除（design D3「分数没变才删」）。
func TestRemoveUnchangedKeepsRefreshedMarker(t *testing.T) {
	queue := newRedisTestQueue(t)
	ctx := context.Background()
	var (
		refreshed = Marker{AppID: "cli_rm", EmpID: 1, LarkUserID: "u1", WorkDate: "2026-11-20"}
		untouched = Marker{AppID: "cli_rm", EmpID: 2, LarkUserID: "u2", WorkDate: "2026-11-20"}
	)
	for _, marker := range []Marker{refreshed, untouched} {
		if err := queue.Enqueue(ctx, marker); err != nil {
			t.Fatalf("入队失败：%v", err)
		}
	}
	entries, err := queue.FetchDue(ctx, time.Now().Add(ReadyDelay), 500)
	if err != nil || len(entries) != 2 {
		t.Fatalf("应读到 2 条标记，实际 %d 条，err=%v", len(entries), err)
	}

	// 模拟 worker 处理期间同一员工同一考勤日再次打卡：分数被刷成更晚的值。
	readScore, _ := zscore(t, queue, refreshed.String())
	newScore := readScore + 3000
	if _, err = queue.r.Do(ctx, "ZADD", queue.key, int64(newScore), refreshed.String()); err != nil {
		t.Fatalf("刷新分数失败：%v", err)
	}

	removed, err := queue.RemoveUnchanged(ctx, entries)
	if err != nil {
		t.Fatalf("条件删除失败：%v", err)
	}
	if removed != 1 {
		t.Fatalf("只应删除分数未变的 1 条，实际 removed=%d", removed)
	}
	if score, ok := zscore(t, queue, refreshed.String()); !ok || score != newScore {
		t.Fatalf("分数被刷新的标记应保留新分数 %v，实际 ok=%t score=%v", newScore, ok, score)
	}
	if _, ok := zscore(t, queue, untouched.String()); ok {
		t.Fatal("分数未变的标记应被删除")
	}
}

// TestPostponeUnchangedThenDueAgain 校验失败推迟后到期前读不到、到期后再次读到，
// 且推迟不会覆盖处理期间被刷新的分数、不会把已移除的标记加回来。
func TestPostponeUnchangedThenDueAgain(t *testing.T) {
	queue := newRedisTestQueue(t)
	ctx := context.Background()
	var (
		failed    = Marker{AppID: "cli_pp", EmpID: 1, LarkUserID: "u1", WorkDate: "2026-11-20"}
		refreshed = Marker{AppID: "cli_pp", EmpID: 2, LarkUserID: "u2", WorkDate: "2026-11-20"}
		vanished  = Marker{AppID: "cli_pp", EmpID: 3, LarkUserID: "u3", WorkDate: "2026-11-20"}
	)
	for _, marker := range []Marker{failed, refreshed, vanished} {
		if err := queue.Enqueue(ctx, marker); err != nil {
			t.Fatalf("入队失败：%v", err)
		}
	}
	readAt := time.Now().Add(ReadyDelay)
	entries, err := queue.FetchDue(ctx, readAt, 500)
	if err != nil || len(entries) != 3 {
		t.Fatalf("应读到 3 条标记，实际 %d 条，err=%v", len(entries), err)
	}

	// 处理期间：refreshed 又打卡（分数刷新），vanished 被其他路径移除。
	refreshedScore, _ := zscore(t, queue, refreshed.String())
	refreshedScore += 1000
	if _, err = queue.r.Do(ctx, "ZADD", queue.key, int64(refreshedScore), refreshed.String()); err != nil {
		t.Fatalf("刷新分数失败：%v", err)
	}
	if _, err = queue.r.Do(ctx, "ZREM", queue.key, vanished.String()); err != nil {
		t.Fatalf("移除标记失败：%v", err)
	}

	const retryDelay = 30 * time.Second
	until := readAt.Add(retryDelay)
	postponed, err := queue.PostponeUnchanged(ctx, entries, until)
	if err != nil {
		t.Fatalf("条件推迟失败：%v", err)
	}
	if postponed != 1 {
		t.Fatalf("只应推迟分数未变的 1 条，实际 postponed=%d", postponed)
	}
	if score, ok := zscore(t, queue, refreshed.String()); !ok || score != refreshedScore {
		t.Fatalf("被刷新的标记应保留新分数 %v，实际 ok=%t score=%v", refreshedScore, ok, score)
	}
	if _, ok := zscore(t, queue, vanished.String()); ok {
		t.Fatal("推迟不应把已移除的标记加回来")
	}

	// 推迟时刻之前只读得到 refreshed，读不到 failed。
	before, err := queue.FetchDue(ctx, until.Add(-time.Millisecond), 500)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	for _, entry := range before {
		if entry.Member == failed.String() {
			t.Fatal("推迟到期前不应读到失败标记")
		}
	}
	// 到期后再次读到，分数正是推迟时刻。
	after, err := queue.FetchDue(ctx, until, 500)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	found := false
	for _, entry := range after {
		if entry.Member == failed.String() {
			found = true
			if entry.Score != float64(until.UnixMilli()) {
				t.Fatalf("推迟后的分数应为 %d，实际 %v", until.UnixMilli(), entry.Score)
			}
		}
	}
	if !found {
		t.Fatal("推迟到期后应再次读到失败标记")
	}
}

// TestSettleEmptyEntriesIsNoop 校验没有条目时收尾操作静默返回 0、不访问 Redis。
func TestSettleEmptyEntriesIsNoop(t *testing.T) {
	queue := newRedisTestQueue(t)
	ctx := context.Background()
	if removed, removeErr := queue.RemoveUnchanged(ctx, nil); removed != 0 || removeErr != nil {
		t.Fatalf("没有条目时删除应返回 0 且不报错，实际 %d %v", removed, removeErr)
	}
	if postponed, postponeErr := queue.PostponeUnchanged(ctx, nil, time.Now()); postponed != 0 || postponeErr != nil {
		t.Fatalf("没有条目时推迟应返回 0 且不报错，实际 %d %v", postponed, postponeErr)
	}
}
