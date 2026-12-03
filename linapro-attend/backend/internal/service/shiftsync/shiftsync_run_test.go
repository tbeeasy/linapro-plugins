// 本文件是考勤组与班次镜像同步（shiftsync_run.go）的数据库集成测试：连真实 PostgreSQL
// （LINA_TEST_DATABASE_DSN，未设置时用本地开发库），按安装 SQL 建表。
//
// 覆盖 design D16 的写入语义：飞书本次未返回的行只标记 deleted_at、不硬删；再次出现时清空
// deleted_at（复活）；重复同步幂等；某个接口失败只重试该接口，重试用尽跳过该部分并告警，
// 被跳过部分的已有镜像保持不动；按 id 取班次（LoadShift）能取到已标记删除的行。
//
// 为什么要连库：软删除与复活依赖 GoFrame 对 deleted_at 的自动处理和 ON CONFLICT 的列清单，
// 替身只能断言调用次数，断不出 SQL 实际写了什么。
package shiftsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gogf/gf/v2/frame/g"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/larkcfg"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// fakeLark 是 larksvc.Service 的替身：返回可变的考勤组与班次，并按调用键注入失败。
//
// 调用键：groups（考勤组列表）、group:<id>（考勤组详情）、shifts（班次列表）、shift:<id>（班次详情）。
type fakeLark struct {
	appID   string
	groups  []larkattend.GroupMeta
	details map[string]*larkattend.GroupDetail
	shifts  []larkattend.Shift
	// failures 是各调用键剩余的失败次数；大于 0 时本次调用失败并减一。
	failures map[string]int
	// calls 记录各调用键的调用次数。
	calls map[string]int
}

// newFakeLark 构造只配置一个应用的替身。
func newFakeLark(appID string) *fakeLark {
	return &fakeLark{
		appID:    appID,
		details:  map[string]*larkattend.GroupDetail{},
		failures: map[string]int{},
		calls:    map[string]int{},
	}
}

// setGroups 设置本次飞书返回的考勤组（列表与详情一致）。
func (f *fakeLark) setGroups(names map[string]string) {
	f.groups = f.groups[:0]
	f.details = map[string]*larkattend.GroupDetail{}
	for id, name := range names {
		f.groups = append(f.groups, larkattend.GroupMeta{GroupID: id, GroupName: name})
		f.details[id] = &larkattend.GroupDetail{GroupID: id, GroupName: name, GroupType: 2}
	}
}

// setShifts 设置本次飞书返回的班次。
func (f *fakeLark) setShifts(names map[string]string) {
	f.shifts = f.shifts[:0]
	for id, name := range names {
		f.shifts = append(f.shifts, larkattend.Shift{
			ShiftID:        id,
			ShiftName:      name,
			PunchTimeRules: []larkattend.PunchTimeRule{{OnTime: "09:30", OffTime: "18:30"}},
		})
	}
}

// hit 记录一次调用，并按 failures 决定本次是否失败。
func (f *fakeLark) hit(key string) error {
	f.calls[key]++
	if f.failures[key] > 0 {
		f.failures[key]--
		return errors.New("模拟飞书接口失败：" + key)
	}
	return nil
}

// Apps 返回唯一的测试应用。
func (f *fakeLark) Apps() []larkcfg.App {
	return []larkcfg.App{{AppID: f.appID, Name: "测试应用"}}
}

// ListGroups 返回考勤组列表。
func (f *fakeLark) ListGroups(context.Context, string) ([]larkattend.GroupMeta, error) {
	if err := f.hit("groups"); err != nil {
		return nil, err
	}
	return append([]larkattend.GroupMeta(nil), f.groups...), nil
}

// GetGroup 返回考勤组详情。
func (f *fakeLark) GetGroup(_ context.Context, _ string, groupID string) (*larkattend.GroupDetail, error) {
	if err := f.hit("group:" + groupID); err != nil {
		return nil, err
	}
	detail := *f.details[groupID]
	return &detail, nil
}

// ListShifts 返回班次列表。
func (f *fakeLark) ListShifts(context.Context, string) ([]larkattend.Shift, error) {
	if err := f.hit("shifts"); err != nil {
		return nil, err
	}
	return append([]larkattend.Shift(nil), f.shifts...), nil
}

// ListGroupMembers 本测试不涉及成员查询。
func (f *fakeLark) ListGroupMembers(
	context.Context, string, string, larkattend.MemberClockType,
) ([]string, error) {
	return nil, nil
}

// GetShift 按 id 返回班次。
func (f *fakeLark) GetShift(_ context.Context, _ string, shiftID string) (*larkattend.Shift, error) {
	if err := f.hit("shift:" + shiftID); err != nil {
		return nil, err
	}
	for _, shift := range f.shifts {
		if shift.ShiftID == shiftID {
			copied := shift
			return &copied, nil
		}
	}
	return nil, errors.New("飞书侧没有该班次")
}

// QueryUserTasks 本组件不调用。
func (f *fakeLark) QueryUserTasks(context.Context, string, []string, int, int) (*larkattend.UserTaskQueryResult, error) {
	return nil, errors.New("不应调用")
}

// QueryUserDailyShifts 本组件不调用。
func (f *fakeLark) QueryUserDailyShifts(context.Context, string, []string, int, int) ([]larkattend.UserDailyShift, error) {
	return nil, errors.New("不应调用")
}

// QueryUserFlows 本组件不调用。
func (f *fakeLark) QueryUserFlows(context.Context, string, []string, int64, int64) ([]larkattend.UserFlow, error) {
	return nil, errors.New("不应调用")
}

// fakeAlert 记录告警。
type fakeAlert struct {
	kinds   []opsalert.Kind
	details []string
}

// Notify 记录一条告警。
func (a *fakeAlert) Notify(_ context.Context, kind opsalert.Kind, detail string) {
	a.kinds = append(a.kinds, kind)
	a.details = append(a.details, detail)
}

// setupSyncTest 准备数据库并返回本用例专用的 app_id；用例结束时硬删该应用的镜像行。
//
// 镜像表没有 tenant_id，按随机 app_id 隔离；软删除表用原生 DELETE 才是硬删。
func setupSyncTest(t *testing.T) (context.Context, string) {
	t.Helper()
	ctx := testdb.Setup(t)
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成测试应用 id 失败：%v", err)
	}
	appID := "ut-sync-" + hex.EncodeToString(buf)
	t.Cleanup(func() {
		for _, table := range []string{"plugin_linapro_attend_group", "plugin_linapro_attend_shift"} {
			if _, err := g.DB().Exec(ctx, "DELETE FROM "+table+" WHERE app_id = $1", appID); err != nil {
				t.Errorf("清理 %s 测试数据失败：%v", table, err)
			}
		}
	})
	return ctx, appID
}

// newTestService 构造不等待重试间隔的同步服务。
func newTestService(lark *fakeLark, alert *fakeAlert) *serviceImpl {
	return &serviceImpl{lark: lark, alert: alert, retryDelay: 0}
}

// allShifts 读取该应用全部班次镜像（含已标记删除），以 shift_id 为键。
func allShifts(t *testing.T, ctx context.Context, appID string) map[string]*entity.Shift {
	t.Helper()
	var rows []*entity.Shift
	if err := dao.Shift.Ctx(ctx).Unscoped().Where(dao.Shift.Columns().AppId, appID).Scan(&rows); err != nil {
		t.Fatalf("读取班次镜像失败：%v", err)
	}
	out := make(map[string]*entity.Shift, len(rows))
	for _, row := range rows {
		out[row.ShiftId] = row
	}
	return out
}

// allGroups 读取该应用全部考勤组镜像（含已标记删除），以 group_id 为键。
func allGroups(t *testing.T, ctx context.Context, appID string) map[string]*entity.Group {
	t.Helper()
	var rows []*entity.Group
	if err := dao.Group.Ctx(ctx).Unscoped().Where(dao.Group.Columns().AppId, appID).Scan(&rows); err != nil {
		t.Fatalf("读取考勤组镜像失败：%v", err)
	}
	out := make(map[string]*entity.Group, len(rows))
	for _, row := range rows {
		out[row.GroupId] = row
	}
	return out
}

// listedShiftIDs 按列表口径（GoFrame 自动过滤 deleted_at）读取该应用的班次 id。
func listedShiftIDs(t *testing.T, ctx context.Context, appID string) map[string]bool {
	t.Helper()
	var rows []*entity.Shift
	if err := dao.Shift.Ctx(ctx).Where(dao.Shift.Columns().AppId, appID).Scan(&rows); err != nil {
		t.Fatalf("按列表口径读取班次镜像失败：%v", err)
	}
	out := make(map[string]bool, len(rows))
	for _, row := range rows {
		out[row.ShiftId] = true
	}
	return out
}

// runOnce 执行一次同步并返回唯一应用的结果。
func runOnce(t *testing.T, ctx context.Context, svc *serviceImpl) AppResult {
	t.Helper()
	result, err := svc.Run(ctx)
	if err != nil {
		t.Fatalf("同步失败：%v", err)
	}
	if len(result.Apps) != 1 {
		t.Fatalf("应只有一个应用的结果，实际 %d", len(result.Apps))
	}
	return result.Apps[0]
}

// TestRunSoftDeletesMissingRows 校验飞书本次未返回的考勤组与班次只标记 deleted_at、行仍在，
// 列表口径看不到它们；其余行保持未删除。
func TestRunSoftDeletesMissingRows(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	svc := newTestService(lark, &fakeAlert{})

	lark.setGroups(map[string]string{"g1": "客服组", "g2": "主播组"})
	lark.setShifts(map[string]string{"s1": "早班", "s2": "夜班"})
	runOnce(t, ctx, svc)

	lark.setGroups(map[string]string{"g1": "客服组"})
	lark.setShifts(map[string]string{"s1": "早班"})
	app := runOnce(t, ctx, svc)
	if app.GroupDeleted != 1 || app.ShiftDeleted != 1 {
		t.Fatalf("应新标记删除 1 个考勤组与 1 个班次，实际 group=%d shift=%d", app.GroupDeleted, app.ShiftDeleted)
	}

	shifts := allShifts(t, ctx, appID)
	if shifts["s2"] == nil {
		t.Fatal("飞书侧已不存在的班次不应被硬删")
	}
	if shifts["s2"].DeletedAt == nil {
		t.Error("飞书侧已不存在的班次应标记 deleted_at")
	}
	if shifts["s1"] == nil || shifts["s1"].DeletedAt != nil {
		t.Errorf("仍存在的班次不应被标记删除：%+v", shifts["s1"])
	}
	groups := allGroups(t, ctx, appID)
	if groups["g2"] == nil || groups["g2"].DeletedAt == nil {
		t.Errorf("飞书侧已不存在的考勤组应保留行并标记 deleted_at：%+v", groups["g2"])
	}
	if groups["g1"] == nil || groups["g1"].DeletedAt != nil {
		t.Errorf("仍存在的考勤组不应被标记删除：%+v", groups["g1"])
	}

	listed := listedShiftIDs(t, ctx, appID)
	if !listed["s1"] || listed["s2"] {
		t.Errorf("列表口径应只含未删除的班次，实际 %v", listed)
	}
}

// TestRunRevivesReappearedRows 校验被标记删除的行再次出现时清空 deleted_at，并更新为飞书最新内容。
func TestRunRevivesReappearedRows(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	svc := newTestService(lark, &fakeAlert{})

	lark.setGroups(map[string]string{"g1": "客服组", "g2": "主播组"})
	lark.setShifts(map[string]string{"s1": "早班", "s2": "夜班"})
	runOnce(t, ctx, svc)
	lark.setGroups(map[string]string{"g1": "客服组"})
	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)
	if allShifts(t, ctx, appID)["s2"].DeletedAt == nil {
		t.Fatal("前置条件：s2 应已被标记删除")
	}

	lark.setGroups(map[string]string{"g1": "客服组", "g2": "主播组（改名）"})
	lark.setShifts(map[string]string{"s1": "早班", "s2": "夜班（改）"})
	runOnce(t, ctx, svc)

	shift := allShifts(t, ctx, appID)["s2"]
	if shift.DeletedAt != nil {
		t.Errorf("再次出现的班次应清空 deleted_at，实际 %v", shift.DeletedAt)
	}
	if shift.ShiftName != "夜班（改）" {
		t.Errorf("复活的班次应更新为飞书最新内容，实际 %q", shift.ShiftName)
	}
	group := allGroups(t, ctx, appID)["g2"]
	if group.DeletedAt != nil || group.GroupName != "主播组（改名）" {
		t.Errorf("再次出现的考勤组应清空 deleted_at 并更新内容：%+v", group)
	}
	if listed := listedShiftIDs(t, ctx, appID); !listed["s2"] {
		t.Errorf("复活的班次应重新出现在列表口径里，实际 %v", listed)
	}
}

// TestRunIsIdempotent 校验同一份飞书数据重复同步：行数与主键不变、不产生删除标记；
// 已标记删除的行在后续同步中保留原删除时间，也不重复计数。
func TestRunIsIdempotent(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	svc := newTestService(lark, &fakeAlert{})

	lark.setGroups(map[string]string{"g1": "客服组"})
	lark.setShifts(map[string]string{"s1": "早班", "s2": "夜班"})
	runOnce(t, ctx, svc)
	first := allShifts(t, ctx, appID)

	app := runOnce(t, ctx, svc)
	second := allShifts(t, ctx, appID)
	if len(second) != 2 || app.ShiftDeleted != 0 || app.GroupDeleted != 0 {
		t.Fatalf("重复同步不应新增或删除行：行数=%d 结果=%+v", len(second), app)
	}
	for id, row := range second {
		if row.Id != first[id].Id || row.DeletedAt != nil {
			t.Errorf("班次 %s 重复同步后主键或删除标记变化：前 %+v 后 %+v", id, first[id], row)
		}
	}
	if n := len(allGroups(t, ctx, appID)); n != 1 {
		t.Errorf("考勤组重复同步后应仍为 1 行，实际 %d", n)
	}

	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)
	deletedAt := allShifts(t, ctx, appID)["s2"].DeletedAt
	app = runOnce(t, ctx, svc)
	if app.ShiftDeleted != 0 {
		t.Errorf("已标记删除的行不应重复计数，实际 %d", app.ShiftDeleted)
	}
	if again := allShifts(t, ctx, appID)["s2"].DeletedAt; again == nil || !again.Equal(*deletedAt) {
		t.Errorf("已标记删除的行应保留原删除时间：前 %v 后 %v", deletedAt, again)
	}
}

// TestRunRetriesOnlyFailingCall 校验某个接口失败只重试它自己：班次列表前两次失败、第三次成功时，
// 班次列表共调用 3 次，考勤组列表与详情各只调用 1 次，结果无跳过、不告警。
func TestRunRetriesOnlyFailingCall(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	alert := &fakeAlert{}
	svc := newTestService(lark, alert)

	lark.setGroups(map[string]string{"g1": "客服组"})
	lark.setShifts(map[string]string{"s1": "早班"})
	lark.failures["shifts"] = 2
	app := runOnce(t, ctx, svc)

	if lark.calls["shifts"] != 3 {
		t.Errorf("班次列表应调用 3 次（失败 2 次后成功），实际 %d", lark.calls["shifts"])
	}
	if lark.calls["groups"] != 1 || lark.calls["group:g1"] != 1 {
		t.Errorf("考勤组接口不应被连带重试：%v", lark.calls)
	}
	if len(app.Skipped) != 0 || app.Err != nil || len(alert.kinds) != 0 {
		t.Errorf("重试成功不应跳过或告警：结果=%+v 告警=%v", app, alert.kinds)
	}
	if allShifts(t, ctx, appID)["s1"] == nil {
		t.Error("重试成功后班次应写入镜像")
	}
}

// TestRunSkipsExhaustedPart 校验重试用尽后只跳过该部分：班次列表一直失败时共调用 4 次（首次 + 3 次重试），
// 已有班次镜像不被标记删除，考勤组照常写入，应用不算失败并发一条告警。
func TestRunSkipsExhaustedPart(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	alert := &fakeAlert{}
	svc := newTestService(lark, alert)

	lark.setGroups(map[string]string{"g1": "客服组"})
	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)

	lark.setGroups(map[string]string{"g1": "客服组", "g2": "主播组"})
	lark.setShifts(nil)
	lark.failures["shifts"] = 100
	app := runOnce(t, ctx, svc)

	if lark.calls["shifts"] != 2+retryTimes {
		t.Errorf("班次列表本轮应调用 %d 次，累计期望 %d，实际 %d", 1+retryTimes, 2+retryTimes, lark.calls["shifts"])
	}
	if app.Err != nil || len(app.Skipped) != 1 {
		t.Fatalf("只应跳过班次部分、应用不算失败：%+v", app)
	}
	if shift := allShifts(t, ctx, appID)["s1"]; shift == nil || shift.DeletedAt != nil {
		t.Errorf("跳过的部分不得动已有镜像：%+v", shift)
	}
	if allGroups(t, ctx, appID)["g2"] == nil || app.GroupCount != 2 {
		t.Errorf("考勤组部分应照常写入：%+v", app)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindMirrorSyncSkipped {
		t.Errorf("应发一条镜像同步跳过告警，实际 %v", alert.kinds)
	}
}

// TestRunKeepsGroupWhenDetailFails 校验单个考勤组详情重试用尽时只跳过该组：
// 该组保留旧镜像、不标记删除，其他组照常更新。
func TestRunKeepsGroupWhenDetailFails(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	alert := &fakeAlert{}
	svc := newTestService(lark, alert)

	lark.setGroups(map[string]string{"g1": "客服组", "g2": "主播组"})
	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)

	lark.setGroups(map[string]string{"g1": "客服组（改）", "g2": "主播组（改）"})
	lark.failures["group:g2"] = 100
	app := runOnce(t, ctx, svc)

	if lark.calls["group:g2"] != 2+retryTimes || lark.calls["group:g1"] != 2 {
		t.Errorf("只应重试失败的考勤组详情：%v", lark.calls)
	}
	groups := allGroups(t, ctx, appID)
	if groups["g2"].DeletedAt != nil || groups["g2"].GroupName != "主播组" {
		t.Errorf("详情失败的组应保留旧镜像且不标记删除：%+v", groups["g2"])
	}
	if groups["g1"].GroupName != "客服组（改）" {
		t.Errorf("其他组应照常更新：%+v", groups["g1"])
	}
	if app.Err != nil || len(app.Skipped) != 1 || app.GroupDeleted != 0 || len(alert.kinds) != 1 {
		t.Errorf("应只跳过 1 项、不删除、告警 1 次：结果=%+v 告警=%v", app, alert.kinds)
	}
}

// TestRunFailsWhenBothListsFail 校验考勤组列表与班次列表都重试用尽时该应用记为失败，
// 唯一应用失败让 Run 返回错误，已有镜像不动。
func TestRunFailsWhenBothListsFail(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	alert := &fakeAlert{}
	svc := newTestService(lark, alert)

	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)

	lark.failures["groups"] = 100
	lark.failures["shifts"] = 100
	result, err := svc.Run(ctx)
	if err == nil || result == nil || result.Apps[0].Err == nil {
		t.Fatalf("两个列表都失败时应用应失败、Run 返回错误：result=%+v err=%v", result, err)
	}
	if len(result.Apps[0].Skipped) != 2 || len(alert.kinds) != 1 {
		t.Errorf("应记录 2 项跳过并告警 1 次：%+v 告警=%v", result.Apps[0], alert.kinds)
	}
	if shift := allShifts(t, ctx, appID)["s1"]; shift == nil || shift.DeletedAt != nil {
		t.Errorf("失败时不得动已有镜像：%+v", shift)
	}
}

// TestLoadShiftReturnsDeletedShift 校验按 id 取班次不过滤 deleted_at：已标记删除的班次直接从镜像返回，
// 不再调飞书补拉。
func TestLoadShiftReturnsDeletedShift(t *testing.T) {
	ctx, appID := setupSyncTest(t)
	lark := newFakeLark(appID)
	svc := newTestService(lark, &fakeAlert{})

	lark.setShifts(map[string]string{"s1": "早班", "s2": "夜班"})
	runOnce(t, ctx, svc)
	lark.setShifts(map[string]string{"s1": "早班"})
	runOnce(t, ctx, svc)

	shift, err := svc.LoadShift(ctx, appID, "s2")
	if err != nil {
		t.Fatalf("按 id 取已删除班次失败：%v", err)
	}
	if shift == nil || shift.ShiftName != "夜班" || shift.DeletedAt == nil {
		t.Errorf("应返回已标记删除的镜像行：%+v", shift)
	}
	if lark.calls["shift:s2"] != 0 {
		t.Errorf("镜像里有该行时不应调飞书补拉，实际调用 %d 次", lark.calls["shift:s2"])
	}
}

// upsertExcludedColumns 是允许不出现在冲突更新里的列：自增主键与只在插入时写的创建时间。
var upsertExcludedColumns = map[string]struct{}{"id": {}, "created_at": {}}

// TestUpsertSetCoversEveryColumn 校验两张镜像表的冲突更新列表与 DAO 列清单完全一致，且清空 deleted_at。
//
// 少一列 → 该列在同步时残留旧值；deleted_at 不置 NULL → 复活的行仍带删除标记；多一列 → SQL 直接报错。
func TestUpsertSetCoversEveryColumn(t *testing.T) {
	cases := map[string]struct {
		set     string
		columns any
	}{
		"group": {set: groupUpsertSet, columns: dao.Group.Columns()},
		"shift": {set: shiftUpsertSet, columns: dao.Shift.Columns()},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			value := reflect.ValueOf(tc.columns)
			known := make(map[string]struct{}, value.NumField())
			for i := 0; i < value.NumField(); i++ {
				column := value.Field(i).String()
				known[column] = struct{}{}
				if _, skip := upsertExcludedColumns[column]; skip {
					continue
				}
				want := `"` + column + `"=EXCLUDED."` + column + `"`
				if column == "deleted_at" {
					want = `"deleted_at"=NULL`
				}
				if !strings.Contains(tc.set, want) {
					t.Errorf("冲突更新列表缺少 %s", want)
				}
			}
			for _, assignment := range strings.Split(tc.set, ", ") {
				column := strings.Trim(strings.SplitN(assignment, "=", 2)[0], `"`)
				if _, ok := known[column]; !ok {
					t.Errorf("冲突更新列表出现表里不存在的列 %q", column)
				}
			}
		})
	}
}
