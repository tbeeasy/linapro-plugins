// 本文件定义判定所需的批量读取入口与 DAO 实现，并给出批内定位键。
//
// 每个方法都是「一次集合化查询」：入参是整批去重后的键集合，返回整批判定所需的行。
// 调用次数与批内人数无关（任务 5.2、5.6 的硬约束）：流水按 record_id 集合查、班次镜像按
// (app_id, shift_id) 集合查、已有每日记录按 (tenant_id, emp_id, work_date) 集合查、单据按
// 员工集合 + 时间窗查，全部走集合化 IN 条件，禁止在循环里逐人查库。
//
// 集合化查询会带来少量超集：租户 × 员工是笛卡尔积，班次是「应用集合 × 班次集合」。批内人数按
// 50 上限，超集同样有界（最多几十个租户 × 50 人），比逐人查询便宜得多，命中后按精确键在内存里再取。
package daily

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// dateLayout 是考勤日的字符串格式。
const dateLayout = "2006-01-02"

// store 是每日记录判定所需的批量读写入口，生产实现走 DAO，测试注入替身以断言调用次数。
type store interface {
	// LoadFlows 按 record_id 集合读取打卡流水，返回以 record_id 为键的映射。
	//
	// 入参为空时返回空映射且不查库；返回错误表示查询失败，调用方必须让整批失败（由归属 worker 推迟重试）。
	LoadFlows(ctx context.Context, recordIDs []string) (map[string]*entity.Flow, error)
	// LoadShifts 按 (app_id, shift_id) 集合读取班次镜像，返回以该二元组为键的映射。
	//
	// 镜像表按应用归属、不分租户；按 id 取详情不过滤 deleted_at（已被标记删除的班次仍要能写快照，
	// design D16）。镜像缺失是正常情况（飞书班次未同步），不算错误。
	LoadShifts(ctx context.Context, keys []shiftKey) (map[shiftKey]*entity.Shift, error)
	// LoadDailies 按唯一键集合读取已有每日记录，返回以 (tenant_id, emp_id, work_date) 为键的映射。
	//
	// 用途之一是把晚走晚到规则所需的前一天实际下班时间带进来；查不到的行在晚走晚到里按「不放宽」处理。
	LoadDailies(ctx context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error)
	// Transaction 在一个事务里执行 fn；进入事务先设等锁超时，fn 内的读写经 ctx 落到同一事务，
	// 任一步返回错误即整体回滚（design D22「行锁」）。
	Transaction(ctx context.Context, fn func(ctx context.Context) error) error
	// LockDailies 按 id 升序对给定唯一键对应的每日记录加行锁（SELECT ... FOR UPDATE），返回加锁后读到的最新行。
	//
	// 这是所有写每日记录入口共用的加锁入口：行锁必须包住「读最新行 → 计算 → 写回」整段，
	// 后提交方才能基于前一个事务写下的行重算（design D22「行锁」）。
	// 返回的映射只含真实存在的行，调用方按精确键取；同一事务里再按唯一键写的行都在锁内。
	LockDailies(ctx context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error)
	// LoadDocuments 读取批内员工在给定时间窗内、已通过的请假与弹性调休单据，按开始时间升序返回。
	//
	// 时间窗是交集条件（start < to 且 end > from），由调用方按本批考勤日铺开；查不到返回空切片。
	LoadDocuments(ctx context.Context, query documentQuery) ([]*entity.Document, error)
	// UpsertDailies 按 (tenant_id, emp_id, work_date) 批量覆盖写入每日记录。
	//
	// 必须显式覆盖全部列（含需要清空的 NULL / 0），否则重算会残留上一轮的判定结果（任务 5.6）。
	UpsertDailies(ctx context.Context, rows []*do.Daily) error
	// InsertDailiesIgnore 按唯一键插入每日记录，已存在的行一律不动（ON CONFLICT DO NOTHING）。
	//
	// 供「按人预建」使用：预建只补缺行，绝不覆盖已有行（design D22），因此不需要行锁。
	InsertDailiesIgnore(ctx context.Context, rows []*do.Daily) error
	// UpsertAttribution 只写归属与判定相关的列，改不到班次快照（design D22「刷新归属」）。
	UpsertAttribution(ctx context.Context, rows []*do.Daily) error
	// UpsertSnapshot 只写班次 id、班次快照与判定相关的列（design D22「刷新排班快照」）。
	UpsertSnapshot(ctx context.Context, rows []*do.Daily) error
	// InsertFlowsIgnore 按 record_id 插入打卡流水，已存在的行一律不动。
	//
	// 供「刷新归属」用 user_tasks 返回的完整流水对象补本地缺失的流水（design D22 ③）。
	InsertFlowsIgnore(ctx context.Context, rows []*do.Flow) error
	// ListSettleCandidates 读取缺卡结算候选：待处理、下班打卡窗口已关闭（不看有没有下班卡）。
	//
	// closedBefore 是当前时刻：快照里的 checkout_window_end 早于它才算窗口已关。
	ListSettleCandidates(ctx context.Context, closedBefore time.Time, limit int) ([]*entity.Daily, error)
	// MarkSettled 把给定记录中判定状态为 0 的一端结算为缺卡并置为已完成（任务 5.8 / 5.9）。
	MarkSettled(ctx context.Context, ids []int64, now time.Time) error
}

// shiftKey 是班次镜像的定位键。
type shiftKey struct {
	// appID 是飞书应用 app_id。
	appID string
	// shiftID 是飞书班次 ID。
	shiftID string
}

// dailyKey 是每日记录的唯一键 (tenant_id, emp_id, work_date)。
type dailyKey struct {
	// tenantID 是员工所属租户。
	tenantID int
	// empID 是员工内部 EmpID。
	empID int64
	// workDate 是考勤日，yyyy-MM-dd。
	workDate string
}

// documentQuery 是一次单据批量读取的查询条件。
type documentQuery struct {
	// tenantIDs 是批内租户集合（去重）。
	tenantIDs []int
	// empIDs 是批内员工集合（去重）。
	empIDs []int64
	// from 是时间窗下界（左闭）：单据结束时间必须晚于它。
	from time.Time
	// to 是时间窗上界（右开）：单据开始时间必须早于它。
	to time.Time
}

// dailyStoreDAO 是 store 的数据库实现。
type dailyStoreDAO struct{}

// LoadFlows 按 record_id 集合读取打卡流水。
//
// record_id 上有唯一索引，IN 条件命中索引，一次查完整批。
func (dailyStoreDAO) LoadFlows(ctx context.Context, recordIDs []string) (map[string]*entity.Flow, error) {
	flows := make(map[string]*entity.Flow, len(recordIDs))
	if len(recordIDs) == 0 {
		return flows, nil
	}
	var rows []*entity.Flow
	if err := dao.Flow.Ctx(ctx).
		WhereIn(dao.Flow.Columns().RecordId, recordIDs).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取打卡流水失败")
	}
	for _, row := range rows {
		flows[row.RecordId] = row
	}
	return flows, nil
}

// LoadShifts 按 (app_id, shift_id) 集合读取班次镜像，含已标记删除的行（Unscoped，design D16）。
func (dailyStoreDAO) LoadShifts(ctx context.Context, keys []shiftKey) (map[shiftKey]*entity.Shift, error) {
	shifts := make(map[shiftKey]*entity.Shift, len(keys))
	if len(keys) == 0 {
		return shifts, nil
	}
	var (
		appIDs   = make([]string, 0, len(keys))
		shiftIDs = make([]string, 0, len(keys))
		seenApp  = make(map[string]struct{}, len(keys))
		seenID   = make(map[string]struct{}, len(keys))
	)
	for _, key := range keys {
		if _, ok := seenApp[key.appID]; !ok {
			seenApp[key.appID] = struct{}{}
			appIDs = append(appIDs, key.appID)
		}
		if _, ok := seenID[key.shiftID]; !ok {
			seenID[key.shiftID] = struct{}{}
			shiftIDs = append(shiftIDs, key.shiftID)
		}
	}
	var (
		cols = dao.Shift.Columns()
		rows []*entity.Shift
	)
	if err := dao.Shift.Ctx(ctx).
		Unscoped().
		WhereIn(cols.AppId, appIDs).
		WhereIn(cols.ShiftId, shiftIDs).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取班次镜像失败")
	}
	for _, row := range rows {
		shifts[shiftKey{appID: row.AppId, shiftID: row.ShiftId}] = row
	}
	return shifts, nil
}

// LoadDailies 按唯一键集合读取已有每日记录。
func (dailyStoreDAO) LoadDailies(ctx context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error) {
	dailies := make(map[dailyKey]*entity.Daily, len(keys))
	if len(keys) == 0 {
		return dailies, nil
	}
	var (
		tenantIDs = make([]int, 0, len(keys))
		empIDs    = make([]int64, 0, len(keys))
		dates     = make([]string, 0, len(keys))
		seen      = make(map[dailyKey]struct{}, len(keys))
	)
	for _, key := range keys {
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		tenantIDs = append(tenantIDs, key.tenantID)
		empIDs = append(empIDs, key.empID)
		dates = append(dates, key.workDate)
	}
	var (
		cols = dao.Daily.Columns()
		rows []*entity.Daily
	)
	if err := dao.Daily.Ctx(ctx).
		WhereIn(cols.TenantId, dedupeInts(tenantIDs)).
		WhereIn(cols.EmpId, dedupeInt64s(empIDs)).
		WhereIn(cols.WorkDate, dedupeStrings(dates)).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取已有每日考勤记录失败")
	}
	for _, row := range rows {
		dailies[dailyKey{
			tenantID: row.TenantId,
			empID:    row.EmpId,
			workDate: row.WorkDate.Format(dateLayout),
		}] = row
	}
	return dailies, nil
}

// LoadDocuments 读取批内员工在时间窗内、已通过的请假与弹性调休单据。
//
// 走 (tenant_id, emp_id, start_time) 复合索引；租户 × 员工是超集，调用方按员工在内存里再筛。
// 软删除由 GoFrame 自动处理（document 表有 deleted_at），这里不手写过滤条件。
func (dailyStoreDAO) LoadDocuments(ctx context.Context, query documentQuery) ([]*entity.Document, error) {
	var (
		cols = dao.Document.Columns()
		rows []*entity.Document
	)
	if len(query.tenantIDs) == 0 || len(query.empIDs) == 0 {
		return rows, nil
	}
	if err := dao.Document.Ctx(ctx).
		WhereIn(cols.TenantId, query.tenantIDs).
		WhereIn(cols.EmpId, query.empIDs).
		Where(cols.Status, int(docenum.DocStatusApproved)).
		WhereIn(cols.DocType, []int{int(docenum.DocTypeLeave), int(docenum.DocTypeFlexRest)}).
		WhereLT(cols.StartTime, query.to).
		WhereGT(cols.EndTime, query.from).
		OrderAsc(cols.StartTime).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取请假与弹性调休单据失败")
	}
	return rows, nil
}

// dedupeInts 返回去重后的整数切片，保持首次出现顺序。
func dedupeInts(values []int) []int {
	seen := make(map[int]struct{}, len(values))
	out := make([]int, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// dedupeInt64s 返回去重后的 int64 切片，保持首次出现顺序。
func dedupeInt64s(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// dedupeStrings 返回去重后的字符串切片，保持首次出现顺序。
func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
