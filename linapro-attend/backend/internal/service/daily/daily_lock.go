// 本文件是所有写每日记录入口共用的行锁入口（design D22「行锁」，任务 8.4g）：
// 事务内按 id 升序 SELECT ... FOR UPDATE 锁住目标行、读回最新行，再交给调用方计算并写回。
//
// 为什么必须加锁：各入口都是「读 → 算 → 写」，同时处理同一行时会互相覆盖。典型事故是归属 worker
// 用旧快照算出的判定覆盖掉排班刷新刚写入的新快照与新判定，结果是「快照是新的、判定是按旧班次算的」，
// 而这一行已经置为已完成，后面没有任务再改它。加锁后，后提交方读到的就是先提交方写下的行。
//
// 约束：
//   - 飞书调用与按 record_id 幂等的流水补写都在进入事务之前完成，锁只覆盖判定与写回；
//   - 加锁顺序固定按 id 升序，两个事务不会互相等锁；
//   - 等锁超时固定 5 秒，超时与任何写失败都让整个事务回滚，由调用方按各入口的失败规则处理：
//     worker 推迟标记、窗口关闭结算保留下轮、排班刷新等下一轮、每日对账与手动重拉告警；
//   - 新增写每日记录的入口（每日对账、手动重拉等）直接调 mutateDailyRows，不要自己拼事务与查锁。
package daily

import (
	"context"
	"strings"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// lockTimeout 是事务内等待行锁的上限（design D22「行锁」）。
//
// 5 秒的依据：锁只覆盖一段纯数据库操作，正常持锁在毫秒级；等满 5 秒说明对端事务异常拖长，
// 继续等下去只会拖住整轮任务，不如放弃让下一轮（多数入口是定时任务）重来。
const lockTimeout = "5s"

// mutateDailyRows 在一个事务里锁定 keys 对应的每日记录，把加锁后读到的最新行交给 apply 计算并写回。
//
// 这是「按 id 排序加锁 + 读最新行」的唯一入口：apply 必须依据 latest 里的行重算，不得使用事务外
// 预读到的旧值；apply 内的数据库操作必须用传入的 ctx，才会落在同一个事务里。
// 返回错误表示事务已回滚，没有任何行被写入。
func (s *serviceImpl) mutateDailyRows(
	ctx context.Context, keys []dailyKey, apply func(ctx context.Context, latest map[dailyKey]*entity.Daily) error,
) error {
	return s.store.Transaction(ctx, func(txCtx context.Context) error {
		latest, err := s.store.LockDailies(txCtx, keys)
		if err != nil {
			return err
		}
		return apply(txCtx, latest)
	})
}

// Transaction 在一个事务里执行 fn；进入事务先设等锁超时，fn 内的读写经 ctx 落到同一事务。
//
// 用 SET LOCAL 而不是全局参数：只影响当前事务，提交或回滚后自动失效。
func (dailyStoreDAO) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	err := dao.Daily.Transaction(ctx, func(ctx context.Context, _ gdb.TX) error {
		if _, execErr := dao.Daily.DB().Exec(ctx, lockTimeoutStatement()); execErr != nil {
			return gerror.Wrap(execErr, "设置每日考勤记录事务的等锁超时失败")
		}
		return fn(ctx)
	})
	if err != nil && isLockTimeout(err) {
		return gerror.Wrapf(err, "等待每日考勤记录行锁超过 %s，本次放弃", lockTimeout)
	}
	return err
}

// LockDailies 按 id 升序锁定给定唯一键对应的每日记录，返回加锁后读到的最新行。
//
// 三个 IN 条件是 (tenant_id, emp_id, work_date) 的超集（与 LoadDailies 一致，批内有界），
// 调用方按精确键取，多锁到的相邻组合不会被写。没有匹配的行不报错，返回空映射。
func (dailyStoreDAO) LockDailies(ctx context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error) {
	latest := make(map[dailyKey]*entity.Daily, len(keys))
	if len(keys) == 0 {
		return latest, nil
	}
	var (
		tenantIDs = make([]int, 0, len(keys))
		empIDs    = make([]int64, 0, len(keys))
		dates     = make([]string, 0, len(keys))
	)
	for _, key := range keys {
		tenantIDs = append(tenantIDs, key.tenantID)
		empIDs = append(empIDs, key.empID)
		dates = append(dates, key.workDate)
	}
	var (
		cols = dao.Daily.Columns()
		rows []*entity.Daily
	)
	if err := dao.Daily.Ctx(ctx).
		WhereIn(cols.TenantId, dedupeInts(tenantIDs)).
		WhereIn(cols.EmpId, dedupeInt64s(empIDs)).
		WhereIn(cols.WorkDate, dedupeStrings(dates)).
		OrderAsc(cols.Id).
		LockUpdate().
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "加锁读取每日考勤记录失败")
	}
	for _, row := range rows {
		latest[dailyKey{
			tenantID: row.TenantId,
			empID:    row.EmpId,
			workDate: row.WorkDate.Format(dateLayout),
		}] = row
	}
	return latest, nil
}

// lockTimeoutStatement 返回设置当前事务等锁超时的语句。
func lockTimeoutStatement() string {
	return "SET LOCAL lock_timeout = '" + lockTimeout + "'"
}

// isLockTimeout 识别 PostgreSQL 因等锁超时取消语句的错误（SQLSTATE 55P03）。
//
// 匹配整条错误链的文本：上层每包一层，gerror.Current 只剩最外层文案，数据库原始报文就看不到了。
func isLockTimeout(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "lock timeout") || strings.Contains(text, "55p03")
}
