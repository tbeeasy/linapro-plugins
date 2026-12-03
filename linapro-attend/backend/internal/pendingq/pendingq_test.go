// 本文件覆盖待归属队列的键格式与构造约束，并提供连真实 Redis 的集成测试 helper。
//
// 集成测试约定：连本地 127.0.0.1:6379 的 db 9（与开发环境 db 0 隔离），队列键带随机后缀，
// t.Cleanup 删除键。Redis 是硬依赖（design D15），连不上时直接失败，不跳过。
package pendingq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/redisconn"
)

// 集成测试连接参数。
const (
	// testRedisAddress 是本地开发 Redis 地址。
	testRedisAddress = "127.0.0.1:6379"
	// testRedisDB 是集成测试专用的逻辑库，避开开发环境默认的 db 0。
	testRedisDB = 9
)

// newRedisTestQueue 连接本地 Redis 并返回使用随机键的队列；连不上时失败（Redis 是硬依赖）。
func newRedisTestQueue(t *testing.T) *Queue {
	t.Helper()
	client, err := redisconn.New(redisconn.Config{Address: testRedisAddress, DB: testRedisDB})
	if err != nil {
		t.Fatalf("构造 Redis 连接池失败：%v", err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		if closeErr := client.Close(ctx); closeErr != nil {
			t.Logf("关闭 Redis 连接池失败：%v", closeErr)
		}
	})
	queue, err := New(client, Config{TTL: time.Hour})
	if err != nil {
		t.Fatalf("构造队列失败：%v", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, pingErr := queue.r.Do(pingCtx, "PING"); pingErr != nil {
		t.Fatalf("本地 Redis（%s db=%d）不可用：%v", testRedisAddress, testRedisDB, pingErr)
	}
	suffix := make([]byte, 6)
	if _, err = rand.Read(suffix); err != nil {
		t.Fatalf("生成随机键后缀失败：%v", err)
	}
	queue.key = queueKey + ".test." + hex.EncodeToString(suffix)
	t.Cleanup(func() {
		if _, delErr := queue.r.Do(ctx, "DEL", queue.key); delErr != nil {
			t.Logf("清理测试键 %s 失败：%v", queue.key, delErr)
		}
	})
	return queue
}

// zscore 读取测试键中某个标记的当前分数；标记不存在时 ok 为 false。
func zscore(t *testing.T, queue *Queue, member string) (score float64, ok bool) {
	t.Helper()
	reply, err := queue.r.Do(context.Background(), "ZSCORE", queue.key, member)
	if err != nil {
		t.Fatalf("读取标记 %s 分数失败：%v", member, err)
	}
	if reply == nil || reply.IsNil() {
		return 0, false
	}
	return reply.Float64(), true
}

// TestMarkerString 校验 ZSET member 为 <app_id>:<tenant_id>:<emp_id>:<lark_user_id>:<work_date>（design D3）。
func TestMarkerString(t *testing.T) {
	marker := Marker{AppID: "cli_a94972d0dc385bca", TenantID: 7, EmpID: 42, LarkUserID: "6916a8a8", WorkDate: "2026-11-18"}
	if got, want := marker.String(), "cli_a94972d0dc385bca:7:42:6916a8a8:2026-11-18"; got != want {
		t.Fatalf("member 期望 %s，实际 %s", want, got)
	}
}

// TestNewRequiresClient 校验没有 Redis 连接池时构造失败：Redis 是硬依赖，不存在降级队列（design D15）。
func TestNewRequiresClient(t *testing.T) {
	if _, err := New(nil, Config{TTL: time.Hour}); err == nil {
		t.Fatal("没有 Redis 连接池时构造队列应返回错误")
	}
}
