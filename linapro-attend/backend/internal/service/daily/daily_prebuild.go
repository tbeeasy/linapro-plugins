// 本文件实现「按人预建」（design D22 四个共用函数 ①，任务 8.4f）。
//
// 预建只做一件事：让这个人在这个考勤日有一条可结算的每日记录。它只插入、绝不覆盖已有行
// （INSERT ... ON CONFLICT DO NOTHING），因此不需要行锁；也不判定——判定等归属与结算来收尾。
//
// 调用方负责把排班查好（任务 8.4b / 8.4c 里是 user_daily_shifts，归属 worker 缺行兜底时用
// user_tasks 给出的 group_id / shift_id），本函数只按 group_id / shift_id 判三态、补班次、装配初值。
//
// 两条硬约束（2026-11-26 用户确认）：
//   - 班次镜像查不到时按 id 调飞书补进镜像再写；补不到就不建这一行、记告警，等下一个入口再补。
//     永不写入「有班次 id、没有班次快照」的记录——那种记录没有打卡窗口，永远无法结算；
//   - 排到默认班次 "9" 时不建、记告警请 HR 修改排班，告警不去重（一直报到改完为止）。
package daily

import (
	"context"
	"time"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// PrebuildInput 是一个人一个考勤日的预建输入。
type PrebuildInput struct {
	// AppID 是飞书应用 app_id，用于定位班次镜像。
	AppID string
	// TenantID 是员工所属租户，写进每日记录做租户隔离。
	TenantID int
	// EmpID 是员工内部 EmpID。
	EmpID int64
	// WorkDate 是考勤日（本地时区当天 0 点）。
	WorkDate time.Time
	// GroupID 是飞书考勤组 id；"1" 表示未加入考勤组。
	GroupID string
	// ShiftID 是飞书班次 id；"0" 休息日、"-1" 或空表示未排班、"9" 是默认班次。
	ShiftID string
}

// PrebuildOutcome 是「按人预建」对一个人的结果。
type PrebuildOutcome int

const (
	// PrebuildSkipped 表示这次没有建行：排到默认班次 "9"、班次补不进镜像，或排班三态之外无法解释的输入。
	// 调用方据此决定丢弃待归属标记（而不是无限推迟）。
	PrebuildSkipped PrebuildOutcome = iota
	// PrebuildCreated 表示新建了这一行。
	PrebuildCreated
	// PrebuildExists 表示该行本来就存在，本次没有改动。
	PrebuildExists
)

// Prebuild 为一批人预建考勤日的每日记录，返回值与 inputs 等长、按下标对应。
//
// 固定开销：已有记录 1 次查询、班次镜像 1 次查询、每日记录 1 次批量插入；镜像缺行时每人最多再
// 补拉 1 次（罕见）。读写出错返回错误，此时没有任何行被写入（插入在最后一步）。
func (s *serviceImpl) Prebuild(ctx context.Context, inputs []PrebuildInput) ([]PrebuildOutcome, error) {
	outcomes := make([]PrebuildOutcome, len(inputs))
	if len(inputs) == 0 {
		return outcomes, nil
	}

	var (
		now = s.now()
		// existing 用来判断「这行是不是已经有了」：预建绝不覆盖，已有行直接报 Exists。
		keys = make([]dailyKey, 0, len(inputs))
		// shifted 收集需要班次详情的输入下标。
		shifted = make([]int, 0, len(inputs))
	)
	for i, input := range inputs {
		keys = append(keys, dailyKey{
			tenantID: input.TenantID,
			empID:    input.EmpID,
			workDate: dayStart(input.WorkDate).Format(dateLayout),
		})
		status, shiftID := scheduleOf(input.GroupID, input.ShiftID)
		switch {
		case status != docenum.ScheduleShifted:
			continue
		case shiftID == defaultShiftID:
			// 告警不去重：一直报到 HR 改完排班为止（design D22「默认班次 9」）。
			logger.Warningf(ctx, "linapro-attend：员工 %d 考勤日 %s 排到飞书默认班次 %s，不建记录，请 HR 修改排班",
				input.EmpID, input.WorkDate.Format(dateLayout), defaultShiftID)
			outcomes[i] = PrebuildSkipped
		default:
			shifted = append(shifted, i)
		}
	}

	existing, err := s.store.LoadDailies(ctx, keys)
	if err != nil {
		return nil, err
	}
	shifts, err := s.loadShiftsFor(ctx, inputs, shifted, existing)
	if err != nil {
		return nil, err
	}

	var (
		rows []*do.Daily
		// seen 防止同一员工同一天在批内出现两次：一条 INSERT 语句不能两次命中同一唯一键。
		seen = make(map[dailyKey]struct{}, len(inputs))
	)
	for i, input := range inputs {
		key := keys[i]
		if _, found := existing[key]; found {
			outcomes[i] = PrebuildExists
			continue
		}
		status, shiftID := scheduleOf(input.GroupID, input.ShiftID)
		var shift *entity.Shift
		if status == docenum.ScheduleShifted {
			// 走到这里说明不是默认班次，班次要么来自镜像、要么补拉失败已被跳过。
			shift = shifts[shiftKey{appID: input.AppID, shiftID: shiftID}]
			if shift == nil {
				continue
			}
		}
		outcomes[i] = PrebuildCreated
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows = append(rows, buildPrebuildRow(input, status, shiftID, shift, now))
	}
	if len(rows) == 0 {
		return outcomes, nil
	}
	if err = s.store.InsertDailiesIgnore(ctx, rows); err != nil {
		return nil, err
	}
	logger.Debugf(ctx, "linapro-attend：按人预建完成 输入=%d 新建=%d", len(inputs), len(rows))
	return outcomes, nil
}

// loadShiftsFor 读取预建需要的班次镜像，缺失的按 id 调飞书补拉。
//
// 只处理 shifted 下标的输入；已有记录（本次不会插入）不查班次，省掉无用的镜像读取与补拉。
// 补拉失败时记告警并把该班次留空，调用方据此跳过这个人（不建行、等下一个入口再补）。
func (s *serviceImpl) loadShiftsFor(
	ctx context.Context, inputs []PrebuildInput, shifted []int, existing map[dailyKey]*entity.Daily,
) (map[shiftKey]*entity.Shift, error) {
	if len(shifted) == 0 {
		return map[shiftKey]*entity.Shift{}, nil
	}
	var (
		keys  = make([]shiftKey, 0, len(shifted))
		index = make(map[shiftKey]struct{}, len(shifted))
	)
	for _, i := range shifted {
		input := inputs[i]
		key := dailyKey{
			tenantID: input.TenantID,
			empID:    input.EmpID,
			workDate: dayStart(input.WorkDate).Format(dateLayout),
		}
		if _, found := existing[key]; found {
			continue
		}
		_, shiftID := scheduleOf(input.GroupID, input.ShiftID)
		shift := shiftKey{appID: input.AppID, shiftID: shiftID}
		if _, seen := index[shift]; seen {
			continue
		}
		index[shift] = struct{}{}
		keys = append(keys, shift)
	}
	if len(keys) == 0 {
		return map[shiftKey]*entity.Shift{}, nil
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
			logger.Warningf(ctx, "linapro-attend：班次镜像缺行且未装配补拉能力，本次不建记录"+
				"（app_id=%s shift_id=%s），等下一个入口再补", key.appID, key.shiftID)
			continue
		}
		shift, fetchErr := s.shifts.LoadShift(ctx, key.appID, key.shiftID)
		if fetchErr != nil {
			// 补拉失败：这个人这次不建，记告警，等归属 worker 或每日对账再补（design D22 ①⑤）。
			logger.Warningf(ctx, "linapro-attend：班次镜像缺行且按 id 补拉失败，本次不建记录"+
				"（app_id=%s shift_id=%s）：%v", key.appID, key.shiftID, fetchErr)
			continue
		}
		shifts[key] = shift
	}
	return shifts, nil
}
