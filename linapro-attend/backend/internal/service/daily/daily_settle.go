// 本文件实现窗口关闭结算（任务 5.8）：每 30 分钟把「下班打卡窗口已关闭、仍待处理」的记录，
// 先重拉这批人的排班与打卡归属，再把没打卡的一端结算为缺卡。窗口关闭后通常没有新打卡事件触发
// 重算，记录会一直停在待处理，需要这个任务补一个触发源。
//
// 口径（2026-11-26 用户确认，design D22「窗口关闭结算的口径」）：
//   - 扫描条件：处理状态为待处理、下班打卡窗口已关闭（`checkout_window_end < now`），每条记录按自己的
//     班次快照到点结算；钉钉与飞书都在窗口关闭时才结算当天考勤，所以不另给宽限；
//     不看有没有下班卡：已有下班卡、上班端仍未判定的记录同样要结算；
//   - 结算前重拉（daily_settle_repull.go）：先查排班与 `user_tasks`，用「刷新排班快照」与「刷新归属」
//     把最新的班次快照与打卡归属写进记录，避免「先记缺卡再改回来」。重拉发现班次变了、新的下班窗口
//     还没关时，该记录保持待处理，等新窗口关闭再结算（下面加锁后的二次判断天然做到了这一点）；
//   - 只给判定状态为 0（未判定）的一端补缺卡，已有结论的一端（含被请假 / 弹性调休覆盖后按新基准
//     判出的结论）与覆盖类型、单据号一律保持原样（2026-11-24 用户确认）；
//   - 一轮固定 1 次扫描 + （按人分批的飞书查询与两次重拉写回）+ 1 个事务（加锁读取候选的最新行）
//   - 1 次批量更新；加锁后按最新行再判断一次，扫描后已被写完或窗口被改到未关的行本轮不结算；
//   - 结算后记录置为已完成；「已完成」不冻结结果，补卡等后续打卡都会让归属 worker 整行重算并覆盖。
package daily

import (
	"context"
	"time"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// settleLimit 是单轮最多处理的记录数，保证一次任务的工作量有界；
// 积压时剩余的记录仍是待处理状态，下一轮继续处理。
const settleLimit = 500

// SettleUndecided 把下班窗口已关闭、仍待处理的记录中未判定的一端结算为缺卡。
//
// 顺序固定：扫描候选（事务外）→ 重拉排班与打卡归属（事务外，内部按每批 ≤50 人调飞书）→
// 加锁读回最新行 → 二次判断 → 批量补缺卡并置已完成。重拉遇到飞书限流的那几批本轮不结算，
// 保持待处理留给下一轮；其他失败只告警、照常结算（design D22「窗口关闭结算的口径」第 5 条）。
func (s *serviceImpl) SettleUndecided(ctx context.Context) (*SettleResult, error) {
	now := s.now()
	candidates, err := s.store.ListSettleCandidates(ctx, now, settleLimit)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：读取窗口关闭结算候选失败：%v", err)
		return nil, err
	}
	result := &SettleResult{Scanned: len(candidates)}
	if len(candidates) == 0 {
		return result, nil
	}

	// 重拉：飞书调用全部在行锁事务之外先做完，任何失败都只影响对应批次（见 daily_settle_repull.go）。
	repull := s.repullForSettle(ctx, candidates)
	result.Requeried = repull.requeried

	var (
		keys = make([]dailyKey, 0, len(candidates))
		// deferKeys 记录本轮因飞书瞬时故障没能重拉的记录，既不重拉也不结算。
		deferKeys = make(map[dailyKey]struct{}, len(candidates))
		marked    int64
	)
	for _, row := range candidates {
		key := dailyKey{
			tenantID: row.TenantId,
			empID:    row.EmpId,
			workDate: row.WorkDate.Format(dateLayout),
		}
		if repull.isDeferred(key) {
			deferKeys[key] = struct{}{}
			continue
		}
		keys = append(keys, key)
	}
	result.Deferred = len(deferKeys)
	if len(keys) == 0 {
		logger.Warningf(ctx, "linapro-attend：窗口关闭结算本轮全部因飞书限流留到下一轮，共 %d 条", result.Deferred)
		return result, nil
	}

	err = s.mutateDailyRows(ctx, keys, func(txCtx context.Context, latest map[dailyKey]*entity.Daily) error {
		ids := make([]int64, 0, len(candidates))
		for _, candidate := range candidates {
			key := dailyKey{
				tenantID: candidate.TenantId,
				empID:    candidate.EmpId,
				workDate: candidate.WorkDate.Format(dateLayout),
			}
			if _, deferred := deferKeys[key]; deferred {
				continue
			}
			row := latest[key]
			// 只结算加锁后仍「待处理且下班窗口已关闭」的行：重拉可能已把它判完（已完成），也可能把
			// 班次换成了新的、新的下班窗口还没关，这类行保持原样等下一轮。
			if row == nil || row.Status != int(processPending) {
				continue
			}
			if row.CheckoutWindowEnd == nil || !row.CheckoutWindowEnd.Before(now) {
				continue
			}
			ids = append(ids, row.Id)
		}
		if len(ids) == 0 {
			return nil
		}
		if markErr := s.store.MarkSettled(txCtx, ids, now); markErr != nil {
			return markErr
		}
		marked = int64(len(ids))
		return nil
	})
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：窗口关闭结算失败，本轮保持待处理、下一轮重试：%v", err)
		return nil, err
	}
	result.Marked = marked
	logger.Infof(ctx, "linapro-attend：窗口关闭结算完成，下班窗口早于 %s 的记录 扫描=%d 重拉=%d 留待下一轮=%d 结算=%d",
		now.Format(time.DateTime), result.Scanned, result.Requeried, result.Deferred, result.Marked)
	return result, nil
}
