// 本文件实现一次审批状态变化的入账：匹配单据 → 事务（条件更新状态 + 额度 + 重叠检测）→ 提交后告警与重算。
package approvalsync

import (
	"context"
	"fmt"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
)

// transition 是一种飞书状态对应的本地状态迁移。
type transition struct {
	// from 是条件更新要求的当前状态。
	from docenum.DocStatus
	// to 是迁移后的状态。
	to docenum.DocStatus
}

// transitions 是需要处理的飞书状态；不在表里的（PENDING、DELETED、未知值）一律忽略。
var transitions = map[InstanceStatus]transition{
	StatusApproved: {from: docenum.DocStatusPending, to: docenum.DocStatusApproved},
	StatusRejected: {from: docenum.DocStatusPending, to: docenum.DocStatusRejected},
	StatusCanceled: {from: docenum.DocStatusPending, to: docenum.DocStatusCanceled},
	StatusReverted: {from: docenum.DocStatusApproved, to: docenum.DocStatusReverted},
}

// pendingAlert 是事务内发现、提交后才发送的一条告警（事务回滚时不发）。
type pendingAlert struct {
	// kind 是告警种类。
	kind opsalert.Kind
	// detail 是告警正文。
	detail string
}

// Apply 处理一次审批实例状态变化。
func (s *serviceImpl) Apply(ctx context.Context, change StatusChange) (*Result, error) {
	move, ok := transitions[change.Status]
	if !ok {
		logger.Infof(ctx, "linapro-attend：忽略审批状态 %s（uuid=%s instance=%s）", change.Status, change.UUID, change.InstanceCode)
		return &Result{Ignored: true}, nil
	}
	doc, err := s.findDocument(ctx, change)
	if err != nil {
		return nil, err
	}
	result := &Result{DocNo: doc.DocNo, From: move.from, To: move.to}
	var alerts []pendingAlert
	err = dao.Document.Transaction(ctx, func(ctx context.Context, _ gdb.TX) error {
		changed, txErr := updateStatus(ctx, doc, change, move)
		if txErr != nil || !changed {
			return txErr
		}
		result.Changed = true
		alerts, txErr = s.applyLedger(ctx, doc, move.to)
		if txErr != nil {
			return txErr
		}
		if move.to == docenum.DocStatusApproved {
			overlap, overlapErr := overlapAlert(ctx, doc)
			if overlapErr != nil {
				return overlapErr
			}
			alerts = append(alerts, overlap...)
		}
		return nil
	})
	if err != nil {
		return nil, gerror.Wrapf(err, "审批结果入账失败（%s → %d）", doc.DocNo, move.to)
	}
	if !result.Changed {
		logger.Infof(ctx, "linapro-attend：审批事件重复或乱序，单据 %s 当前状态不是 %d，未做处理", doc.DocNo, move.from)
		return result, nil
	}
	for _, alert := range alerts {
		s.alert.Notify(ctx, alert.kind, alert.detail)
	}
	s.rejudge(ctx, doc)
	logger.Infof(ctx, "linapro-attend：审批结果已入账 单据=%s 状态 %d → %d", doc.DocNo, move.from, move.to)
	return result, nil
}

// findDocument 按 uuid → instance_code 的顺序匹配单据，并校验事件来源应用。
//
// uuid 就是本地单据号；单据号带时间与随机串、全局唯一，这里不带租户条件（事件里没有租户）。
func (s *serviceImpl) findDocument(ctx context.Context, change StatusChange) (*entity.Document, error) {
	var (
		cols = dao.Document.Columns()
		rows []*entity.Document
	)
	switch {
	case change.UUID != "":
		if err := dao.Document.Ctx(ctx).Where(cols.DocNo, change.UUID).Limit(2).Scan(&rows); err != nil {
			return nil, gerror.Wrap(err, "按 uuid 读取单据失败")
		}
	case change.InstanceCode != "":
		if err := dao.Document.Ctx(ctx).Where(cols.InstanceCode, change.InstanceCode).Limit(2).Scan(&rows); err != nil {
			return nil, gerror.Wrap(err, "按 instance_code 读取单据失败")
		}
	}
	if len(rows) == 0 {
		s.alert.Notify(ctx, opsalert.KindApprovalUnmatched,
			fmt.Sprintf("uuid=%s instance_code=%s status=%s app_id=%s", change.UUID, change.InstanceCode, change.Status, change.AppID))
		return nil, bizerr.NewCode(CodeDocumentUnmatched)
	}
	if len(rows) > 1 {
		return nil, bizerr.NewCode(CodeDocumentAmbiguous)
	}
	doc := rows[0]
	if doc.AppId != "" && change.AppID != "" && doc.AppId != change.AppID {
		logger.Warningf(ctx, "linapro-attend：审批事件来源应用 %s 与单据 %s 的提交应用 %s 不一致，拒绝入账",
			change.AppID, doc.DocNo, doc.AppId)
		return nil, bizerr.NewCode(CodeAppMismatch)
	}
	return doc, nil
}

// updateStatus 条件更新单据状态，返回是否命中（决策 19）；顺带回填尚未写入的 instance_code。
func updateStatus(ctx context.Context, doc *entity.Document, change StatusChange, move transition) (bool, error) {
	cols := dao.Document.Columns()
	data := &do.Document{Status: int(move.to)}
	if doc.InstanceCode == "" && change.InstanceCode != "" {
		data.InstanceCode = change.InstanceCode
	}
	res, err := dao.Document.Ctx(ctx).
		Data(data).
		Where(cols.Id, doc.Id).
		Where(cols.Status, int(move.from)).
		Update()
	if err != nil {
		return false, gerror.Wrapf(err, "更新单据状态失败（%s）", doc.DocNo)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, gerror.Wrapf(err, "读取单据状态更新结果失败（%s）", doc.DocNo)
	}
	return affected == 1, nil
}

// applyLedger 按单据类型与新状态处理额度，返回需要在提交后发送的告警。
func (s *serviceImpl) applyLedger(ctx context.Context, doc *entity.Document, to docenum.DocStatus) ([]pendingAlert, error) {
	switch docenum.DocType(doc.DocType) {
	case docenum.DocTypeLeave:
		return s.applyLeaveLedger(ctx, doc, to)
	case docenum.DocTypeOT:
		return s.applyOvertimeLedger(ctx, doc, to)
	default:
		// 弹性调休不扣任何额度（design D9）。
		return nil, nil
	}
}

// applyLeaveLedger 处理请假单的额度：通过扣减、拒绝 / 撤回释放、撤销退还。
func (s *serviceImpl) applyLeaveLedger(ctx context.Context, doc *entity.Document, to docenum.DocStatus) ([]pendingAlert, error) {
	switch to {
	case docenum.DocStatusApproved:
		result, err := s.ledger.Deduct(ctx, doc.TenantId, doc.DocNo)
		if err != nil || !result.Shortage {
			return nil, err
		}
		return []pendingAlert{{kind: opsalert.KindApprovalShortage, detail: fmt.Sprintf(
			"单据=%s 员工=%d 假期类型=%d 需要=%.2f 可用=%.2f；已照飞书结果置为已通过，未扣额度",
			doc.DocNo, doc.EmpId, doc.LeaveType, result.Amount, result.Available)}}, nil
	case docenum.DocStatusRejected, docenum.DocStatusCanceled:
		return nil, s.ledger.Release(ctx, doc.TenantId, doc.DocNo)
	case docenum.DocStatusReverted:
		return nil, s.ledger.Refund(ctx, doc.TenantId, doc.DocNo)
	default:
		return nil, nil
	}
}

// applyOvertimeLedger 处理加班单的调休额度：通过且补偿含调休时发放，撤销时作废（已用只告警）。
func (s *serviceImpl) applyOvertimeLedger(ctx context.Context, doc *entity.Document, to docenum.DocStatus) ([]pendingAlert, error) {
	switch to {
	case docenum.DocStatusApproved:
		if !docenum.OTComp(doc.OtComp).GrantsCompLeave() {
			return nil, nil
		}
		if doc.OtDate.IsZero() {
			return []pendingAlert{{kind: opsalert.KindCompGrantBelowMin, detail: fmt.Sprintf(
				"单据=%s 员工=%d 缺少加班日期，未发放调休额度", doc.DocNo, doc.EmpId)}}, nil
		}
		result, err := s.ledger.GrantFromOvertime(ctx, ledger.OvertimeGrantInput{
			TenantID: doc.TenantId, EmpID: doc.EmpId, DocNo: doc.DocNo, OTDate: doc.OtDate, Days: doc.DurationDays,
		})
		if err != nil || !result.BelowMin {
			return nil, err
		}
		return []pendingAlert{{kind: opsalert.KindCompGrantBelowMin, detail: fmt.Sprintf(
			"单据=%s 员工=%d 加班天数=%.2f 不足 %.1f 天，未发放调休额度", doc.DocNo, doc.EmpId, doc.DurationDays, ledger.MinCompGrantDays)}}, nil
	case docenum.DocStatusReverted:
		result, err := s.ledger.VoidOvertimeGrant(ctx, doc.TenantId, doc.DocNo)
		if err != nil || !result.Used {
			return nil, err
		}
		return []pendingAlert{{kind: opsalert.KindCompGrantUsed, detail: fmt.Sprintf(
			"单据=%s 员工=%d 已撤销，但它发放的调休额度已被使用，本地未处理额度", doc.DocNo, doc.EmpId)}}, nil
	default:
		return nil, nil
	}
}

// overlapAlert 检测刚通过的单据与同员工其他有效单据是否时间重叠；重叠只告警、不拦截（决策 12）。
//
// 走 (tenant_id, emp_id, start_time) 索引，一次 COUNT。
func overlapAlert(ctx context.Context, doc *entity.Document) ([]pendingAlert, error) {
	if doc.StartTime == nil || doc.EndTime == nil {
		return nil, nil
	}
	cols := dao.Document.Columns()
	count, err := dao.Document.Ctx(ctx).
		Where(cols.TenantId, doc.TenantId).
		Where(cols.EmpId, doc.EmpId).
		WhereNot(cols.Id, doc.Id).
		WhereIn(cols.Status, docenum.EffectiveDocStatuses).
		WhereLT(cols.StartTime, *doc.EndTime).
		WhereGT(cols.EndTime, *doc.StartTime).
		Count()
	if err != nil {
		return nil, gerror.Wrapf(err, "检测单据时间重叠失败（%s）", doc.DocNo)
	}
	if count == 0 {
		return nil, nil
	}
	return []pendingAlert{{kind: opsalert.KindApprovalOverlap, detail: fmt.Sprintf(
		"单据=%s 员工=%d 与 %d 张有效单据时间重叠；已照飞书结果入账，判定取开始最早的一张", doc.DocNo, doc.EmpId, count)}}, nil
}

// rejudge 请假 / 弹性调休单据状态变化后，重算 [开始日期 − 1, 结束日期] 的每日记录（决策 5~7）。
//
// 重算失败只告警：单据状态已提交，返回错误让飞书重推只会命中 0 行，无法补救；后续打卡与每日对账会再算。
func (s *serviceImpl) rejudge(ctx context.Context, doc *entity.Document) {
	if !docenum.DocType(doc.DocType).CoversJudgement() || doc.StartTime == nil || doc.EndTime == nil {
		return
	}
	from := doc.StartTime.In(time.Local).AddDate(0, 0, -1)
	if _, err := s.daily.Rejudge(ctx, doc.TenantId, doc.EmpId, from, doc.EndTime.In(time.Local)); err != nil {
		s.alert.Notify(ctx, opsalert.KindRejudgeFailed, fmt.Sprintf("单据=%s 员工=%d：%v", doc.DocNo, doc.EmpId, err))
	}
}
