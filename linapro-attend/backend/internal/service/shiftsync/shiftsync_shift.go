// 本文件实现班次镜像的单条补拉：先查镜像，镜像没有就按 id 调飞书班次详情，写进镜像后返回。
//
// 存在的理由（design D22「四个共用函数」①、spec「排班的三种状态」）：HR 当天新建的班次还没被
// 每日同步拉进镜像时，排班给出的 shift_id 就查不到详情。旧做法是写一条「有班次 id、没有班次快照」
// 的每日记录等对账，这种记录没有打卡窗口、永远无法结算；现在改为当场补拉，补不到就不建、不改。
package shiftsync

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/logger"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// LoadShift 按 id 取班次：先查镜像，镜像没有就按 id 调飞书班次详情补进镜像再返回。
//
// 读到的是镜像行（含已软删除标记的历史行，见 design D16 的读取口径），因此「HR 删掉班次后
// 历史每日记录仍能按原定义重算」不依赖飞书接口还查得到。
func (s *serviceImpl) LoadShift(ctx context.Context, appID, shiftID string) (*entity.Shift, error) {
	if appID == "" || shiftID == "" {
		return nil, gerror.New("linapro-attend：按 id 取班次需要 app_id 与 shift_id")
	}
	existing, err := findShift(ctx, appID, shiftID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	shift, err := s.lark.GetShift(ctx, appID, shiftID)
	if err != nil {
		return nil, gerror.Wrapf(err, "按 id 补拉飞书班次失败（app_id=%s shift_id=%s）", appID, shiftID)
	}
	row := toShiftRow(appID, *shift)
	syncedAt := time.Now()
	if _, err = dao.Shift.Ctx(ctx).
		OnConflict(dao.Shift.Columns().AppId, dao.Shift.Columns().ShiftId).
		OnDuplicate(gdb.Raw(shiftUpsertSet)).
		Save(shiftRowsToDo([]*shiftRow{row}, syncedAt)); err != nil {
		return nil, gerror.Wrapf(err, "补拉到的班次写入镜像失败（app_id=%s shift_id=%s）", appID, shiftID)
	}
	logger.Infof(ctx, "linapro-attend：班次镜像缺行，已按 id 补拉 app_id=%s shift_id=%s 班次名=%s",
		appID, shiftID, row.ShiftName)

	// 补拉成功后重新读镜像：写进去的是同一份投影，但以库里的行为准（避免两处投影口径分叉）。
	stored, err := findShift(ctx, appID, shiftID)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return shiftRowToEntity(row, syncedAt), nil
	}
	return stored, nil
}

// findShift 按 (app_id, shift_id) 读取班次镜像；没有该行时返回 nil。
//
// 按 id 取详情不过滤 deleted_at（design D16）：已被标记删除的班次仍可能被每日记录引用。
func findShift(ctx context.Context, appID, shiftID string) (*entity.Shift, error) {
	var (
		cols = dao.Shift.Columns()
		rows []*entity.Shift
	)
	if err := dao.Shift.Ctx(ctx).
		Unscoped().
		Where(cols.AppId, appID).
		Where(cols.ShiftId, shiftID).
		Limit(1).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取班次镜像失败")
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

// shiftRowToEntity 把待写入的班次行投影为镜像行，用于写入后取不到镜像时直接返回。
func shiftRowToEntity(row *shiftRow, syncedAt time.Time) *entity.Shift {
	stored := syncedAt
	return &entity.Shift{
		AppId:                    row.AppID,
		ShiftId:                  row.ShiftID,
		ShiftName:                row.ShiftName,
		OnTime:                   row.OnTime,
		OffTime:                  row.OffTime,
		OnMinutes:                row.OnMinutes,
		OffMinutes:               row.OffMinutes,
		OnAdvanceMinutes:         row.OnAdvanceMinutes,
		OffDelayMinutes:          row.OffDelayMinutes,
		LateMinutesAsLate:        row.LateMinutesAsLate,
		LateMinutesAsSeriousLate: row.LateMinutesAsSeriousLate,
		LateMinutesAsLack:        row.LateMinutesAsLack,
		EarlyMinutesAsEarly:      row.EarlyMinutesAsEarly,
		EarlyMinutesAsLack:       row.EarlyMinutesAsLack,
		IsFlexible:               row.IsFlexible,
		FlexibleMinutes:          row.FlexibleMinutes,
		RestSegments:             row.RestSegments,
		LateOffLateOnRule:        row.LateOffLateOnRule,
		SyncedAt:                 &stored,
	}
}
