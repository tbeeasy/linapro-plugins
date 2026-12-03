// 本文件覆盖单据员工锁（任务 6.1b，design D17，决策 9、10）：连本地真实 Redis（testdb.Redis，db 11）。
//
// 覆盖：临界区内锁键存在且 TTL 为 30 秒、结束后释放；被占用时首次 + 重试 3 次、每次间隔 200ms 后返回
// CodeDocBusy；持有超过 25 秒不再 Del；临界区 ctx 带 10 秒超时；没有连接池时构造失败。
package doclock

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// testEmp 返回一个随机员工号，避免与其他用例或残留键冲突，并在结束时删掉对应锁键。
func testEmp(t *testing.T, l *Locker, tenantID int) int64 {
	t.Helper()
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机员工号失败：%v", err)
	}
	empID := int64(binary.BigEndian.Uint32(buf[:]))
	t.Cleanup(func() {
		if _, err := l.r.Del(context.Background(), lockKey(tenantID, empID)); err != nil {
			t.Logf("清理锁键失败：%v", err)
		}
	})
	return empID
}

// TestDoHoldsAndReleases 校验临界区内锁键存在、TTL 不超过 30 秒，结束后锁键被删除。
func TestDoHoldsAndReleases(t *testing.T) {
	locker, err := New(testdb.Redis(t))
	if err != nil {
		t.Fatalf("构造单据锁失败：%v", err)
	}
	var (
		ctx    = context.Background()
		tenant = 3
		emp    = testEmp(t, locker, tenant)
		key    = lockKey(tenant, emp)
	)
	err = locker.Do(ctx, tenant, emp, func(ctx context.Context) error {
		ttl, ttlErr := locker.r.Do(ctx, "PTTL", key)
		if ttlErr != nil {
			return ttlErr
		}
		if ms := ttl.Int64(); ms <= 0 || ms > lockTTL.Milliseconds() {
			t.Errorf("临界区内锁键 TTL 应在 (0, 30000] 毫秒，实际 %d", ms)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > criticalTimeout || time.Until(deadline) < criticalTimeout-time.Second {
			t.Errorf("临界区 ctx 应带约 10 秒超时，实际 %v %v", deadline, ok)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("加锁执行失败：%v", err)
	}
	exists, err := locker.r.Exists(ctx, key)
	if err != nil || exists != 0 {
		t.Fatalf("结束后锁键应被删除，实际 exists=%d err=%v", exists, err)
	}
}

// TestDoBusyAfterRetries 校验锁被占用时：首次 + 重试 3 次，每次间隔 200ms，仍失败返回 CodeDocBusy，fn 不执行。
func TestDoBusyAfterRetries(t *testing.T) {
	locker, err := New(testdb.Redis(t))
	if err != nil {
		t.Fatalf("构造单据锁失败：%v", err)
	}
	var (
		ctx    = context.Background()
		tenant = 3
		emp    = testEmp(t, locker, tenant)
		waits  []time.Duration
	)
	if _, err = locker.r.Do(ctx, "SET", lockKey(tenant, emp), "1", "PX", 30000); err != nil {
		t.Fatalf("预置占用锁失败：%v", err)
	}
	locker.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	ran := false
	err = locker.Do(ctx, tenant, emp, func(context.Context) error {
		ran = true
		return nil
	})
	if !bizerr.Is(err, CodeDocBusy) {
		t.Fatalf("锁被占用时应返回 CodeDocBusy，实际 %v", err)
	}
	if ran {
		t.Fatal("没抢到锁时不应执行临界区")
	}
	if len(waits) != retryTimes {
		t.Fatalf("应重试 %d 次，实际等待 %d 次", retryTimes, len(waits))
	}
	for _, d := range waits {
		if d != retryInterval {
			t.Fatalf("每次重试应间隔 %s，实际 %s", retryInterval, d)
		}
	}
	// 别人持有的锁不能被释放逻辑误删。
	if exists, existsErr := locker.r.Exists(ctx, lockKey(tenant, emp)); existsErr != nil || exists != 1 {
		t.Fatalf("抢锁失败后不应删除别人持有的锁，exists=%d err=%v", exists, existsErr)
	}
}

// TestDoKeepsLockAfterDeadline 校验从抢锁起超过 25 秒才结束的临界区不再 Del，等锁自动过期。
func TestDoKeepsLockAfterDeadline(t *testing.T) {
	locker, err := New(testdb.Redis(t))
	if err != nil {
		t.Fatalf("构造单据锁失败：%v", err)
	}
	var (
		ctx    = context.Background()
		tenant = 3
		emp    = testEmp(t, locker, tenant)
		clock  = time.Now()
	)
	locker.now = func() time.Time { return clock }
	err = locker.Do(ctx, tenant, emp, func(context.Context) error {
		clock = clock.Add(releaseDeadline + time.Second)
		return nil
	})
	if err != nil {
		t.Fatalf("加锁执行失败：%v", err)
	}
	if exists, existsErr := locker.r.Exists(ctx, lockKey(tenant, emp)); existsErr != nil || exists != 1 {
		t.Fatalf("超过 25 秒后不应主动释放，锁键应仍在，exists=%d err=%v", exists, existsErr)
	}
}

// TestNewRequiresClient 校验没有 Redis 连接池时构造失败（Redis 是硬依赖）。
func TestNewRequiresClient(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("没有 Redis 连接池时应返回错误")
	}
}
