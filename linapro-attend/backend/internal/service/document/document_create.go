// 本文件实现单据写入：校验 → 抢员工锁 → 事务（重叠校验 + 插入 + 预占）→ 提交 → 释放锁（design D17，决策 10、11）。
package document

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
)

// docNoPrefixes 是各类单据号的前缀，便于人工排查时一眼区分。
var docNoPrefixes = map[docenum.DocType]string{
	docenum.DocTypeLeave:    "LV",
	docenum.DocTypeOT:       "OT",
	docenum.DocTypeFlexRest: "FR",
}

// docNoTimeLayout 是单据号中的时间段格式。
const docNoTimeLayout = "20060102150405"

// Create 校验并写入一张审批中的单据。
func (s *serviceImpl) Create(ctx context.Context, in CreateInput) (*entity.Document, error) {
	statutory, err := s.statutoryHoliday(ctx, in)
	if err != nil {
		return nil, err
	}
	if in, err = validate(in, statutory); err != nil {
		return nil, err
	}
	docNo, err := s.newDocNo(in.DocType)
	if err != nil {
		return nil, err
	}
	var created *entity.Document
	err = s.lock.Do(ctx, in.TenantID, in.EmpID, func(ctx context.Context) error {
		return dao.Document.Transaction(ctx, func(ctx context.Context, _ gdb.TX) error {
			if overlapErr := s.checkOverlap(ctx, in); overlapErr != nil {
				return overlapErr
			}
			if s.afterOverlapCheck != nil {
				s.afterOverlapCheck()
			}
			row, insertErr := insertDocument(ctx, in, docNo)
			if insertErr != nil {
				return insertErr
			}
			if in.DocType == docenum.DocTypeLeave {
				if reserveErr := s.ledger.Reserve(ctx, ledger.ReserveInput{
					TenantID: in.TenantID, EmpID: in.EmpID, DocNo: docNo, LeaveType: in.LeaveType,
					StartDate: in.StartTime, Amount: leaveAmount(in), CompGrantID: in.CompGrantID,
				}); reserveErr != nil {
					return reserveErr
				}
			}
			created = row
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// statutoryHoliday 查询加班日是否为法定节假日（只对加班单查，一次查询）。
func (s *serviceImpl) statutoryHoliday(ctx context.Context, in CreateInput) (bool, error) {
	if in.DocType != docenum.DocTypeOT || in.OTDate.IsZero() || in.TenantID <= 0 {
		return false, nil
	}
	cols := dao.Holiday.Columns()
	count, err := dao.Holiday.Ctx(ctx).
		Where(cols.TenantId, in.TenantID).
		Where(cols.WorkDate, in.OTDate.Format("2006-01-02")).
		Where(cols.IsStatutoryHoliday, 1).
		Count()
	if err != nil {
		return false, gerror.Wrap(err, "读取节假日日历失败")
	}
	return count > 0, nil
}

// checkOverlap 校验与同员工的有效单据（审批中 + 已通过）时间不重叠（决策 11）；已拒绝、已撤回、已撤销不算。
//
// 走 (tenant_id, emp_id, start_time) 索引，一次 COUNT。在员工锁与事务内执行，读到的是已提交的最新数据。
func (s *serviceImpl) checkOverlap(ctx context.Context, in CreateInput) error {
	cols := dao.Document.Columns()
	count, err := dao.Document.Ctx(ctx).
		Where(cols.TenantId, in.TenantID).
		Where(cols.EmpId, in.EmpID).
		WhereIn(cols.Status, docenum.EffectiveDocStatuses).
		WhereLT(cols.StartTime, in.EndTime).
		WhereGT(cols.EndTime, in.StartTime).
		Count()
	if err != nil {
		return gerror.Wrap(err, "校验单据时间重叠失败")
	}
	if count > 0 {
		return bizerr.NewCode(CodeOverlap)
	}
	return nil
}

// insertDocument 插入一张审批中的单据并返回写入内容。
func insertDocument(ctx context.Context, in CreateInput, docNo string) (*entity.Document, error) {
	data := &do.Document{
		TenantId:      in.TenantID,
		DocNo:         docNo,
		DocType:       int(in.DocType),
		EmpId:         in.EmpID,
		EmployeeNo:    in.EmployeeNo,
		EmployeeName:  in.EmployeeName,
		Position:      in.Position,
		Status:        int(docenum.DocStatusPending),
		LeaveType:     int(in.LeaveType),
		StartTime:     &in.StartTime,
		EndTime:       &in.EndTime,
		DurationDays:  in.DurationDays,
		DurationHours: in.DurationHours,
		OtHours:       in.OTHours,
		OtComp:        int(in.OTComp),
		Reason:        in.Reason,
		Attachments:   in.Attachments,
		AppId:         in.AppID,
	}
	if !in.OTDate.IsZero() {
		data.OtDate = in.OTDate.Format("2006-01-02")
	}
	id, err := dao.Document.Ctx(ctx).Data(data).InsertAndGetId()
	if err != nil {
		return nil, gerror.Wrapf(err, "写入单据失败（%s）", docNo)
	}
	var row *entity.Document
	if err = dao.Document.Ctx(ctx).Where(dao.Document.Columns().Id, id).Scan(&row); err != nil || row == nil {
		return nil, gerror.Wrapf(err, "读取刚写入的单据失败（%s）", docNo)
	}
	return row, nil
}

// leaveAmount 返回请假单要预占的数量：按小时的假期取小时，其余取天。
func leaveAmount(in CreateInput) float64 {
	if in.LeaveType.Unit() == docenum.UnitHour {
		return in.DurationHours
	}
	return in.DurationDays
}

// newDocNo 生成全局唯一的单据号：类型前缀 + 秒级时间 + 8 位随机十六进制。
//
// 单据号同时作为飞书审批的 uuid（决策 17），审批事件按它不带租户回查单据，所以必须全局唯一而不只是租户内唯一。
func (s *serviceImpl) newDocNo(docType docenum.DocType) (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", gerror.Wrap(err, "生成单据号失败")
	}
	return docNoPrefixes[docType] + s.now().Format(docNoTimeLayout) + hex.EncodeToString(buf[:]), nil
}
