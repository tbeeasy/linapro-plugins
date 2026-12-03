// 本文件是班次镜像批量读取（daily_load.go 的 LoadShifts）的数据库集成测试：连真实 PostgreSQL，
// 校验按 (app_id, shift_id) 取班次时不过滤 deleted_at——已被同步标记删除的班次仍可能被每日记录
// 引用，写班次快照时必须取得到（design D16 读取口径）。
package daily

import (
	"crypto/rand"
	"encoding/hex"
	"testing"

	"github.com/gogf/gf/v2/frame/g"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// TestLoadShiftsIncludesDeletedShift 校验 LoadShifts 返回已标记删除的班次，且不越过应用边界。
func TestLoadShiftsIncludesDeletedShift(t *testing.T) {
	ctx := testdb.Setup(t)
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成测试应用 id 失败：%v", err)
	}
	var (
		appID      = "ut-load-" + hex.EncodeToString(buf)
		otherAppID = appID + "-other"
		cols       = dao.Shift.Columns()
	)
	t.Cleanup(func() {
		if _, err := g.DB().Exec(ctx, "DELETE FROM plugin_linapro_attend_shift WHERE app_id IN ($1, $2)", appID, otherAppID); err != nil {
			t.Errorf("清理测试数据失败：%v", err)
		}
	})

	for _, row := range []*do.Shift{
		{AppId: appID, ShiftId: "s-live", ShiftName: "早班"},
		{AppId: appID, ShiftId: "s-gone", ShiftName: "夜班"},
		{AppId: otherAppID, ShiftId: "s-live", ShiftName: "其他应用同 id 班次"},
	} {
		if _, err := dao.Shift.Ctx(ctx).Insert(row); err != nil {
			t.Fatalf("写入测试班次失败：%v", err)
		}
	}
	// 用软删除标记 s-gone，与同步服务的标记删除走同一条 GoFrame 路径。
	if _, err := dao.Shift.Ctx(ctx).Where(cols.AppId, appID).Where(cols.ShiftId, "s-gone").Delete(); err != nil {
		t.Fatalf("标记删除测试班次失败：%v", err)
	}

	shifts, err := dailyStoreDAO{}.LoadShifts(ctx, []shiftKey{
		{appID: appID, shiftID: "s-live"},
		{appID: appID, shiftID: "s-gone"},
	})
	if err != nil {
		t.Fatalf("读取班次镜像失败：%v", err)
	}
	gone := shifts[shiftKey{appID: appID, shiftID: "s-gone"}]
	if gone == nil || gone.DeletedAt == nil || gone.ShiftName != "夜班" {
		t.Errorf("已标记删除的班次应能按 id 取到：%+v", gone)
	}
	if live := shifts[shiftKey{appID: appID, shiftID: "s-live"}]; live == nil || live.ShiftName != "早班" {
		t.Errorf("未删除的班次应取到本应用的行：%+v", live)
	}
	if _, leaked := shifts[shiftKey{appID: otherAppID, shiftID: "s-live"}]; leaked || len(shifts) != 2 {
		t.Errorf("不应返回其他应用的行，实际 %d 行", len(shifts))
	}
}
