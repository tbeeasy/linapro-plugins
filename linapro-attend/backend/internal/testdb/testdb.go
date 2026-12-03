// Package testdb 是 linapro-attend 集成测试的数据库与 Redis 准备工具，只给 _test.go 使用，生产代码不得引用。
//
// 约定（与 service/daily 的 daily_settle_pg_test.go 一致）：
//   - 数据库：LINA_TEST_DATABASE_DSN，未设置时用本地开发库；按插件安装 SQL 建表（幂等）；
//   - 隔离：每个用例用 Tenant 取一个随机租户号写数据，t.Cleanup 按租户硬删本用例写入的行，不碰真实数据；
//   - Redis：本地 127.0.0.1:6379 的 db 11（与开发 db 0、队列测试 db 9 / 10 隔离）；
//   - 连不上数据库或 Redis 时直接失败，不跳过：Redis 是硬依赖（design D15），单据锁与台账必须实跑。
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/database/gredis"
	"github.com/gogf/gf/v2/frame/g"

	_ "lina-core/pkg/dbdriver"

	"lina-plugin-linapro-attend/backend/internal/redisconn"
)

// defaultDSN 是本地开发库连接串（与 hack/config.yaml 一致）。
const defaultDSN = "pgsql:postgres:postgres@tcp(127.0.0.1:5432)/linapro?sslmode=disable"

// 集成测试 Redis 参数。
const (
	// redisAddress 是本地开发 Redis 地址。
	redisAddress = "127.0.0.1:6379"
	// redisDB 是单据锁测试专用的逻辑库。
	redisDB = 11
)

// tenantTables 是按租户清理的插件表；document 有 deleted_at，用原生 DELETE 才是硬删。
var tenantTables = []string{
	"plugin_linapro_attend_document",
	"plugin_linapro_attend_leave_balance",
	"plugin_linapro_attend_comp_grant",
	"plugin_linapro_attend_leave_deduction",
	"plugin_linapro_attend_daily",
	"plugin_linapro_attend_holiday",
}

// Setup 把默认数据库指向测试库并按安装 SQL 建表，返回上下文；用例结束时关闭连接并还原配置。
func Setup(t *testing.T) context.Context {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("LINA_TEST_DATABASE_DSN"))
	if dsn == "" {
		dsn = defaultDSN
	}
	original := gdb.GetAllConfig()
	if err := gdb.SetConfig(gdb.Config{gdb.DefaultGroupName: gdb.ConfigGroup{{Link: dsn}}}); err != nil {
		t.Fatalf("配置测试数据库失败：%v", err)
	}
	ctx := context.Background()
	if _, err := g.DB().Exec(ctx, installSQL(t)); err != nil {
		t.Fatalf("测试数据库不可用或建表失败：%v", err)
	}
	t.Cleanup(func() {
		if err := g.DB().Close(ctx); err != nil {
			t.Errorf("关闭测试数据库失败：%v", err)
		}
		if err := gdb.SetConfig(original); err != nil {
			t.Errorf("还原数据库配置失败：%v", err)
		}
	})
	return ctx
}

// Tenant 返回一个随机测试租户号，并在用例结束时硬删该租户在插件表里的全部行。
//
// 必须在 Setup 之后调用：清理注册得晚、执行得早，保证删数据时连接还没关。
func Tenant(t *testing.T, ctx context.Context) int {
	t.Helper()
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成测试租户号失败：%v", err)
	}
	tenantID := 800_000_000 + int(binary.BigEndian.Uint32(buf[:])%100_000_000)
	t.Cleanup(func() {
		for _, table := range tenantTables {
			if _, err := g.DB().Exec(ctx, "DELETE FROM "+table+" WHERE tenant_id = $1", tenantID); err != nil {
				t.Errorf("清理 %s 的测试数据失败：%v", table, err)
			}
		}
	})
	return tenantID
}

// Redis 连接本地测试 Redis 并返回连接池；连不上时失败。用例结束时关闭连接池。
func Redis(t *testing.T) *gredis.Redis {
	t.Helper()
	client, err := redisconn.New(redisconn.Config{Address: redisAddress, DB: redisDB})
	if err != nil {
		t.Fatalf("构造测试 Redis 连接池失败：%v", err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		if closeErr := client.Close(ctx); closeErr != nil {
			t.Logf("关闭测试 Redis 连接池失败：%v", closeErr)
		}
	})
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err = client.Do(pingCtx, "PING"); err != nil {
		t.Fatalf("本地 Redis（%s db=%d）不可用：%v", redisAddress, redisDB, err)
	}
	return client
}

// installSQL 读取插件安装 SQL（与生产建表同源）。
func installSQL(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位 testdb 源文件路径")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "manifest", "sql", "001-linapro-attend-schema.sql")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取安装 SQL 失败：%v", err)
	}
	return string(b)
}
