// 本文件实现考勤组与班次镜像的同步：逐应用拉取（单接口失败只重试该接口）、批量 upsert、
// 标记删除本次未出现的行。
//
// 写入策略（design D16）：
//   - 每个应用一次事务：先批量 upsert 考勤组与班次（显式冲突更新列表，同时清空 deleted_at），再把该应用下本次
//     没有出现的行标记删除；标记删除走 GoFrame 软删除（表有 deleted_at，Delete 自动转为
//     UPDATE deleted_at 且只命中未删除行），此前已标记的行保留原删除时间；
//   - 禁止逐行先查再写，禁止在循环里开事务；
//   - 拉取失败的部分整体跳过：不 upsert、也不标记删除，避免把临时故障当成「飞书侧全删了」。
package shiftsync

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
)

// groupPart 是本次要写入的考勤组部分；为 nil 表示考勤组列表拉取失败、整部分跳过。
type groupPart struct {
	// rows 是拿到详情、要 upsert 的考勤组。
	rows []*groupRow
	// keepIDs 是不得标记删除的考勤组 id：列表里出现的全部 id，含详情拉取失败的组
	// （详情失败只说明这次没拿到最新配置，不说明飞书侧已删除，沿用已有镜像）。
	keepIDs []string
}

// shiftPart 是本次要写入的班次部分；为 nil 表示班次列表拉取失败、整部分跳过。
type shiftPart struct {
	// rows 是要 upsert 的班次，同时也是不得标记删除的集合。
	rows []*shiftRow
}

// 镜像 upsert 的冲突更新列表（ON CONFLICT ... DO UPDATE SET）。
//
// 不能用 GoFrame 默认的「按写入列逐列 EXCLUDED」：DO 的 nil 字段不进列清单，deleted_at 就不会被清空，
// 复活的行仍带着旧的删除标记。因此显式列出全部业务列，并把 deleted_at 置为 NULL；与表结构的一致性
// 由 shiftsync_run_test.go 的双向断言守护，新增列时必须同步这里。
var (
	// groupUpsertSet 是考勤组镜像的冲突更新列表。
	groupUpsertSet = upsertSet(
		dao.Group.Columns().AppId,
		dao.Group.Columns().GroupId,
		dao.Group.Columns().GroupName,
		dao.Group.Columns().GroupType,
		dao.Group.Columns().PunchDayShiftIds,
		dao.Group.Columns().AllowRemedy,
		dao.Group.Columns().RemedyLimitCount,
		dao.Group.Columns().RemedyDateNum,
		dao.Group.Columns().AllowFieldPunch,
		dao.Group.Columns().FieldPunchNeedApproval,
		dao.Group.Columns().NeedPunchMemberCount,
		dao.Group.Columns().SyncedAt,
		dao.Group.Columns().UpdatedAt,
	)
	// shiftUpsertSet 是班次镜像的冲突更新列表。
	shiftUpsertSet = upsertSet(
		dao.Shift.Columns().AppId,
		dao.Shift.Columns().ShiftId,
		dao.Shift.Columns().ShiftName,
		dao.Shift.Columns().OnTime,
		dao.Shift.Columns().OffTime,
		dao.Shift.Columns().OnMinutes,
		dao.Shift.Columns().OffMinutes,
		dao.Shift.Columns().OnAdvanceMinutes,
		dao.Shift.Columns().OffDelayMinutes,
		dao.Shift.Columns().LateMinutesAsLate,
		dao.Shift.Columns().LateMinutesAsSeriousLate,
		dao.Shift.Columns().LateMinutesAsLack,
		dao.Shift.Columns().EarlyMinutesAsEarly,
		dao.Shift.Columns().EarlyMinutesAsLack,
		dao.Shift.Columns().IsFlexible,
		dao.Shift.Columns().FlexibleMinutes,
		dao.Shift.Columns().RestSegments,
		dao.Shift.Columns().LateOffLateOnRule,
		dao.Shift.Columns().SyncedAt,
		dao.Shift.Columns().UpdatedAt,
	)
)

// deletedAtColumn 是镜像表的软删除列名（两张表同名）。
var deletedAtColumn = dao.Shift.Columns().DeletedAt

// upsertSet 把列名拼成「"列"=EXCLUDED."列"」的更新列表，并追加「"deleted_at"=NULL」清空删除标记。
func upsertSet(columns ...string) string {
	parts := make([]string, 0, len(columns)+1)
	for _, column := range columns {
		parts = append(parts, `"`+column+`"=EXCLUDED."`+column+`"`)
	}
	parts = append(parts, `"`+deletedAtColumn+`"=NULL`)
	return strings.Join(parts, ", ")
}

// mirrorWriteResult 是一次镜像写入新标记删除的行数。
type mirrorWriteResult struct {
	// groupDeleted 是新标记删除的考勤组数。
	groupDeleted int64
	// shiftDeleted 是新标记删除的班次数。
	shiftDeleted int64
}

// Run 同步配置中全部应用的考勤组与班次。
func (s *serviceImpl) Run(ctx context.Context) (*RunResult, error) {
	apps := s.lark.Apps()
	if len(apps) == 0 {
		return nil, bizerrNewSyncFailed("没有配置任何飞书考勤应用（plugin.linapro-attend.lark_apps）")
	}
	result := &RunResult{Apps: make([]AppResult, 0, len(apps))}
	for _, app := range apps {
		appResult := s.runApp(ctx, app.AppID, app.Name)
		result.Apps = append(result.Apps, appResult)
		if len(appResult.Skipped) > 0 {
			s.alert.Notify(ctx, opsalert.KindMirrorSyncSkipped, fmt.Sprintf(
				"应用=%s 跳过 %d 项：%s", app.AppID, len(appResult.Skipped), strings.Join(appResult.Skipped, "；")))
		}
		if appResult.Err != nil {
			logger.Errorf(ctx, "linapro-attend：应用 %s 考勤组/班次同步失败：%v", app.AppID, appResult.Err)
			continue
		}
		logger.Infof(ctx, "linapro-attend：应用 %s 同步完成 考勤组=%d 班次=%d 新标记删除考勤组=%d 班次=%d 跳过=%d",
			app.AppID, appResult.GroupCount, appResult.ShiftCount,
			appResult.GroupDeleted, appResult.ShiftDeleted, len(appResult.Skipped))
	}
	if !result.Succeeded() {
		return result, bizerrNewSyncFailed("全部飞书应用的考勤组/班次同步均失败")
	}
	return result, nil
}

// runApp 同步单个应用。考勤组与班次两部分互不牵连：一部分拉取失败只跳过该部分。
func (s *serviceImpl) runApp(ctx context.Context, appID, appName string) AppResult {
	result := AppResult{AppID: appID, AppName: appName}

	groups := s.fetchGroups(ctx, appID, &result)
	shifts := s.fetchShifts(ctx, appID, &result)
	if groups == nil && shifts == nil {
		result.Err = gerror.Newf("考勤组列表与班次列表均拉取失败：%s", strings.Join(result.Skipped, "；"))
		return result
	}

	written, err := writeAppMirror(ctx, appID, groups, shifts, time.Now())
	if err != nil {
		result.Err = gerror.Wrap(err, "写入考勤组/班次镜像失败")
		return result
	}
	if groups != nil {
		result.GroupCount = len(groups.rows)
	}
	if shifts != nil {
		result.ShiftCount = len(shifts.rows)
	}
	result.GroupDeleted = int(written.groupDeleted)
	result.ShiftDeleted = int(written.shiftDeleted)
	return result
}

// fetchGroups 拉取考勤组列表与各组详情；列表重试用尽时返回 nil 并记入 result.Skipped。
//
// 列表接口只给 id 与名称，其余配置（组类型、补卡、外勤、需打卡人数）必须逐组查详情。
// 组数量是几十量级的小常量，逐组查询是飞书接口的固有限制，不是可以合并的 N+1 数据库查询；
// 单个组详情重试用尽只跳过该组（保留已有镜像、不标记删除），不影响其他组。
func (s *serviceImpl) fetchGroups(ctx context.Context, appID string, result *AppResult) *groupPart {
	metas, err := withRetry(ctx, s.retryDelay, "考勤组列表", appID, func(ctx context.Context) ([]larkattend.GroupMeta, error) {
		return s.lark.ListGroups(ctx, appID)
	})
	if err != nil {
		result.Skipped = append(result.Skipped, fmt.Sprintf("考勤组列表：%v", err))
		return nil
	}
	part := &groupPart{
		rows:    make([]*groupRow, 0, len(metas)),
		keepIDs: make([]string, 0, len(metas)),
	}
	for _, meta := range metas {
		part.keepIDs = append(part.keepIDs, meta.GroupID)
		detail, detailErr := withRetry(ctx, s.retryDelay, "考勤组详情 "+meta.GroupID, appID,
			func(ctx context.Context) (*larkattend.GroupDetail, error) {
				return s.lark.GetGroup(ctx, appID, meta.GroupID)
			})
		if detailErr != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("考勤组 %s 详情：%v", meta.GroupID, detailErr))
			continue
		}
		part.rows = append(part.rows, toGroupRow(appID, detail))
	}
	return part
}

// fetchShifts 拉取班次列表；重试用尽时返回 nil 并记入 result.Skipped。
func (s *serviceImpl) fetchShifts(ctx context.Context, appID string, result *AppResult) *shiftPart {
	shifts, err := withRetry(ctx, s.retryDelay, "班次列表", appID, func(ctx context.Context) ([]larkattend.Shift, error) {
		return s.lark.ListShifts(ctx, appID)
	})
	if err != nil {
		result.Skipped = append(result.Skipped, fmt.Sprintf("班次列表：%v", err))
		return nil
	}
	return &shiftPart{rows: buildShiftRows(appID, shifts)}
}

// withRetry 调用一次飞书接口，失败后按固定间隔最多重试 retryTimes 次，返回最后一次的结果。
//
// 只重试传入的这一个接口；等待期间 ctx 取消时立即返回最后一次的错误。label 只用于日志。
func withRetry[T any](
	ctx context.Context, delay time.Duration, label, appID string, call func(context.Context) (T, error),
) (T, error) {
	value, err := call(ctx)
	for attempt := 1; err != nil && attempt <= retryTimes; attempt++ {
		logger.Warningf(ctx, "linapro-attend：应用 %s %s 拉取失败，%s 后第 %d 次重试：%v",
			appID, label, delay, attempt, err)
		if waitErr := sleepContext(ctx, delay); waitErr != nil {
			return value, gerror.Wrapf(err, "等待重试时已取消（%v）", waitErr)
		}
		value, err = call(ctx)
	}
	return value, err
}

// sleepContext 等待 delay；ctx 先结束时返回 ctx 的错误。
func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// writeAppMirror 在一个事务内完成「批量 upsert + 标记删除本次未出现的行」。
//
// 为 nil 的部分既不写入也不标记删除。
func writeAppMirror(
	ctx context.Context, appID string, groups *groupPart, shifts *shiftPart, syncedAt time.Time,
) (mirrorWriteResult, error) {
	var written mirrorWriteResult
	err := dao.Shift.Transaction(ctx, func(ctx context.Context, _ gdb.TX) error {
		var err error
		if groups != nil {
			if written.groupDeleted, err = writeGroups(ctx, appID, groups, syncedAt); err != nil {
				return err
			}
		}
		if shifts != nil {
			if written.shiftDeleted, err = writeShifts(ctx, appID, shifts, syncedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return mirrorWriteResult{}, err
	}
	return written, nil
}

// writeGroups 批量 upsert 考勤组并标记删除该应用下不在 keepIDs 里的组，返回新标记删除的行数。
func writeGroups(ctx context.Context, appID string, part *groupPart, syncedAt time.Time) (int64, error) {
	cols := dao.Group.Columns()
	if len(part.rows) > 0 {
		if _, err := dao.Group.Ctx(ctx).
			OnConflict(cols.AppId, cols.GroupId).
			OnDuplicate(gdb.Raw(groupUpsertSet)).
			Save(groupRowsToDo(part.rows, syncedAt)); err != nil {
			return 0, gerror.Wrap(err, "批量写入考勤组镜像失败")
		}
	}
	model := dao.Group.Ctx(ctx).Where(cols.AppId, appID)
	if len(part.keepIDs) > 0 {
		model = model.WhereNotIn(cols.GroupId, part.keepIDs)
	}
	deleted, err := model.Delete()
	if err != nil {
		return 0, gerror.Wrap(err, "标记删除失效考勤组镜像失败")
	}
	return rowsAffected(deleted), nil
}

// writeShifts 批量 upsert 班次并标记删除该应用下本次未出现的班次，返回新标记删除的行数。
func writeShifts(ctx context.Context, appID string, part *shiftPart, syncedAt time.Time) (int64, error) {
	cols := dao.Shift.Columns()
	if len(part.rows) > 0 {
		if _, err := dao.Shift.Ctx(ctx).
			OnConflict(cols.AppId, cols.ShiftId).
			OnDuplicate(gdb.Raw(shiftUpsertSet)).
			Save(shiftRowsToDo(part.rows, syncedAt)); err != nil {
			return 0, gerror.Wrap(err, "批量写入班次镜像失败")
		}
	}
	model := dao.Shift.Ctx(ctx).Where(cols.AppId, appID)
	if keepIDs := shiftIDs(part.rows); len(keepIDs) > 0 {
		model = model.WhereNotIn(cols.ShiftId, keepIDs)
	}
	deleted, err := model.Delete()
	if err != nil {
		return 0, gerror.Wrap(err, "标记删除失效班次镜像失败")
	}
	return rowsAffected(deleted), nil
}

// rowsAffected 取影响行数；取不到时按 0 计（标记已生效，行数只用于展示与日志）。
func rowsAffected(result interface{ RowsAffected() (int64, error) }) int64 {
	affected, err := result.RowsAffected()
	if err != nil {
		return 0
	}
	return affected
}

// shiftIDs 取出待保留的班次 id。
func shiftIDs(rows []*shiftRow) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ShiftID)
	}
	return ids
}
