// 本文件实现加班单对调休额度的影响：通过发放、撤销作废（design D19，决策 26、30）。
package ledger

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// GrantFromOvertime 加班通过后发放一笔调休额度。
//
// 插入走 ON CONFLICT DO NOTHING：部分唯一索引 (tenant_id, source_doc_no) 保证同一加班单只有一笔，
// 重复调用时影响行数为 0，返回 Granted=false。
func (s *serviceImpl) GrantFromOvertime(ctx context.Context, in OvertimeGrantInput) (*GrantResult, error) {
	if !enough(in.Days, MinCompGrantDays) {
		return &GrantResult{BelowMin: true}, nil
	}
	validFrom, expireAt := compGrantPeriod(in.OTDate)
	res, err := dao.CompGrant.Ctx(ctx).Data(&do.CompGrant{
		TenantId:         in.TenantID,
		EmpId:            in.EmpID,
		SourceDocNo:      in.DocNo,
		Days:             in.Days,
		UsedDays:         0,
		ValidFrom:        validFrom,
		ExpireAt:         expireAt,
		OriginalExpireAt: expireAt,
		Status:           int(docenum.CompGrantNormal),
		Remark:           "加班单 " + in.DocNo + " 审批通过自动发放",
	}).InsertIgnore()
	if err != nil {
		return nil, gerror.Wrapf(err, "发放调休额度失败（%s）", in.DocNo)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, gerror.Wrapf(err, "读取调休额度发放结果失败（%s）", in.DocNo)
	}
	return &GrantResult{Granted: affected == 1, ExpireAt: expireAt}, nil
}

// VoidOvertimeGrant 加班单被撤销时作废它发放的调休额度；已被使用或正被预占时不作废。
func (s *serviceImpl) VoidOvertimeGrant(ctx context.Context, tenantID int, docNo string) (*VoidResult, error) {
	var (
		cols  = dao.CompGrant.Columns()
		grant *entity.CompGrant
	)
	if err := dao.CompGrant.Ctx(ctx).
		Where(cols.TenantId, tenantID).
		Where(cols.SourceDocNo, docNo).
		LockUpdate().
		Scan(&grant); err != nil {
		return nil, gerror.Wrapf(err, "读取加班单发放的调休额度失败（%s）", docNo)
	}
	if grant == nil {
		return &VoidResult{}, nil
	}
	result := &VoidResult{Found: true}
	if grant.Status != int(docenum.CompGrantNormal) {
		return result, nil
	}
	reserved, err := reservedSum(ctx, grant.Id, docenum.LeaveComp, "")
	if err != nil {
		return nil, err
	}
	// 「已被使用」包含正被审批中的调休请假预占：此时作废会让那张请假单通过时扣不到额度。
	if cents(grant.UsedDays) > 0 || cents(reserved) > 0 {
		result.Used = true
		return result, nil
	}
	if _, err = dao.CompGrant.Ctx(ctx).
		Data(&do.CompGrant{Status: int(docenum.CompGrantVoided)}).
		Where(cols.Id, grant.Id).
		Where(cols.Status, int(docenum.CompGrantNormal)).
		Update(); err != nil {
		return nil, gerror.Wrapf(err, "作废调休额度失败（%s）", docNo)
	}
	result.Voided = true
	return result, nil
}
