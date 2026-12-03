// 本文件实现审批结果对额度的影响：通过扣减、拒绝 / 撤回释放、撤销退还（design D18 / D19，决策 19、23、30）。
//
// 三个方法都在调用方事务内执行，且只在单据状态条件更新命中 1 行后才被调用，所以同一单据的同一种结果
// 只会进来一次（重复事件在单据状态那一步就被挡掉）。额度行读取都带行锁。
package ledger

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// sourceRow 是扣减行指向的额度行，统一年假 / 病假台账与调休额度两种来源。
type sourceRow struct {
	// total 是已发放（台账含人工调整）。
	total float64
	// used 是已用。
	used float64
	// usable 为 false 表示额度行已不存在或已作废。
	usable bool
}

// Deduct 审批通过：预占改已扣并累加已用；额度不足时删预占、返回 Shortage。
func (s *serviceImpl) Deduct(ctx context.Context, tenantID int, docNo string) (*DeductResult, error) {
	deduction, err := loadDeduction(ctx, tenantID, docNo)
	if err != nil || deduction == nil {
		return &DeductResult{}, err
	}
	result := &DeductResult{Amount: deduction.Amount}
	if deduction.Status != int(docenum.DeductionReserved) {
		// 理论上不可达：单据状态条件更新已挡住重复通过。保守地视为已处理。
		return result, nil
	}
	leaveType := docenum.LeaveType(deduction.LeaveType)
	source, err := lockSource(ctx, leaveType, deduction.SourceId)
	if err != nil {
		return nil, err
	}
	others, err := reservedSum(ctx, deduction.SourceId, leaveType, docNo)
	if err != nil {
		return nil, err
	}
	result.Available = remaining(source.total, source.used, others)
	if !source.usable || !enough(result.Available, deduction.Amount) {
		// 照飞书结果通过，但不扣额度；预占行删掉，免得一直占着额度（决策 23）。
		if err = deleteDeduction(ctx, deduction.Id); err != nil {
			return nil, err
		}
		result.Shortage = true
		logger.Warningf(ctx, "linapro-attend：审批通过时额度不足，未扣减 单据=%s 额度行=%d 可用=%.2f 需要=%.2f",
			docNo, deduction.SourceId, result.Available, deduction.Amount)
		return result, nil
	}
	if _, err = dao.LeaveDeduction.Ctx(ctx).
		Data(&do.LeaveDeduction{Status: int(docenum.DeductionDeducted)}).
		Where(dao.LeaveDeduction.Columns().Id, deduction.Id).
		Update(); err != nil {
		return nil, gerror.Wrapf(err, "更新扣减状态失败（%s）", docNo)
	}
	if err = adjustUsed(ctx, leaveType, deduction.SourceId, deduction.Amount); err != nil {
		return nil, err
	}
	result.Deducted = true
	return result, nil
}

// Release 审批拒绝或撤回：删除预占行。
func (s *serviceImpl) Release(ctx context.Context, tenantID int, docNo string) error {
	cols := dao.LeaveDeduction.Columns()
	if _, err := dao.LeaveDeduction.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		Where(cols.DocNo, docNo).
		Where(cols.Status, int(docenum.DeductionReserved)).
		Delete(); err != nil {
		return gerror.Wrapf(err, "释放请假预占失败（%s）", docNo)
	}
	return nil
}

// Refund 已通过单据被撤销：已扣的数量从额度行已用里减回，再删除扣减行。
func (s *serviceImpl) Refund(ctx context.Context, tenantID int, docNo string) error {
	deduction, err := loadDeduction(ctx, tenantID, docNo)
	if err != nil || deduction == nil {
		return err
	}
	if deduction.Status == int(docenum.DeductionDeducted) {
		leaveType := docenum.LeaveType(deduction.LeaveType)
		if _, err = lockSource(ctx, leaveType, deduction.SourceId); err != nil {
			return err
		}
		if err = adjustUsed(ctx, leaveType, deduction.SourceId, -deduction.Amount); err != nil {
			return err
		}
	}
	return deleteDeduction(ctx, deduction.Id)
}

// loadDeduction 读取某张单据的扣减行；没有时返回 nil。
func loadDeduction(ctx context.Context, tenantID int, docNo string) (*entity.LeaveDeduction, error) {
	var (
		cols = dao.LeaveDeduction.Columns()
		row  *entity.LeaveDeduction
	)
	if err := dao.LeaveDeduction.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		Where(cols.DocNo, docNo).
		LockUpdate().
		Scan(&row); err != nil {
		return nil, gerror.Wrapf(err, "读取请假扣减失败（%s）", docNo)
	}
	return row, nil
}

// lockSource 带行锁读取扣减行指向的额度行。
func lockSource(ctx context.Context, leaveType docenum.LeaveType, sourceID int64) (sourceRow, error) {
	if leaveType.Ledger() == docenum.LedgerCompGrant {
		var grant *entity.CompGrant
		if err := dao.CompGrant.Ctx(ctx).
			Where(dao.CompGrant.Columns().Id, sourceID).
			LockUpdate().
			Scan(&grant); err != nil {
			return sourceRow{}, gerror.Wrap(err, "读取调休额度失败")
		}
		if grant == nil {
			return sourceRow{}, nil
		}
		return sourceRow{
			total:  grant.Days,
			used:   grant.UsedDays,
			usable: grant.Status == int(docenum.CompGrantNormal),
		}, nil
	}
	var balance *entity.LeaveBalance
	if err := dao.LeaveBalance.Ctx(ctx).
		Where(dao.LeaveBalance.Columns().Id, sourceID).
		LockUpdate().
		Scan(&balance); err != nil {
		return sourceRow{}, gerror.Wrap(err, "读取假期台账失败")
	}
	if balance == nil {
		return sourceRow{}, nil
	}
	return sourceRow{total: balance.Granted + balance.Adjust, used: balance.Used, usable: true}, nil
}

// adjustUsed 把 delta 原子地加到额度行的已用上（delta 为负即退还）。
//
// 用 Increment 生成 `used = used + ?`，不在应用层读改写，避免并发下丢更新。
func adjustUsed(ctx context.Context, leaveType docenum.LeaveType, sourceID int64, delta float64) error {
	var err error
	if leaveType.Ledger() == docenum.LedgerCompGrant {
		cols := dao.CompGrant.Columns()
		_, err = dao.CompGrant.Ctx(ctx).Where(cols.Id, sourceID).Increment(cols.UsedDays, delta)
	} else {
		cols := dao.LeaveBalance.Columns()
		_, err = dao.LeaveBalance.Ctx(ctx).Where(cols.Id, sourceID).Increment(cols.Used, delta)
	}
	if err != nil {
		return gerror.Wrapf(err, "更新额度已用失败（额度行 %d）", sourceID)
	}
	return nil
}

// deleteDeduction 删除一条扣减行（扣减表没有 deleted_at，是硬删除）。
func deleteDeduction(ctx context.Context, id int64) error {
	if _, err := dao.LeaveDeduction.Ctx(ctx).Where(dao.LeaveDeduction.Columns().Id, id).Delete(); err != nil {
		return gerror.Wrapf(err, "删除请假扣减失败（%d）", id)
	}
	return nil
}
