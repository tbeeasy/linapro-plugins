// 本文件是每日记录行锁的数据库集成测试（design D22「行锁」，任务 8.4g）：连真实 PostgreSQL
// （LINA_TEST_DATABASE_DSN，未设置时用本地开发库），按安装 SQL 建表，让两个写入方并发写同一员工同一天，
// 断言后提交方基于加锁后读到的最新行重算，不出现「快照是新的、判定是按旧班次算的」。
//
// 为什么要连库：行锁是 SQL 语义（SELECT ... FOR UPDATE）。替身只能断言「调用了加锁入口」，
// 证明不了两个事务真的互相等待、也复现不出「读到旧行 → 对方提交 → 自己覆盖」的丢失更新。
//
// 反向验证：把 daily_lock.go 的 LockUpdate() 去掉后跑本用例会失败——worker 在等待窗口里读到的是
// 旧快照，随后把自己的判定覆盖回去，最终行的判定与新快照对不上。
package daily

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"

	_ "lina-core/pkg/dbdriver"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// setupLockDB 把包测试指向真实数据库、按安装 SQL 建表，返回上下文与本用例专用的 app_id 前缀。
//
// 每日记录、流水、班次镜像都按 app_id 前缀清理：班次镜像没有 tenant_id（design D16），不能按租户清。
func setupLockDB(t *testing.T) (context.Context, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("LINA_TEST_DATABASE_DSN"))
	if dsn == "" {
		dsn = defaultTestDSN
	}
	original := gdb.GetAllConfig()
	if err := gdb.SetConfig(gdb.Config{gdb.DefaultGroupName: gdb.ConfigGroup{{Link: dsn}}}); err != nil {
		t.Fatalf("配置测试数据库失败: %v", err)
	}
	ctx := context.Background()
	if _, err := g.DB().Exec(ctx, installSQL(t)); err != nil {
		t.Skipf("测试数据库不可用，跳过（%v）", err)
	}

	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成前缀: %v", err)
	}
	prefix := "ut-lock-" + hex.EncodeToString(buf) + "-"
	t.Cleanup(func() {
		for _, statement := range []string{
			`DELETE FROM plugin_linapro_attend_daily WHERE app_id LIKE $1`,
			`DELETE FROM plugin_linapro_attend_flow WHERE app_id LIKE $1`,
			`DELETE FROM plugin_linapro_attend_shift WHERE app_id LIKE $1`,
		} {
			if _, err := g.DB().Exec(ctx, statement, prefix+"%"); err != nil {
				t.Errorf("清理测试数据失败（%s）: %v", statement, err)
			}
		}
		if err := g.DB().Close(ctx); err != nil {
			t.Errorf("关闭测试数据库失败: %v", err)
		}
		if err := gdb.SetConfig(original); err != nil {
			t.Errorf("还原数据库配置失败: %v", err)
		}
	})
	return ctx, prefix
}

// lockProbeStore 包一层真实 store，在加锁与归属写回处插入同步点，用来把两个事务的交错固定下来。
type lockProbeStore struct {
	store
	// beforeLock 在真正加锁读之前调用：用来保证对方已经开始抢锁。
	beforeLock func()
	// beforeAttributionWrite 在归属写回之前调用（此时本事务已持有行锁）。
	beforeAttributionWrite func()
}

// LockDailies 先执行探针，再走真实的加锁读取。
func (p *lockProbeStore) LockDailies(ctx context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error) {
	if p.beforeLock != nil {
		p.beforeLock()
	}
	return p.store.LockDailies(ctx, keys)
}

// UpsertAttribution 先执行探针，再走真实的归属写入。
func (p *lockProbeStore) UpsertAttribution(ctx context.Context, rows []*do.Daily) error {
	if p.beforeAttributionWrite != nil {
		p.beforeAttributionWrite()
	}
	return p.store.UpsertAttribution(ctx, rows)
}

// TestTransactionSetsLockTimeout 校验事务里确实生效了 5 秒等锁超时（SET LOCAL 只作用于当前事务）。
func TestTransactionSetsLockTimeout(t *testing.T) {
	ctx, _ := setupLockDB(t)
	var inside string
	if err := (dailyStoreDAO{}).Transaction(ctx, func(txCtx context.Context) error {
		value, getErr := dao.Daily.DB().GetValue(txCtx, "SHOW lock_timeout")
		if getErr != nil {
			return getErr
		}
		inside = value.String()
		return nil
	}); err != nil {
		t.Fatalf("事务执行失败: %v", err)
	}
	if inside != lockTimeout {
		t.Fatalf("事务内的等锁超时应为 %s，实际 %q", lockTimeout, inside)
	}
}

// TestDailyRowLockSerializesAttributionAndSnapshot 校验归属 worker 与排班刷新并发写同一天时，
// 后提交方读到的是先提交方写下的行：
//   - 有行锁：worker 先锁住行，排班刷新等它提交后才读到最新行（带打卡），再按新班次重算，最终判定与快照一致；
//   - 没有行锁：排班刷新在 worker 写回前就提交了新快照，worker 随后用旧快照的判定覆盖回去，
//     最终「快照是新的、判定是按旧班次算的」。
func TestDailyRowLockSerializesAttributionAndSnapshot(t *testing.T) {
	var (
		ctx, prefix = setupLockDB(t)
		tenantID    = 910_001
		empID       = int64(910_001)
		day         = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		// 判定时刻放在下班窗口关闭之后，避免窗口未关导致「待处理」混淆断言。
		now = day.Add(21 * time.Hour)
	)

	// 新班次镜像：10:30–19:30（旧快照是 09:30–18:30，09:30 上班时 10:00 打卡算迟到 30 分钟）。
	if _, err := dao.Shift.Ctx(ctx).Data(&do.Shift{
		AppId:                    prefix,
		ShiftId:                  "1002",
		ShiftName:                "晚班",
		OnTime:                   "10:30",
		OffTime:                  "19:30",
		OnMinutes:                10*60 + 30,
		OffMinutes:               19*60 + 30,
		OnAdvanceMinutes:         60,
		OffDelayMinutes:          60,
		LateMinutesAsSeriousLate: 60,
		LateMinutesAsLack:        120,
		EarlyMinutesAsLack:       120,
	}).Insert(); err != nil {
		t.Fatalf("写入班次镜像失败: %v", err)
	}

	// 旧快照：09:30–18:30，上班窗口到 11:30、下班窗口到 19:30。
	var (
		onTime      = day.Add(9*time.Hour + 30*time.Minute)
		offTime     = day.Add(18*time.Hour + 30*time.Minute)
		checkinEnd  = day.Add(11*time.Hour + 30*time.Minute)
		checkoutEnd = day.Add(19*time.Hour + 30*time.Minute)
	)
	id, err := dao.Daily.Ctx(ctx).Data(&do.Daily{
		TenantId: tenantID, AppId: prefix, EmpId: empID, WorkDate: day,
		ScheduleStatus: int(docenum.ScheduleShifted), Status: int(processPending),
		GroupId: "7647", ShiftId: "1001", ShiftName: "标准班",
		ShiftOnTime: &onTime, ShiftOffTime: &offTime,
		CheckinWindowStart: &onTime, CheckinWindowEnd: &checkinEnd,
		CheckoutWindowStart: &offTime, CheckoutWindowEnd: &checkoutEnd,
		LateMinutesAsSeriousLate: 60, LateMinutesAsLack: 120, EarlyMinutesAsLack: 120,
		CheckInStatus: int(statusUndecided), CheckOutStatus: int(statusUndecided),
	}).InsertAndGetId()
	if err != nil {
		t.Fatalf("写入每日记录失败: %v", err)
	}
	// 读回一次：DATE 列由驱动还原成本地日期，后续输入统一用读回的值，避免时区表示差异。
	var seeded *entity.Daily
	if err = dao.Daily.Ctx(ctx).WherePri(id).Scan(&seeded); err != nil {
		t.Fatalf("读回每日记录失败: %v", err)
	}
	var (
		workDate = seeded.WorkDate
		inFlow   = testLarkFlow("lock-in-1", day.Add(10*time.Hour), false)
	)

	// worker 侧：归属写回前先把「已加锁读回旧行」的消息发出去，再等对方开始抢锁；
	// 等不到对方完成（有行锁时对方在等锁）就继续提交，让排班刷新随后按最新行重算。
	var (
		workerLocked    = make(chan struct{})
		snapshotStarted = make(chan struct{})
		snapshotDone    = make(chan struct{})
		workerStore     = &lockProbeStore{store: dailyStoreDAO{}, beforeAttributionWrite: func() {
			close(workerLocked)
			select {
			case <-snapshotStarted:
			case <-time.After(2 * time.Second):
			}
			select {
			case <-snapshotDone:
			case <-time.After(time.Second):
			}
		}}
		snapshotStore = &lockProbeStore{store: dailyStoreDAO{}, beforeLock: func() {
			close(snapshotStarted)
		}}
		workerSvc   = newService(workerStore, nil, nil, nil, nil)
		snapshotSvc = newService(snapshotStore, nil, nil, nil, nil)
	)
	workerSvc.now = func() time.Time { return now }
	snapshotSvc.now = func() time.Time { return now }

	var (
		workerErrs []error
		snapErrs   error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		workerErrs = workerSvc.RefreshAttribution(ctx, []attribution.Subject{{
			Marker: pendingq.Marker{
				AppID: prefix, TenantID: tenantID, EmpID: empID,
				LarkUserID: "u-lock", WorkDate: workDate.Format(dateLayout),
			},
			Tasks: []larkattend.UserTask{testTaskWithRecords(workDate, "1002", inFlow, nil)},
		}})
	}()
	<-workerLocked
	go func() {
		defer wg.Done()
		_, snapErrs = snapshotSvc.RefreshSnapshot(ctx, []SnapshotInput{{
			AppID: prefix, TenantID: tenantID, EmpID: empID,
			WorkDate: workDate, GroupID: "7647", ShiftID: "1002",
		}})
		close(snapshotDone)
	}()
	wg.Wait()

	if len(workerErrs) != 1 || workerErrs[0] != nil {
		t.Fatalf("归属写入应成功，实际 %v", workerErrs)
	}
	if snapErrs != nil {
		t.Fatalf("刷新快照应成功，实际 %v", snapErrs)
	}

	var final *entity.Daily
	if err = dao.Daily.Ctx(ctx).WherePri(id).Scan(&final); err != nil {
		t.Fatalf("读回最终记录失败: %v", err)
	}
	// 最终快照必须已经是新班次：排班刷新确实写到了这一行。
	if final.ShiftId != "1002" {
		t.Fatalf("最终记录应保留排班刷新写入的新班次 1002，实际 %q", final.ShiftId)
	}
	if final.ShiftOnTime == nil || !final.ShiftOnTime.Equal(day.Add(10*time.Hour+30*time.Minute)) {
		t.Fatalf("最终记录的应上班时间应是新班次的 10:30，实际 %v", final.ShiftOnTime)
	}
	// 判定必须按新快照算：10:00 打卡早于 10:30 上班，正常。
	// 没有行锁时这里会是迟到（worker 用旧快照 09:30 算出的 30 分钟），即「快照新、判定旧」。
	if final.CheckInStatus != int(statusNormal) || final.LateMinutes != 0 {
		t.Fatalf("判定必须基于新快照：10:00 打卡应为正常，实际 状态=%d 迟到=%d（出现了「快照新、判定旧」）",
			final.CheckInStatus, final.LateMinutes)
	}
	if final.CheckInRecordId != inFlow.RecordID {
		t.Fatalf("最终记录应保留 worker 写入的打卡流水 %s，实际 %q", inFlow.RecordID, final.CheckInRecordId)
	}
	if final.Status != int(processDone) {
		t.Fatalf("两端都有结论后应置为已完成，实际 %d", final.Status)
	}
}
