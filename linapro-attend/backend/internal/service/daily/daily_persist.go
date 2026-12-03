// 本文件实现每日记录的批量写入：整行覆盖的 upsert（任务 5.6）与缺卡结算的批量更新（任务 5.8）。
//
// 为什么 upsert 要写死列清单：GoFrame 的 DO 对象会跳过 nil 字段（OmitNilData），只把有值的列
// 放进 INSERT 与 ON CONFLICT DO UPDATE。重算时若某列上一轮有值、这一轮没有（例如班次被删、
// 员工当天变成休息日），该列就会残留旧值，判定结果与班次快照对不上。因此这里显式列出全部业务列：
// INSERT 只带本轮有值的列，缺失的列取表默认值（NULL / 0 / 空串），再通过 EXCLUDED 写回表，
// 效果就是整行覆盖。
package daily

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// dailyUpsertSet 是每日记录 upsert 的冲突更新列表，覆盖除自增主键与自动时间列以外的全部列。
//
// 保持与表结构一致由 daily_persist_test.go 的列清单断言守护；新增列时必须同步这里，
// 否则新列在重算时会残留旧值。
const dailyUpsertSet = `"tenant_id"=EXCLUDED."tenant_id", ` +
	`"app_id"=EXCLUDED."app_id", ` +
	`"emp_id"=EXCLUDED."emp_id", ` +
	`"work_date"=EXCLUDED."work_date", ` +
	`"schedule_status"=EXCLUDED."schedule_status", ` +
	`"status"=EXCLUDED."status", ` +
	`"group_id"=EXCLUDED."group_id", ` +
	`"shift_id"=EXCLUDED."shift_id", ` +
	`"shift_name"=EXCLUDED."shift_name", ` +
	`"shift_on_time"=EXCLUDED."shift_on_time", ` +
	`"shift_off_time"=EXCLUDED."shift_off_time", ` +
	`"checkin_window_start"=EXCLUDED."checkin_window_start", ` +
	`"checkin_window_end"=EXCLUDED."checkin_window_end", ` +
	`"checkout_window_start"=EXCLUDED."checkout_window_start", ` +
	`"checkout_window_end"=EXCLUDED."checkout_window_end", ` +
	`"rest_segments"=EXCLUDED."rest_segments", ` +
	`"late_minutes_as_late"=EXCLUDED."late_minutes_as_late", ` +
	`"late_minutes_as_serious_late"=EXCLUDED."late_minutes_as_serious_late", ` +
	`"late_minutes_as_lack"=EXCLUDED."late_minutes_as_lack", ` +
	`"early_minutes_as_early"=EXCLUDED."early_minutes_as_early", ` +
	`"early_minutes_as_lack"=EXCLUDED."early_minutes_as_lack", ` +
	`"is_flexible"=EXCLUDED."is_flexible", ` +
	`"flexible_minutes"=EXCLUDED."flexible_minutes", ` +
	`"late_off_late_on_rule"=EXCLUDED."late_off_late_on_rule", ` +
	`"check_in_record_id"=EXCLUDED."check_in_record_id", ` +
	`"check_out_record_id"=EXCLUDED."check_out_record_id", ` +
	`"check_in_time"=EXCLUDED."check_in_time", ` +
	`"check_out_time"=EXCLUDED."check_out_time", ` +
	`"check_in_is_field"=EXCLUDED."check_in_is_field", ` +
	`"check_out_is_field"=EXCLUDED."check_out_is_field", ` +
	`"check_in_status"=EXCLUDED."check_in_status", ` +
	`"check_out_status"=EXCLUDED."check_out_status", ` +
	`"late_minutes"=EXCLUDED."late_minutes", ` +
	`"early_minutes"=EXCLUDED."early_minutes", ` +
	`"check_in_leave_type"=EXCLUDED."check_in_leave_type", ` +
	`"check_out_leave_type"=EXCLUDED."check_out_leave_type", ` +
	`"check_in_doc_no"=EXCLUDED."check_in_doc_no", ` +
	`"check_out_doc_no"=EXCLUDED."check_out_doc_no", ` +
	`"remark"=EXCLUDED."remark", ` +
	`"recalculated_at"=EXCLUDED."recalculated_at"`

// dailyConflictKeys 是每日记录的唯一键，重算按它做幂等 upsert。
var dailyConflictKeys = []any{
	dao.Daily.Columns().TenantId,
	dao.Daily.Columns().EmpId,
	dao.Daily.Columns().WorkDate,
}

// 「谁可以改哪些列」（design D22）在写入层的落实：每条写入路径各有一份冲突更新列表，
// 只覆盖自己负责的列。这样「刷新归属」在 SQL 层面就改不到班次快照，「刷新排班快照」也改不到
// 打卡流水——不依赖调用方自觉。
//
// 三份列表的并集必须等于整张业务列（自增主键与自动时间列除外），由
// daily_persist_test.go 的双向断言守护。
var (
	// dailyAttributionSet 是「刷新归属」能改的列：上下班卡、打卡时间、外勤标记、备注、判定结果。
	dailyAttributionSet = dailyColumnSet(
		dao.Daily.Columns().CheckInRecordId,
		dao.Daily.Columns().CheckOutRecordId,
		dao.Daily.Columns().CheckInTime,
		dao.Daily.Columns().CheckOutTime,
		dao.Daily.Columns().CheckInIsField,
		dao.Daily.Columns().CheckOutIsField,
		dao.Daily.Columns().Remark,
		dao.Daily.Columns().CheckInStatus,
		dao.Daily.Columns().CheckOutStatus,
		dao.Daily.Columns().LateMinutes,
		dao.Daily.Columns().EarlyMinutes,
		dao.Daily.Columns().CheckInLeaveType,
		dao.Daily.Columns().CheckOutLeaveType,
		dao.Daily.Columns().CheckInDocNo,
		dao.Daily.Columns().CheckOutDocNo,
		dao.Daily.Columns().Status,
		dao.Daily.Columns().RecalculatedAt,
	)
	// dailySnapshotSet 是「刷新排班快照」能改的列：班次 id、班次快照、判定结果与单据覆盖。
	//
	// 不含归属列与备注：排班变了只重算判定，打卡流水与「打卡流水缺失」这类备注不由它改写。
	dailySnapshotSet = dailyColumnSet(
		dao.Daily.Columns().ScheduleStatus,
		dao.Daily.Columns().GroupId,
		dao.Daily.Columns().ShiftId,
		dao.Daily.Columns().ShiftName,
		dao.Daily.Columns().ShiftOnTime,
		dao.Daily.Columns().ShiftOffTime,
		dao.Daily.Columns().CheckinWindowStart,
		dao.Daily.Columns().CheckinWindowEnd,
		dao.Daily.Columns().CheckoutWindowStart,
		dao.Daily.Columns().CheckoutWindowEnd,
		dao.Daily.Columns().RestSegments,
		dao.Daily.Columns().LateMinutesAsLate,
		dao.Daily.Columns().LateMinutesAsSeriousLate,
		dao.Daily.Columns().LateMinutesAsLack,
		dao.Daily.Columns().EarlyMinutesAsEarly,
		dao.Daily.Columns().EarlyMinutesAsLack,
		dao.Daily.Columns().IsFlexible,
		dao.Daily.Columns().FlexibleMinutes,
		dao.Daily.Columns().LateOffLateOnRule,
		dao.Daily.Columns().CheckInStatus,
		dao.Daily.Columns().CheckOutStatus,
		dao.Daily.Columns().LateMinutes,
		dao.Daily.Columns().EarlyMinutes,
		dao.Daily.Columns().CheckInLeaveType,
		dao.Daily.Columns().CheckOutLeaveType,
		dao.Daily.Columns().CheckInDocNo,
		dao.Daily.Columns().CheckOutDocNo,
		dao.Daily.Columns().Status,
		dao.Daily.Columns().RecalculatedAt,
	)
)

// dailyColumnSet 把列名拼成「"列"=EXCLUDED."列"」的冲突更新列表。
func dailyColumnSet(columns ...string) string {
	parts := make([]string, 0, len(columns))
	for _, column := range columns {
		parts = append(parts, `"`+column+`"=EXCLUDED."`+column+`"`)
	}
	return strings.Join(parts, ", ")
}

// UpsertDailies 按 (tenant_id, emp_id, work_date) 批量覆盖写入每日记录。
//
// 一次 Save 建成一条多值 INSERT ... ON CONFLICT DO UPDATE，写入行数与批内人数有关但语句只有一条。
// 调用方负责保证同一唯一键只出现一次：PostgreSQL 不允许同一条语句里两次命中同一个冲突行。
func (dailyStoreDAO) UpsertDailies(ctx context.Context, rows []*do.Daily) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := dao.Daily.Ctx(ctx).
		OnConflict(dailyConflictKeys...).
		OnDuplicate(gdb.Raw(dailyUpsertSet)).
		Save(rows); err != nil {
		return gerror.Wrap(err, "批量写入每日考勤记录失败")
	}
	return nil
}

// InsertDailiesIgnore 按唯一键插入每日记录，已存在的行一律不动（design D22「按人预建」④）。
//
// 用 INSERT ... ON CONFLICT DO NOTHING 而不是 upsert：预建只负责「让每个人都有记录」，
// 任何已有记录（哪怕班次、判定已经变过）都不能被它盖回初值，因此也不需要对它加行锁。
func (dailyStoreDAO) InsertDailiesIgnore(ctx context.Context, rows []*do.Daily) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := dao.Daily.Ctx(ctx).Data(rows).InsertIgnore(); err != nil {
		return gerror.Wrap(err, "批量预建每日考勤记录失败")
	}
	return nil
}

// UpsertAttribution 只写归属与判定相关的列（design D22「刷新归属」）。
//
// 行里只带唯一键与 dailyAttributionSet 内的列，其余列不出现在 INSERT / DO UPDATE 里，
// 因此现在这一刻读到的快照不会被覆盖——归属 worker 也就改不到班次快照（8.4f 的核心约束）。
func (dailyStoreDAO) UpsertAttribution(ctx context.Context, rows []*do.Daily) error {
	return saveDailyColumns(ctx, rows, dailyAttributionSet, "批量写入每日考勤归属失败")
}

// UpsertSnapshot 只写班次 id、班次快照与判定相关的列（design D22「刷新排班快照」）。
func (dailyStoreDAO) UpsertSnapshot(ctx context.Context, rows []*do.Daily) error {
	return saveDailyColumns(ctx, rows, dailySnapshotSet, "批量刷新每日考勤班次快照失败")
}

// saveDailyColumns 按给定的冲突更新列表写入每日记录。
func saveDailyColumns(ctx context.Context, rows []*do.Daily, updateSet, action string) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := dao.Daily.Ctx(ctx).
		OnConflict(dailyConflictKeys...).
		OnDuplicate(gdb.Raw(updateSet)).
		Save(rows); err != nil {
		return gerror.Wrap(err, action)
	}
	return nil
}

// InsertFlowsIgnore 按 record_id 插入打卡流水，已存在的行一律不动。
//
// 用于「刷新归属」补流水（design D22 ③）：卡早就打过了，补一条只是为了让归属与判定有依据，
// 因此不走接入服务、不发打卡提醒，employee_no / risk_result / event_id 留空。
func (dailyStoreDAO) InsertFlowsIgnore(ctx context.Context, rows []*do.Flow) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := dao.Flow.Ctx(ctx).Data(rows).InsertIgnore(); err != nil {
		return gerror.Wrap(err, "补写打卡流水失败")
	}
	return nil
}

// ListSettleCandidates 读取缺卡结算候选：待处理、下班打卡窗口已关闭。
//
// 「窗口关闭」是唯一条件，与判定侧「窗口未关先不判」严格对齐：飞书与钉钉都在下班窗口关闭时
// 才结算当天考勤，我们提前判缺卡就会与员工在 App 里看到的口径冲突（2026-11-23 用户核实钉钉）。
// 因此这里不另给宽限时长，checkout_window_end 一旦过去就结算。每条记录按自己的班次快照判断，
// 不同班次的窗口各自到点各自结算。
//
// 不看有没有下班卡（2026-11-26 用户确认）：已有下班卡、上班端仍未判定的待处理记录同样要结算，
// 否则会一直停在待处理。有班次快照的待处理记录一定有一端是未判定，结算只补那一端。
//
// 走 (status, checkout_window_end) 复合索引。以下两类记录不会命中，符合预期：
//   - 休息日 / 未排班：没有班次快照，checkout_window_end 为 NULL；
//   - 班次镜像缺失 / 打卡流水缺失：整行置待处理但不写快照，同样为 NULL，等每日对账重算。
//
// limit 由调用方给出，保证单轮工作量有界。
func (dailyStoreDAO) ListSettleCandidates(
	ctx context.Context, closedBefore time.Time, limit int,
) ([]*entity.Daily, error) {
	var (
		cols = dao.Daily.Columns()
		rows []*entity.Daily
	)
	if err := dao.Daily.Ctx(ctx).
		Where(cols.Status, int(processPending)).
		WhereLT(cols.CheckoutWindowEnd, closedBefore).
		OrderAsc(cols.Id).
		Limit(limit).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取缺卡结算候选失败")
	}
	return rows, nil
}

// MarkSettled 把给定记录中未判定的一端结算为缺卡并置为已完成。
//
// 一条批量 UPDATE 完成全部行。结算只给判定状态为 0（未判定）的一端补缺卡，已有结论的一端一律保持原样
// （2026-11-24 用户确认「结算不能改变已经有结果的」）：
//   - 按打卡判过的正常 / 迟到 / 早退、窗口关闭时已判的缺卡都保持不变；
//   - 被请假 / 弹性调休覆盖的一端照样按新基准判过状态（design D21），覆盖类型与单据号本语句不碰。
//
// 置为已完成是为了让下一轮扫描不再命中同一批记录——已完成不是终态，后续任何打卡都会触发整行重算。
func (dailyStoreDAO) MarkSettled(ctx context.Context, ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	var (
		cols = dao.Daily.Columns()
		// 两端的条件赋值：取值都来自本包常量，不拼接外部输入。
		inStatus  = gdb.Raw(settleStatusExpr(cols.CheckInStatus))
		outStatus = gdb.Raw(settleStatusExpr(cols.CheckOutStatus))
	)
	if _, err := dao.Daily.Ctx(ctx).
		Data(&do.Daily{
			CheckOutStatus: outStatus,
			CheckInStatus:  inStatus,
			Status:         int(processDone),
			RecalculatedAt: &now,
		}).
		WhereIn(cols.Id, ids).
		Update(); err != nil {
		return gerror.Wrap(err, "批量结算缺卡失败")
	}
	return nil
}

// settleStatusExpr 返回缺卡结算对某一端状态列的条件赋值：未判定记缺卡，其余保持原值。
func settleStatusExpr(column string) string {
	var (
		quoted    = `"` + column + `"`
		undecided = strconv.Itoa(int(statusUndecided))
		lack      = strconv.Itoa(int(statusLack))
	)
	return `CASE WHEN ` + quoted + ` = ` + undecided + ` THEN ` + lack + ` ELSE ` + quoted + ` END`
}
