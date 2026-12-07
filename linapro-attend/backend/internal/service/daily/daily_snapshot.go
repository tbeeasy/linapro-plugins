// 本文件实现「刷新排班快照」（design D22 四个共用函数 ②，任务 8.4f / 8.4c / 8.4d）。
//
// 排班变了才动快照（design D5）：
//   - 班次 id 没变、排班状态没变、也没勾「强制按当前班次刷新快照」→ 不写；
//   - 班次 id 变了（换班次、未排班变有班、有班变休息）或强制刷新 → 按当前镜像重写快照并重算；
//   - 补拉不到班次 → 保留原快照、告警、等下一次（绝不写半份快照）；
//   - 排到默认班次 "9" → 不改这一行、告警，告警不去重；
//   - 入参带 OnlyIfWindowOpen 时（排班刷新任务），下班窗口已关的记录本轮不刷新。
//
// 只改班次 id、班次快照与判定相关的列（dailySnapshotSet），打卡流水与备注不归它管。
// 缺记录的考勤日不做处理：缺行由「按人预建」补建（见 spec「预建与排班刷新」）。
//
// 固定开销：已有记录 1 次、单据 1 次、班次镜像 1 次查询，事务内 1 次加锁读取 + 1 次批量写入；
// 镜像缺行时每个班次最多再补拉 1 次。加锁后按最新行重新判断「变了没变」并重算（design D22「行锁」）。
package daily

import (
	"context"
	"time"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// SnapshotInput 是一个人一个考勤日的排班快照刷新输入：排班已由调用方查好。
type SnapshotInput struct {
	// AppID 是飞书应用 app_id，用于定位班次镜像。
	AppID string
	// TenantID 是员工所属租户。
	TenantID int
	// EmpID 是员工内部 EmpID。
	EmpID int64
	// WorkDate 是考勤日（本地时区当天 0 点）。
	WorkDate time.Time
	// GroupID 是飞书考勤组 id；"1" 表示未加入考勤组。
	GroupID string
	// ShiftID 是排班给出的飞书班次 id；"0" 休息日、"-1" 或空表示未排班、"9" 是默认班次。
	ShiftID string
	// Force 为 true 时不比较班次 id，一律按当前班次定义重写快照（管理端「强制刷新」，design D6 限当期）。
	Force bool
	// OnlyIfWindowOpen 为 true 时只刷新下班打卡窗口尚未关闭的记录（任务 8.4c 排班刷新的范围约束）。
	//
	// 窗口已关说明这一天已经结算或即将结算，此刻改排班不应再改写已有结论；窗口为空的休息日 /
	// 未排班记录不算已关，照常参与刷新（HR 当天把休息日改成有班时要把这一行改过来）。
	// 每日对账与手动重拉不设这个约束：它们本来就要覆盖历史记录。
	OnlyIfWindowOpen bool
}

// SnapshotOutcome 是「刷新排班快照」对一个人的结果。
type SnapshotOutcome int

const (
	// SnapshotMissing 表示这个考勤日没有每日记录，本次不建（缺行由预建负责）。
	SnapshotMissing SnapshotOutcome = iota
	// SnapshotUnchanged 表示班次没变、也没强制刷新，本次没有写。
	SnapshotUnchanged
	// SnapshotRewritten 表示按当前班次重写了快照并重算。
	SnapshotRewritten
	// SnapshotSkipped 表示这次跳过了：排到默认班次 "9" 或班次补不进镜像，已有快照保持原样。
	SnapshotSkipped
	// SnapshotWindowClosed 表示这一天已下班窗口已关闭，按 OnlyIfWindowOpen 的要求本轮不刷新。
	SnapshotWindowClosed
)

// RefreshSnapshot 按排班结果刷新一批每日记录的班次快照并重算，返回值与 inputs 等长、按下标对应。
//
// 分两段：事务外先预读已有记录与单据、把缺失的班次镜像补齐（按 id 调飞书），再进事务按 id 升序
// 锁住本批记录、读回最新行，按最新行重新判断「变了没变」并重算写回（design D22「行锁」）。
// 预读之后对方刚提交的新快照与打卡，会被这次重算看到，不会写出「快照与判定互相打架」的行。
func (s *serviceImpl) RefreshSnapshot(ctx context.Context, inputs []SnapshotInput) ([]SnapshotOutcome, error) {
	outcomes := make([]SnapshotOutcome, len(inputs))
	if len(inputs) == 0 {
		return outcomes, nil
	}
	var (
		now   = s.now()
		keys  = make([]dailyKey, 0, len(inputs)*2)
		query = documentQuery{}
		from  time.Time
		to    time.Time
	)
	for _, input := range inputs {
		key := dailyKey{
			tenantID: input.TenantID,
			empID:    input.EmpID,
			workDate: dayStart(input.WorkDate).Format(dateLayout),
		}
		keys = append(keys, key)
		// 前一天记录：晚走晚到要读它的实际下班时间与应下班时间。
		keys = append(keys, dailyKey{
			tenantID: key.tenantID,
			empID:    key.empID,
			workDate: dayStart(input.WorkDate).AddDate(0, 0, -1).Format(dateLayout),
		})
		query.tenantIDs = append(query.tenantIDs, input.TenantID)
		query.empIDs = append(query.empIDs, input.EmpID)
		from, to = widenSpan(from, to, dayStart(input.WorkDate))
	}
	// 单据窗口与归属一致：最早考勤日前一天 0 点到最晚考勤日后两天，覆盖跨天班。
	query.from = from.AddDate(0, 0, -1)
	query.to = to.AddDate(0, 0, 2)

	dailies, err := s.store.LoadDailies(ctx, keys)
	if err != nil {
		return nil, err
	}
	docs, err := s.store.LoadDocuments(ctx, query)
	if err != nil {
		return nil, err
	}
	grouped := groupDocumentsByEmp(docs)

	// 事务外先定下可能要用的班次镜像：只在预读结果上判断「班次 id 变了」，缺行时按 id 补拉飞书。
	// 加锁后如果发现某一行又变成了预判之外的班次，本轮跳过、等下一轮（绝不写半份快照）。
	shifted := make([]int, 0, len(inputs))
	for i, input := range inputs {
		existing := dailies[dailyKey{
			tenantID: input.TenantID,
			empID:    input.EmpID,
			workDate: dayStart(input.WorkDate).Format(dateLayout),
		}]
		if existing == nil {
			continue
		}
		if input.OnlyIfWindowOpen && windowClosed(existing, now) {
			continue
		}
		status, shiftID := scheduleOf(input.GroupID, input.ShiftID)
		if !input.Force && existing.ScheduleStatus == int(status) && existing.ShiftId == shiftID {
			continue
		}
		if status == docenum.ScheduleShifted && shiftID != defaultShiftID {
			shifted = append(shifted, i)
		}
	}
	shifts, err := s.loadShiftsForSnapshot(ctx, inputs, shifted)
	if err != nil {
		return nil, err
	}

	var rows []*do.Daily
	err = s.mutateDailyRows(ctx, keys, func(txCtx context.Context, latest map[dailyKey]*entity.Daily) error {
		for key, row := range latest {
			dailies[key] = row
		}
		// seen 防止同一员工同一天在批内出现两次：一条 INSERT 语句不能两次命中同一唯一键。
		seen := make(map[dailyKey]struct{}, len(inputs))
		for i, input := range inputs {
			key := dailyKey{
				tenantID: input.TenantID,
				empID:    input.EmpID,
				workDate: dayStart(input.WorkDate).Format(dateLayout),
			}
			existing := dailies[key]
			if existing == nil {
				outcomes[i] = SnapshotMissing
				continue
			}
			// 加锁后重新确认窗口：预读之后结算可能刚好把这一天的窗口关掉，这类行本轮不刷新。
			if input.OnlyIfWindowOpen && windowClosed(existing, now) {
				outcomes[i] = SnapshotWindowClosed
				continue
			}
			status, shiftID := scheduleOf(input.GroupID, input.ShiftID)
			if !input.Force && existing.ScheduleStatus == int(status) && existing.ShiftId == shiftID {
				outcomes[i] = SnapshotUnchanged
				continue
			}
			if status == docenum.ScheduleShifted && shiftID == defaultShiftID {
				logger.Warningf(txCtx, "linapro-attend：员工 %d 考勤日 %s 排到飞书默认班次 %s，不改这一行，请 HR 修改排班",
					input.EmpID, input.WorkDate.Format(dateLayout), defaultShiftID)
				outcomes[i] = SnapshotSkipped
				continue
			}
			var shift *entity.Shift
			if status == docenum.ScheduleShifted {
				shift = shifts[shiftKey{appID: input.AppID, shiftID: shiftID}]
				if shift == nil {
					// 补拉失败，或这一行在预读之后才变成这个班次：保留原快照，等下一次刷新（design D22 ②）。
					outcomes[i] = SnapshotSkipped
					continue
				}
			}
			if _, dup := seen[key]; dup {
				outcomes[i] = SnapshotRewritten
				continue
			}
			seen[key] = struct{}{}
			rows = append(rows, s.snapshotRow(existing, input, status, shiftID, shift, dailies, grouped, now))
			outcomes[i] = SnapshotRewritten
		}
		if len(rows) == 0 {
			return nil
		}
		return s.store.UpsertSnapshot(txCtx, rows)
	})
	if err != nil {
		return nil, err
	}
	logger.Debugf(ctx, "linapro-attend：刷新排班快照完成 输入=%d 重写=%d", len(inputs), len(rows))
	return outcomes, nil
}

// windowClosed 报告该记录的下班打卡窗口是否已关闭：窗口为空（休息日 / 未排班）按未关处理。
//
// 用于 OnlyIfWindowOpen 的范围约束（任务 8.4c）：已关的这一天已经或即将结算，此后改排班不再改写它。
func windowClosed(row *entity.Daily, now time.Time) bool {
	return row.CheckoutWindowEnd != nil && !now.Before(*row.CheckoutWindowEnd)
}

// snapshotRow 用已有记录与新的班次拼出「只含快照与判定列」的待写行。
func (s *serviceImpl) snapshotRow(
	existing *entity.Daily,
	input SnapshotInput,
	status docenum.ScheduleStatus,
	shiftID string,
	shift *entity.Shift,
	dailies map[dailyKey]*entity.Daily,
	docs map[int64][]*entity.Document,
	now time.Time,
) *do.Daily {
	row := dailyRowFromEntity(existing, now)
	row.ScheduleStatus = int(status)
	row.GroupId = input.GroupID
	row.ShiftId = shiftID
	if status != docenum.ScheduleShifted {
		// 有班次 → 休息日 / 未排班：擦掉快照，两端按新状态定论。
		clearSnapshot(row)
		switch status {
		case docenum.ScheduleRest:
			row.CheckInStatus = int(statusRest)
			row.CheckOutStatus = int(statusRest)
		default:
			row.CheckInStatus = int(statusNotScheduled)
			row.CheckOutStatus = int(statusNotScheduled)
		}
		return row
	}
	snapshot := fillSnapshot(row, shift, input.WorkDate)
	previous := dailies[dailyKey{
		tenantID: existing.TenantId,
		empID:    existing.EmpId,
		workDate: existing.WorkDate.AddDate(0, 0, -1).Format(dateLayout),
	}]
	judgeRow(row, snapshot, previous, docs[existing.EmpId], existing.EmpId, now)
	return row
}

// loadShiftsForSnapshot 读取刷新快照需要的班次镜像，缺失的按 id 调飞书补拉。
//
// 补拉失败时记告警并把该班次留空，调用方据此保留原快照（不写半份快照）。
func (s *serviceImpl) loadShiftsForSnapshot(
	ctx context.Context, inputs []SnapshotInput, shifted []int,
) (map[shiftKey]*entity.Shift, error) {
	if len(shifted) == 0 {
		return map[shiftKey]*entity.Shift{}, nil
	}
	var (
		keys  = make([]shiftKey, 0, len(shifted))
		index = make(map[shiftKey]struct{}, len(shifted))
	)
	for _, i := range shifted {
		_, shiftID := scheduleOf(inputs[i].GroupID, inputs[i].ShiftID)
		key := shiftKey{appID: inputs[i].AppID, shiftID: shiftID}
		if _, seen := index[key]; seen {
			continue
		}
		index[key] = struct{}{}
		keys = append(keys, key)
	}
	shifts, err := s.store.LoadShifts(ctx, keys)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if _, found := shifts[key]; found {
			continue
		}
		if s.shifts == nil {
			logger.Warningf(ctx, "linapro-attend：班次镜像缺行且未装配补拉能力，保留原快照"+
				"（app_id=%s shift_id=%s），等下一次刷新", key.appID, key.shiftID)
			continue
		}
		shift, fetchErr := s.shifts.LoadShift(ctx, key.appID, key.shiftID)
		if fetchErr != nil {
			logger.Warningf(ctx, "linapro-attend：班次镜像缺行且按 id 补拉失败，保留原快照、等下一次刷新"+
				"（app_id=%s shift_id=%s）：%v", key.appID, key.shiftID, fetchErr)
			continue
		}
		shifts[key] = shift
	}
	return shifts, nil
}
