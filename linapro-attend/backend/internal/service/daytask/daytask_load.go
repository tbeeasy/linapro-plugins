// 本文件实现考勤组镜像的读取、每日对账回填流水的读写，生产实现走 DAO。
//
// 只读未删除的镜像行（GoFrame 按 deleted_at 自动过滤）：本次同步里飞书没有再返回的考勤组已被
// 标记删除，不再枚举它的成员（design D16）。镜像表按应用归属、不分租户。
//
// 回填流水只用两类语句：一次去重查询列出未解析的飞书用户，每人一条带 tenant_id=0 AND emp_id=0
// 条件的 UPDATE（design D3「身份未解析的补救」）。两者都走 (tenant_id, emp_id, check_time) 索引，
// 平时扫出来为空。
//
// 手动重拉补拉的流水按 record_id 唯一键批量 INSERT ... ON CONFLICT DO NOTHING，已有的行（含事件落库的、
// 归属补写的）一律不动，重复执行结果不变。
package daytask

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// groupStoreDAO 是 store 的数据库实现。
type groupStoreDAO struct{}

// LoadGroups 读取未删除的考勤组镜像，按应用、考勤组 id 升序返回，保证枚举顺序稳定。
func (groupStoreDAO) LoadGroups(ctx context.Context, groupTypes []int) ([]*entity.Group, error) {
	var (
		cols  = dao.Group.Columns()
		model = dao.Group.Ctx(ctx)
		rows  []*entity.Group
	)
	if len(groupTypes) > 0 {
		model = model.WhereIn(cols.GroupType, groupTypes)
	}
	if err := model.OrderAsc(cols.AppId).OrderAsc(cols.GroupId).Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取考勤组镜像失败")
	}
	return rows, nil
}

// flowStoreDAO 是 flowStore 的数据库实现。
type flowStoreDAO struct{}

// unresolvedFlowUserRow 是未解析流水去重查询的结果行。
type unresolvedFlowUserRow struct {
	// AppId 是推送流水的飞书应用 app_id。
	AppId string `orm:"app_id"`
	// LarkUserId 是飞书 user_id。
	LarkUserId string `orm:"lark_user_id"`
}

// ListUnresolvedFlowUsers 一次查询列出 since 之后 tenant_id=0 且 emp_id=0 的流水涉及的飞书用户。
func (flowStoreDAO) ListUnresolvedFlowUsers(ctx context.Context, since time.Time) ([]flowUser, error) {
	var (
		cols = dao.Flow.Columns()
		rows []unresolvedFlowUserRow
	)
	if err := dao.Flow.Ctx(ctx).
		Fields(cols.AppId, cols.LarkUserId).
		Distinct().
		Where(do.Flow{TenantId: 0, EmpId: 0}).
		WhereGTE(cols.CheckTime, since).
		WhereNot(cols.LarkUserId, "").
		OrderAsc(cols.AppId).
		OrderAsc(cols.LarkUserId).
		Scan(&rows); err != nil {
		return nil, gerror.Wrap(err, "读取未解析员工的打卡流水失败")
	}
	users := make([]flowUser, 0, len(rows))
	for _, row := range rows {
		users = append(users, flowUser{appID: row.AppId, larkUserID: row.LarkUserId})
	}
	return users, nil
}

// BackfillFlowEmployee 用一条带 tenant_id=0 AND emp_id=0 条件的 UPDATE 回填一名飞书用户的流水。
func (flowStoreDAO) BackfillFlowEmployee(
	ctx context.Context, user flowUser, emp Employee, since time.Time,
) (int, error) {
	cols := dao.Flow.Columns()
	result, err := dao.Flow.Ctx(ctx).
		Data(&do.Flow{EmpId: emp.EmpID, TenantId: emp.TenantID}).
		Where(do.Flow{AppId: user.appID, LarkUserId: user.larkUserID, TenantId: 0, EmpId: 0}).
		WhereGTE(cols.CheckTime, since).
		Update()
	if err != nil {
		return 0, gerror.Wrapf(err, "回填打卡流水员工失败（app_id=%s user_id=%s）", user.appID, user.larkUserID)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, gerror.Wrapf(err, "读取打卡流水回填结果失败（app_id=%s user_id=%s）", user.appID, user.larkUserID)
	}
	return int(affected), nil
}

// flowInsertBatch 是补拉流水单条 INSERT 语句携带的最大行数：一批 50 人 × 31 天的流水通常几千行，
// 按 500 行一句拆开，避免单句参数过多。
const flowInsertBatch = 500

// InsertFlowsIgnore 批量写入流水，record_id 冲突的行跳过，返回新写入的行数。
func (flowStoreDAO) InsertFlowsIgnore(ctx context.Context, rows []*do.Flow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	result, err := dao.Flow.Ctx(ctx).Data(rows).Batch(flowInsertBatch).InsertIgnore()
	if err != nil {
		return 0, gerror.Wrap(err, "补拉打卡流水入库失败")
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, gerror.Wrap(err, "读取补拉打卡流水入库结果失败")
	}
	return int(affected), nil
}
