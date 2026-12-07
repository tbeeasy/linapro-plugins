// 本文件实现审批后的批量重算 Rejudge（任务 6.3，design D18，2026-11-24 决策 5~7）。
//
// 与归属写入（Write）的区别：Write 的输入是飞书 user_tasks 与打卡流水，Rejudge 的输入是已有每日记录本身——
// 班次快照、打卡时间、阈值都已落在记录的快照列里，所以重算不需要再读流水、班次镜像，也不调飞书。
// 两者共用同一段判定 judgeRow（晚走晚到 → 单据覆盖 → 上下班判定），保证口径一致。
//
// 固定 4 次数据库交互：加锁读取区间 1 次（按 id 升序 FOR UPDATE，读回最新行）、范围前一天记录 1 次
// （晚走晚到要读前一天的实际下班时间，范围首日的前一天不在范围内，必须单独读）、单据 1 次、upsert 1 次。
// 全部在同一个事务里完成，加锁后按最新行重算（design D22「行锁」）。
package daily

import (
	"context"
	"time"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// Rejudge 重算一名员工在 [from, to] 内已有的每日记录。
//
// 全部数据库操作在一个事务里完成：先按 id 升序锁住区间内的每日记录并读回最新行，再按最新行重算、
// 整行写回（design D22「行锁」）。审批结果刚入账时可能正有归属 worker 或排班刷新在写同一天，
// 加锁保证本函数不会用旧行覆盖对方刚提交的结果，也不会用旧快照算出的判定覆盖新快照。
//
// 固定 4 次数据库交互，与日期数无关：加锁读取区间 1 次、读范围前一天记录 1 次（晚走晚到要用）、
// 读单据 1 次、整行覆盖 upsert 1 次（没有可重算的行时不写）。
func (s *serviceImpl) Rejudge(
	ctx context.Context, tenantID int, empID int64, from, to time.Time,
) (*RejudgeResult, error) {
	var (
		result   = &RejudgeResult{}
		fromDate = dayStart(from)
		toDate   = dayStart(to)
	)
	if fromDate.After(toDate) {
		return result, nil
	}
	// 区间按考勤日逐日铺开（≤31 天），加锁时只返回真实存在的行，不需要另查一次区间。
	keys := make([]dailyKey, 0, int(toDate.Sub(fromDate).Hours()/24)+1)
	for day := fromDate; !day.After(toDate); day = day.AddDate(0, 0, 1) {
		keys = append(keys, dailyKey{tenantID: tenantID, empID: empID, workDate: day.Format(dateLayout)})
	}
	previousKey := dailyKey{tenantID: tenantID, empID: empID, workDate: fromDate.AddDate(0, 0, -1).Format(dateLayout)}
	err := s.mutateDailyRows(ctx, keys, func(txCtx context.Context, latest map[dailyKey]*entity.Daily) error {
		rows := make([]*entity.Daily, 0, len(latest))
		for _, key := range keys {
			if row, found := latest[key]; found {
				rows = append(rows, row)
			}
		}
		result.Loaded = len(rows)
		if len(rows) == 0 {
			return nil
		}
		previous, err := s.store.LoadDailies(txCtx, []dailyKey{previousKey})
		if err != nil {
			return err
		}
		// 单据窗口与刷新归属一致：最早考勤日前一天 0 点到最晚考勤日后两天，覆盖跨天班。
		docs, err := s.store.LoadDocuments(txCtx, documentQuery{
			tenantIDs: []int{tenantID},
			empIDs:    []int64{empID},
			from:      fromDate.AddDate(0, 0, -1),
			to:        toDate.AddDate(0, 0, 2),
		})
		if err != nil {
			return err
		}

		var (
			now      = s.now()
			byDate   = make(map[string]*entity.Daily, len(rows)+1)
			rewrites = make([]*do.Daily, 0, len(rows))
		)
		byDate[previousKey.workDate] = previous[previousKey]
		for _, row := range rows {
			byDate[row.WorkDate.Format(dateLayout)] = row
		}
		for _, existing := range rows {
			snapshot, ok := rejudgeSnapshot(existing)
			if !ok {
				result.Skipped++
				continue
			}
			row := dailyRowFromEntity(existing, now)
			prior := byDate[existing.WorkDate.AddDate(0, 0, -1).Format(dateLayout)]
			judgeRow(row, snapshot, prior, docs, empID, now)
			rewrites = append(rewrites, row)
		}
		if len(rewrites) == 0 {
			return nil
		}
		if err = s.store.UpsertDailies(txCtx, rewrites); err != nil {
			return err
		}
		result.Rewritten = len(rewrites)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result.Rewritten > 0 {
		logger.Infof(ctx, "linapro-attend：审批后重算完成 租户=%d 员工=%d 区间=%s~%s 读到=%d 重算=%d 跳过=%d",
			tenantID, empID, fromDate.Format(dateLayout), toDate.Format(dateLayout),
			result.Loaded, result.Rewritten, result.Skipped)
	}
	return result, nil
}

// rejudgeSnapshot 从已有记录的快照列还原判定所需的班次快照；返回 false 表示这条记录不参与重算。
//
// 不参与的情况（决策 6，2026-11-24 用户修正）：
//   - 休息日 / 未排班：没有班次，单据覆盖不适用；
//   - 快照列不完整：班次镜像缺失、引用流水缺失的待处理记录在 buildRow 里不写快照（整行覆盖写成 NULL），
//     判定依据不全，留给后续打卡与每日对账。
//
// 只因「打卡窗口未关」而待处理的记录快照是齐全的，必须参与重算：例如当天下午的请假在下班前审批通过，
// 下班端要立即按新基准重判（中午已打的卡由早退改为正常并置为已完成，design D21）；还没打卡的保持未判定，
// 窗口关闭后由缺卡结算（5.8）补缺卡。
func rejudgeSnapshot(row *entity.Daily) (shiftSnapshot, bool) {
	if row.ScheduleStatus != int(docenum.ScheduleShifted) {
		return shiftSnapshot{}, false
	}
	if row.ShiftOnTime == nil || row.ShiftOffTime == nil || row.CheckinWindowEnd == nil || row.CheckoutWindowEnd == nil {
		return shiftSnapshot{}, false
	}
	return shiftSnapshot{
		onTime:            *row.ShiftOnTime,
		offTime:           *row.ShiftOffTime,
		checkinWindowEnd:  *row.CheckinWindowEnd,
		checkoutWindowEnd: *row.CheckoutWindowEnd,
		thresholds: thresholds{
			lateAsLate:        row.LateMinutesAsLate,
			lateAsSeriousLate: row.LateMinutesAsSeriousLate,
			lateAsLack:        row.LateMinutesAsLack,
			earlyAsEarly:      row.EarlyMinutesAsEarly,
			earlyAsLack:       row.EarlyMinutesAsLack,
		},
		lateOffLateOnRule: row.LateOffLateOnRule,
		rests:             restWindowsOf(row.RestSegments, row.WorkDate),
	}, true
}

// dailyRowFromEntity 把已有记录转成待写回的 DO：归属、快照、打卡列原样保留，判定列重置为「未判定」初值。
//
// upsert 按显式全列清单整行覆盖（任务 5.6），DO 里缺一列就会把该列写成表默认值，所以这里必须逐列复制；
// daily_rejudge_test.go 用反射断言除自增主键与自动时间列外每一列都被复制，新增列漏同步时测试失败。
func dailyRowFromEntity(row *entity.Daily, now time.Time) *do.Daily {
	return &do.Daily{
		TenantId:                 row.TenantId,
		AppId:                    row.AppId,
		EmpId:                    row.EmpId,
		WorkDate:                 row.WorkDate,
		ScheduleStatus:           row.ScheduleStatus,
		Status:                   int(processDone),
		GroupId:                  row.GroupId,
		ShiftId:                  row.ShiftId,
		ShiftName:                row.ShiftName,
		ShiftOnTime:              row.ShiftOnTime,
		ShiftOffTime:             row.ShiftOffTime,
		CheckinWindowStart:       row.CheckinWindowStart,
		CheckinWindowEnd:         row.CheckinWindowEnd,
		CheckoutWindowStart:      row.CheckoutWindowStart,
		CheckoutWindowEnd:        row.CheckoutWindowEnd,
		RestSegments:             row.RestSegments,
		LateMinutesAsLate:        row.LateMinutesAsLate,
		LateMinutesAsSeriousLate: row.LateMinutesAsSeriousLate,
		LateMinutesAsLack:        row.LateMinutesAsLack,
		EarlyMinutesAsEarly:      row.EarlyMinutesAsEarly,
		EarlyMinutesAsLack:       row.EarlyMinutesAsLack,
		IsFlexible:               row.IsFlexible,
		FlexibleMinutes:          row.FlexibleMinutes,
		LateOffLateOnRule:        row.LateOffLateOnRule,
		CheckInRecordId:          row.CheckInRecordId,
		CheckOutRecordId:         row.CheckOutRecordId,
		CheckInTime:              row.CheckInTime,
		CheckOutTime:             row.CheckOutTime,
		CheckInIsField:           row.CheckInIsField,
		CheckOutIsField:          row.CheckOutIsField,
		// 判定与覆盖列：重置为未判定初值，由 judgeRow 重新写入；单据撤回后覆盖类型与单据号自然被清空。
		CheckInStatus:     int(statusUndecided),
		CheckOutStatus:    int(statusUndecided),
		LateMinutes:       0,
		EarlyMinutes:      0,
		CheckInLeaveType:  int(coverNone),
		CheckOutLeaveType: int(coverNone),
		CheckInDocNo:      "",
		CheckOutDocNo:     "",
		Remark:            "",
		RecalculatedAt:    &now,
	}
}
