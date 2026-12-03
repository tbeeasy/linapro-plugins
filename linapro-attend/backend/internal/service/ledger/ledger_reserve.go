// 本文件实现提交请假单时的额度预占（design D19，决策 22、28）。
//
// 一次预占固定 3 次数据库交互：读额度行（带行锁）1 次、汇总该额度行的预占 1 次、插入预占行 1 次。
// 调用方（单据写入）已经持有员工锁并在事务内，本方法不再开事务。
package ledger

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// dateLayout 是 DATE 列的比较格式。
const dateLayout = "2006-01-02"

// Reserve 校验额度并插入一条预占扣减。
func (s *serviceImpl) Reserve(ctx context.Context, in ReserveInput) error {
	var (
		sourceID  int64
		available float64
		err       error
	)
	switch in.LeaveType.Ledger() {
	case docenum.LedgerBalance:
		sourceID, available, err = s.balanceForReserve(ctx, in)
	case docenum.LedgerCompGrant:
		sourceID, available, err = s.compGrantForReserve(ctx, in)
	default:
		// 事假 / 婚假 / 陪产假不扣余额。
		return nil
	}
	if err != nil {
		return err
	}
	if !enough(available, in.Amount) {
		logger.Infof(ctx, "linapro-attend：额度不足，拒绝预占 单据=%s 类型=%d 额度行=%d 可用=%.2f 需要=%.2f",
			in.DocNo, in.LeaveType, sourceID, available, in.Amount)
		return bizerr.NewCode(CodeBalanceInsufficient)
	}
	if _, err = dao.LeaveDeduction.Ctx(ctx).Data(&do.LeaveDeduction{
		TenantId:  in.TenantID,
		DocNo:     in.DocNo,
		LeaveType: int(in.LeaveType),
		SourceId:  sourceID,
		Amount:    in.Amount,
		Status:    int(docenum.DeductionReserved),
	}).Insert(); err != nil {
		return gerror.Wrapf(err, "写入请假预占失败（%s）", in.DocNo)
	}
	return nil
}

// balanceForReserve 取覆盖请假开始日的年假 / 病假台账行，返回行 id 与扣掉预占后的可用数量。
func (s *serviceImpl) balanceForReserve(ctx context.Context, in ReserveInput) (int64, float64, error) {
	var (
		cols = dao.LeaveBalance.Columns()
		day  = dateOf(in.StartDate).Format(dateLayout)
		row  *entity.LeaveBalance
	)
	if err := dao.LeaveBalance.Ctx(ctx).
		Where(cols.TenantId, in.TenantID).
		Where(cols.EmpId, in.EmpID).
		Where(cols.LeaveType, int(in.LeaveType)).
		WhereLTE(cols.ValidFrom, day).
		WhereGTE(cols.ValidTo, day).
		LockUpdate().
		Scan(&row); err != nil {
		return 0, 0, gerror.Wrap(err, "读取假期台账失败")
	}
	if row == nil {
		return 0, 0, bizerr.NewCode(CodeBalanceNotFound)
	}
	reserved, err := reservedSum(ctx, row.Id, in.LeaveType, "")
	if err != nil {
		return 0, 0, err
	}
	return row.Id, remaining(row.Granted+row.Adjust, row.Used, reserved), nil
}

// compGrantForReserve 校验员工选择的调休额度（决策 28），返回额度 id 与扣掉预占后的可用数量。
//
// 不属于本人、已作废、不存在一律按「不存在」返回，避免员工用额度 id 探测别人的额度。
func (s *serviceImpl) compGrantForReserve(ctx context.Context, in ReserveInput) (int64, float64, error) {
	if in.CompGrantID <= 0 {
		return 0, 0, bizerr.NewCode(CodeCompGrantRequired)
	}
	var (
		cols  = dao.CompGrant.Columns()
		grant *entity.CompGrant
	)
	if err := dao.CompGrant.Ctx(ctx).
		Where(cols.Id, in.CompGrantID).
		Where(cols.TenantId, in.TenantID).
		Where(cols.EmpId, in.EmpID).
		Where(cols.Status, int(docenum.CompGrantNormal)).
		LockUpdate().
		Scan(&grant); err != nil {
		return 0, 0, gerror.Wrap(err, "读取调休额度失败")
	}
	if grant == nil {
		return 0, 0, bizerr.NewCode(CodeCompGrantNotFound)
	}
	if dateOf(in.StartDate).After(dateOf(grant.ExpireAt)) {
		return 0, 0, bizerr.NewCode(CodeCompGrantExpired)
	}
	reserved, err := reservedSum(ctx, grant.Id, docenum.LeaveComp, "")
	if err != nil {
		return 0, 0, err
	}
	return grant.Id, remaining(grant.Days, grant.UsedDays, reserved), nil
}

// reservedSum 汇总某个额度行上状态为预占的扣减数量；excludeDocNo 非空时排除该单据自己的预占。
//
// 走 (source_id, leave_type, status) 索引；leave_type 一并过滤，因为年假 / 病假与调休的 source_id
// 分别指向两张表，id 可能撞号。
func reservedSum(ctx context.Context, sourceID int64, leaveType docenum.LeaveType, excludeDocNo string) (float64, error) {
	cols := dao.LeaveDeduction.Columns()
	model := dao.LeaveDeduction.Ctx(ctx).
		Where(cols.SourceId, sourceID).
		Where(cols.LeaveType, int(leaveType)).
		Where(cols.Status, int(docenum.DeductionReserved))
	if excludeDocNo != "" {
		model = model.WhereNot(cols.DocNo, excludeDocNo)
	}
	sum, err := model.Sum(cols.Amount)
	if err != nil {
		return 0, gerror.Wrap(err, "汇总额度预占失败")
	}
	return sum, nil
}
