// 本文件覆盖归属 worker 的纯逻辑：分组切批、日期区间、实时归属范围判定。
package attribution

import (
	"strconv"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/pendingq"
)

// newItem 构造一条测试用标记。
func newItem(appID string, empID int64, userID, workDate string) item {
	marker := pendingq.Marker{AppID: appID, EmpID: empID, LarkUserID: userID, WorkDate: workDate}
	return item{entry: pendingq.Entry{Member: marker.String(), Score: 1}, marker: marker}
}

// TestPlanBatchesGroupsByAppAndWorkDate 校验按（应用, 考勤日）分组，组按 app_id、考勤日升序。
func TestPlanBatchesGroupsByAppAndWorkDate(t *testing.T) {
	batches := planBatches([]item{
		newItem("cli_b", 1, "u1", "2026-11-20"),
		newItem("cli_a", 2, "u2", "2026-11-20"),
		newItem("cli_a", 3, "u3", "2026-11-19"),
		newItem("cli_a", 4, "u4", "2026-11-20"),
	})
	if len(batches) != 3 {
		t.Fatalf("应分成 3 批，实际 %d 批", len(batches))
	}
	want := []struct {
		appID, workDate string
		users           int
	}{
		{"cli_a", "2026-11-19", 1},
		{"cli_a", "2026-11-20", 2},
		{"cli_b", "2026-11-20", 1},
	}
	for i, w := range want {
		got := batches[i]
		if got.appID != w.appID || got.workDate != w.workDate || len(got.userIDs) != w.users {
			t.Errorf("第 %d 批期望 %+v，实际 app=%s 日期=%s 人数=%d", i, w, got.appID, got.workDate, len(got.userIDs))
		}
	}
}

// TestPlanBatchesSplitsAt50 校验同组 51 人切成 50 + 1 两批，40 人只有 1 批。
func TestPlanBatchesSplitsAt50(t *testing.T) {
	build := func(n int) []item {
		items := make([]item, 0, n)
		for i := 1; i <= n; i++ {
			items = append(items, newItem("cli_a", int64(i), "u"+strconv.Itoa(i), "2026-11-20"))
		}
		return items
	}
	if batches := planBatches(build(40)); len(batches) != 1 || len(batches[0].userIDs) != 40 {
		t.Fatalf("40 人应合并为 1 批，实际 %d 批", len(batches))
	}
	batches := planBatches(build(51))
	if len(batches) != 2 || len(batches[0].userIDs) != 50 || len(batches[1].userIDs) != 1 {
		t.Fatalf("51 人应切成 50/1 两批，实际 %d 批", len(batches))
	}
}

// TestPlanBatchesDedupesUser 校验同一 user_id 的多条标记只查询一次，且都留在同一批。
func TestPlanBatchesDedupesUser(t *testing.T) {
	items := make([]item, 0, 51)
	for i := 1; i <= 50; i++ {
		items = append(items, newItem("cli_a", int64(i), "u"+strconv.Itoa(i), "2026-11-20"))
	}
	// 第 51 条与第 1 条同一 user_id（例如员工映射变化前后各入队一次），不应新开一批。
	items = append(items, newItem("cli_a", 99, "u1", "2026-11-20"))
	batches := planBatches(items)
	if len(batches) != 1 {
		t.Fatalf("重复 user_id 不应新开一批，实际 %d 批", len(batches))
	}
	if len(batches[0].userIDs) != 50 || len(batches[0].items) != 51 {
		t.Fatalf("应查询 50 个不重复 user_id、覆盖 51 条标记，实际 %d / %d", len(batches[0].userIDs), len(batches[0].items))
	}
}

// TestQueryDateRange 校验日期区间为「前一天 ~ 当天」，覆盖月初与跨年。
func TestQueryDateRange(t *testing.T) {
	cases := []struct {
		workDate string
		from, to int
	}{
		{"2026-11-20", 20261119, 20261120},
		{"2026-12-01", 20261130, 20261201},
		{"2027-01-01", 20261231, 20270101},
	}
	for _, c := range cases {
		from, to, err := queryDateRange(c.workDate)
		if err != nil || from != c.from || to != c.to {
			t.Errorf("%s 期望 %d~%d，实际 %d~%d err=%v", c.workDate, c.from, c.to, from, to, err)
		}
	}
	if _, _, err := queryDateRange("20261120"); err == nil {
		t.Error("非 yyyy-MM-dd 的考勤日应报错")
	}
}

// TestBeyondRealtime 校验实时归属范围只含考勤日当天：当天 23:59:59 仍在范围内，次日 0 点起超出。
func TestBeyondRealtime(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		now    time.Time
		beyond bool
	}{
		{time.Date(2026, 11, 18, 0, 0, 0, 0, loc), false},
		{time.Date(2026, 11, 18, 9, 0, 0, 0, loc), false},
		{time.Date(2026, 11, 18, 23, 59, 59, 0, loc), false},
		{time.Date(2026, 11, 19, 0, 0, 0, 0, loc), true},
		{time.Date(2026, 11, 19, 9, 0, 0, 0, loc), true},
		{time.Date(2026, 11, 25, 12, 0, 0, 0, loc), true},
	}
	for _, c := range cases {
		if got := beyondRealtime("2026-11-18", c.now); got != c.beyond {
			t.Errorf("考勤日 2026-11-18、当前 %s：期望超出=%t，实际 %t", c.now, c.beyond, got)
		}
	}
	if !beyondRealtime("bad-date", time.Now()) {
		t.Error("无法解析的考勤日应按已超出处理")
	}
}
