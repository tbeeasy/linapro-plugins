// 本文件覆盖到期标记的读取与 member 反解：解析是纯逻辑单测，读取连真实本地 Redis（见 newRedisTestQueue）。
package pendingq

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// TestParseMarkerRoundTrip 校验 ParseMarker 是 Marker.String 的逆操作。
func TestParseMarkerRoundTrip(t *testing.T) {
	want := Marker{AppID: "cli_a94972d0dc385bca", TenantID: 7, EmpID: 42, LarkUserID: "6916a8a8", WorkDate: "2026-11-18"}
	got, err := ParseMarker(want.String())
	if err != nil {
		t.Fatalf("解析合法标记失败：%v", err)
	}
	if got != want {
		t.Fatalf("反解结果期望 %+v，实际 %+v", want, got)
	}
}

// TestParseMarkerRejectsMalformed 校验格式非法的 member 一律报错，由调用方移出队列。
func TestParseMarkerRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"段数不足":          "cli_x:1:42:2026-11-18",
		"段数过多":          "cli_x:1:42:u1:extra:2026-11-18",
		"旧的四段格式":        "cli_x:42:u1:2026-11-18",
		"缺 app_id":      ":1:42:u1:2026-11-18",
		"缺 user_id":     "cli_x:1:42::2026-11-18",
		"tenant_id 非数字": "cli_x:x:42:u1:2026-11-18",
		"tenant_id 为负":  "cli_x:-1:42:u1:2026-11-18",
		"emp_id 非数字":    "cli_x:1:abc:u1:2026-11-18",
		"emp_id 为 0":    "cli_x:1:0:u1:2026-11-18",
		"考勤日格式错":        "cli_x:1:42:u1:20261118",
	}
	for name, member := range cases {
		if _, err := ParseMarker(member); err == nil {
			t.Errorf("%s：%q 应解析失败", name, member)
		}
	}
}

// TestParseScoredReply 校验 RESP2 扁平回复的解析与异常形态。
func TestParseScoredReply(t *testing.T) {
	entries, err := parseScoredReply([]string{"a:1:1:u:2026-11-20", "1763600000123", "b:1:2:v:2026-11-20", "1763600000124.5"})
	if err != nil {
		t.Fatalf("解析合法回复失败：%v", err)
	}
	if len(entries) != 2 || entries[0].Score != 1763600000123 || entries[1].Score != 1763600000124.5 {
		t.Fatalf("解析结果不符合预期：%+v", entries)
	}
	if _, err = parseScoredReply([]string{"a:1:1:u:2026-11-20"}); err == nil {
		t.Fatal("奇数个元素应报错")
	}
	if _, err = parseScoredReply([]string{"a:1:1:u:2026-11-20", "not-a-number"}); err == nil {
		t.Fatal("分数无法解析应报错")
	}
}

// TestFetchDueBurstWithinWindowReadTogether 校验 5 秒窗口内 40 人先后入队，到期后一次读取全部取回
// （design D3「到期延迟与 tick」：同一轮内已到期的标记一次取走），且到期前一条都读不到。
func TestFetchDueBurstWithinWindowReadTogether(t *testing.T) {
	queue := newRedisTestQueue(t)
	ctx := context.Background()
	start := time.Now()
	for i := 1; i <= 40; i++ {
		marker := Marker{AppID: "cli_burst", EmpID: int64(i), LarkUserID: "u" + strconv.Itoa(i), WorkDate: "2026-11-20"}
		if err := queue.Enqueue(ctx, marker); err != nil {
			t.Fatalf("第 %d 人入队失败：%v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed >= ReadyDelay {
		t.Fatalf("40 人入队耗时 %s，超出 5 秒窗口，前提不成立", elapsed)
	}

	early, err := queue.FetchDue(ctx, start, 500)
	if err != nil {
		t.Fatalf("到期前读取失败：%v", err)
	}
	if len(early) != 0 {
		t.Fatalf("入队后 5 秒内不应有到期标记，实际 %d 条", len(early))
	}

	due, err := queue.FetchDue(ctx, time.Now().Add(ReadyDelay), 500)
	if err != nil {
		t.Fatalf("到期后读取失败：%v", err)
	}
	if len(due) != 40 {
		t.Fatalf("到期后一次读取应取回 40 条，实际 %d 条", len(due))
	}
	for _, entry := range due {
		if _, parseErr := ParseMarker(entry.Member); parseErr != nil {
			t.Fatalf("读回的标记无法解析：%v", parseErr)
		}
	}
}

// TestFetchDueHonorsLimitAndOrder 校验只取到期标记、按分数升序、不超过上限。
func TestFetchDueHonorsLimitAndOrder(t *testing.T) {
	queue := newRedisTestQueue(t)
	ctx := context.Background()
	base := time.Now().UnixMilli()
	// 分数依次为 base+0、+1000、…、+4000；最后一条在 now 之后，不应被读到。
	for i := 0; i < 5; i++ {
		member := Marker{AppID: "cli_order", EmpID: int64(i + 1), LarkUserID: "u" + strconv.Itoa(i), WorkDate: "2026-11-20"}.String()
		if _, err := queue.r.Do(ctx, "ZADD", queue.key, base+int64(i)*1000, member); err != nil {
			t.Fatalf("写入测试标记失败：%v", err)
		}
	}
	now := time.UnixMilli(base + 3500)

	limited, err := queue.FetchDue(ctx, now, 2)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if len(limited) != 2 || limited[0].Score != float64(base) || limited[1].Score != float64(base+1000) {
		t.Fatalf("上限 2 应按分数升序取最早的 2 条，实际 %+v", limited)
	}

	all, err := queue.FetchDue(ctx, now, 500)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if len(all) != 4 {
		t.Fatalf("应只读到 4 条已到期标记，实际 %d 条", len(all))
	}
}
