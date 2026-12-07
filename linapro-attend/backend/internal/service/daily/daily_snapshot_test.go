// 本文件覆盖「刷新排班快照」（design D22 ②，design D5，任务 8.4f）：班次没变不写、变了才重写、
// 强制刷新一律重写、有班变休息要清空快照、补拉不到班次保留原快照、默认班次不改、缺行不建。
package daily

import (
	"context"
	"errors"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// snapshotInputOf 构造一条刷新快照输入。
func snapshotInputOf(empID int64, workDate time.Time, groupID, shiftID string) SnapshotInput {
	return SnapshotInput{
		AppID:    testAppID,
		TenantID: testTenant,
		EmpID:    empID,
		WorkDate: workDate,
		GroupID:  groupID,
		ShiftID:  shiftID,
	}
}

// TestRefreshSnapshotLeavesUnchangedShift 校验班次 id 没变、没强制刷新时不写任何行。
func TestRefreshSnapshotLeavesUnchangedShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: testShift("1001"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 41, workDate: workDate.Format(dateLayout)}: testDaily(41, workDate, "1001"),
			},
		}
	)
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(41, workDate, "7647", "1001")})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotUnchanged {
		t.Fatalf("班次没变应报未改动，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 0 || store.loadShiftCalls != 0 {
		t.Fatalf("班次没变不应写库、也不该读镜像，实际写=%d 镜像=%d", store.snapshotCalls, store.loadShiftCalls)
	}
}

// TestRefreshSnapshotRechecksAfterLock 校验加锁后按最新行重新判断「变了没变」（design D22「行锁」）。
//
// 预读时看到的是旧班次，加锁时这行已被另一次刷新改成目标班次：本轮不应再按自己那份旧判断重写一次。
func TestRefreshSnapshotRechecksAfterLock(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		empID    = int64(43)
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1002"}: testShift("1002"),
			},
			dailies:  dailyRowsMap(testDaily(empID, workDate, "1001")),
			lockRows: dailyRowsMap(testDaily(empID, workDate, "1002")),
		}
	)
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(empID, workDate, "7647", "1002")})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotUnchanged {
		t.Fatalf("加锁后已是目标班次应报未改动，实际 %v", outcomes[0])
	}
	if store.txCalls != 1 || store.lockCalls != 1 {
		t.Fatalf("应在 1 个事务里加锁 1 次，实际 事务=%d 加锁=%d", store.txCalls, store.lockCalls)
	}
	if store.snapshotCalls != 0 {
		t.Fatalf("已是最新快照时不应再写，实际写了 %d 次", store.snapshotCalls)
	}
}

// TestRefreshSnapshotRewritesChangedShift 校验班次变了就按当前镜像重写快照并重算。
func TestRefreshSnapshotRewritesChangedShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		late     = testShift("2002")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "2002"}: late,
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 42, workDate: workDate.Format(dateLayout)}: testDaily(42, workDate, "1001"),
			},
		}
	)
	late.OnMinutes = 10 * 60 // 新班次 10:00–19:00
	late.OffMinutes = 19 * 60
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(42, workDate, "7647", "2002")})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotRewritten {
		t.Fatalf("班次变了应重写，实际 %v", outcomes[0])
	}
	row := rowOf(t, store.snapshotted, 42, workDate)
	if stringOf(t, row.ShiftId, "shift_id") != "2002" {
		t.Fatalf("班次 id 应换成新班次，实际 %v", row.ShiftId)
	}
	if row.ShiftOnTime == nil || !row.ShiftOnTime.Equal(morning(workDate, 10, 0)) {
		t.Fatalf("应上班时间应按新班次重写，实际 %v", row.ShiftOnTime)
	}
}

// TestRefreshSnapshotForceRewritesSameShift 校验强制刷新时即使班次 id 没变也重写快照。
func TestRefreshSnapshotForceRewritesSameShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		shift    = testShift("1001")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: shift,
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 43, workDate: workDate.Format(dateLayout)}: testDaily(43, workDate, "1001"),
			},
		}
		input = snapshotInputOf(43, workDate, "7647", "1001")
	)
	shift.OnMinutes = 8*60 + 30 // HR 事后把上班时间改早了一小时
	shift.OffMinutes = 17*60 + 30
	input.Force = true
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{input})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotRewritten {
		t.Fatalf("强制刷新应重写，实际 %v", outcomes[0])
	}
	row := rowOf(t, store.snapshotted, 43, workDate)
	if row.ShiftOnTime == nil || !row.ShiftOnTime.Equal(morning(workDate, 8, 30)) {
		t.Fatalf("强制刷新应按当前班次定义重写，实际 %v", row.ShiftOnTime)
	}
}

// TestRefreshSnapshotClearsSnapshotOnRestDay 校验有班次变成休息日时快照与判定都被改写，不残留上一轮的值。
func TestRefreshSnapshotClearsSnapshotOnRestDay(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 44, workDate: workDate.Format(dateLayout)}: testDaily(44, workDate, "1001"),
		}}
	)
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(44, workDate, "7647", restShiftID)})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotRewritten {
		t.Fatalf("有班变休息应重写，实际 %v", outcomes[0])
	}
	row := rowOf(t, store.snapshotted, 44, workDate)
	if intOf(t, row.ScheduleStatus, "schedule_status") != int(docenum.ScheduleRest) {
		t.Fatalf("应记休息日，实际 %v", row.ScheduleStatus)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusRest) ||
		intOf(t, row.CheckOutStatus, "check_out_status") != int(statusRest) {
		t.Fatalf("休息日两端应记休息，实际 %v / %v", row.CheckInStatus, row.CheckOutStatus)
	}
	if row.ShiftOnTime != nil || row.ShiftOffTime != nil {
		t.Fatalf("休息日应清空班次快照，实际 %v / %v", row.ShiftOnTime, row.ShiftOffTime)
	}
	// 库里的旧快照也被擦掉（partial upsert 的 EXCLUDED 落成表默认值）。
	stored := store.dailies[dailyKey{tenantID: testTenant, empID: 44, workDate: workDate.Format(dateLayout)}]
	if stored.ShiftOnTime != nil {
		t.Fatalf("库内快照应被清空，实际 %v", stored.ShiftOnTime)
	}
}

// TestRefreshSnapshotKeepsSnapshotWhenFetchFails 校验补拉不到班次时保留原快照、不写半份快照。
func TestRefreshSnapshotKeepsSnapshotWhenFetchFails(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		fetcher  = &fakeShiftSource{err: errors.New("飞书班次接口不可用")}
		store    = &fakeStore{fetcher: fetcher, dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 45, workDate: workDate.Format(dateLayout)}: testDaily(45, workDate, "1001"),
		}}
	)
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(45, workDate, "7647", "2002")})
	if err != nil {
		t.Fatalf("补拉失败属于告警不失败，实际 %v", err)
	}
	if outcomes[0] != SnapshotSkipped {
		t.Fatalf("补拉失败应跳过，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 0 {
		t.Fatalf("补拉失败不应写库，实际写了 %d 次", store.snapshotCalls)
	}
	stored := store.dailies[dailyKey{tenantID: testTenant, empID: 45, workDate: workDate.Format(dateLayout)}]
	if stored.ShiftId != "1001" || stored.ShiftOnTime == nil || !stored.ShiftOnTime.Equal(morning(workDate, 9, 30)) {
		t.Fatalf("原快照应保持不变，实际 %s %v", stored.ShiftId, stored.ShiftOnTime)
	}
}

// TestRefreshSnapshotSkipsDefaultShift 校验排到默认班次 "9" 时不改这一行。
func TestRefreshSnapshotSkipsDefaultShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 46, workDate: workDate.Format(dateLayout)}: testDaily(46, workDate, "1001"),
		}}
	)
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(46, workDate, "7647", defaultShiftID)})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotSkipped {
		t.Fatalf("默认班次应跳过，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 0 {
		t.Fatalf("默认班次不应写库，实际写了 %d 次", store.snapshotCalls)
	}
}

// TestRefreshSnapshotSkipsMissingRow 校验没有每日记录的人不建行（缺行由预建负责）。
func TestRefreshSnapshotSkipsMissingRow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: testShift("1001"),
			},
		}
	)
	outcomes, err := newTestService(store, workDate).RefreshSnapshot(
		context.Background(), []SnapshotInput{snapshotInputOf(47, workDate, "7647", "1001")})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotMissing {
		t.Fatalf("没有记录应报缺失，实际 %v", outcomes[0])
	}
	if store.insertCalls != 0 || store.snapshotCalls != 0 {
		t.Fatalf("刷新快照不建行也不写库，实际插入=%d 写入=%d", store.insertCalls, store.snapshotCalls)
	}
}

// TestRefreshSnapshotSkipsClosedWindow 校验 OnlyIfWindowOpen 时窗口已关的一天本轮不刷新（任务 8.4c）。
func TestRefreshSnapshotSkipsClosedWindow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		input    = snapshotInputOf(48, workDate, "7647", "1002")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1002"}: testShift("1002"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 48, workDate: workDate.Format(dateLayout)}: testDaily(48, workDate, "1001"),
			},
		}
	)
	// 次日 0 点：前一天记录的下班窗口（18:30 + 60 分钟）早已关闭。
	input.OnlyIfWindowOpen = true
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{input})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotWindowClosed {
		t.Fatalf("窗口已关应报跳过，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 0 || store.loadShiftCalls != 0 {
		t.Fatalf("窗口已关不应写库、也不该读镜像，实际写=%d 镜像=%d", store.snapshotCalls, store.loadShiftCalls)
	}
	stored := store.dailies[dailyKey{tenantID: testTenant, empID: 48, workDate: workDate.Format(dateLayout)}]
	if stored.ShiftId != "1001" {
		t.Fatalf("窗口已关时原快照应保持不变，实际 %s", stored.ShiftId)
	}
}

// TestRefreshSnapshotRefreshesRowWithoutWindow 校验窗口为空的休息日记录照常参与刷新（HR 当天把休息日改成有班）。
func TestRefreshSnapshotRefreshesRowWithoutWindow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		restDay  = &entity.Daily{
			TenantId:       testTenant,
			EmpId:          49,
			WorkDate:       workDate,
			ScheduleStatus: int(docenum.ScheduleRest),
			Status:         int(processDone),
			ShiftId:        "0",
			CheckInStatus:  int(statusRest),
			CheckOutStatus: int(statusRest),
		}
		input = snapshotInputOf(49, workDate, "7647", "1002")
		store = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1002"}: testShift("1002"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 49, workDate: workDate.Format(dateLayout)}: restDay,
			},
		}
	)
	input.OnlyIfWindowOpen = true
	outcomes, err := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshSnapshot(
		context.Background(), []SnapshotInput{input})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotRewritten {
		t.Fatalf("没有窗口的记录应照常刷新，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 1 {
		t.Fatalf("应写回一次快照，实际 %d 次", store.snapshotCalls)
	}
}

// TestRefreshSnapshotRefreshesCrossDayShiftWithOpenWindow 校验跨天班的下班窗口还没关时，前一天的记录仍会刷新
// （任务 8.4c：排班刷新范围是今天与昨天里下班窗口未关的记录）。
func TestRefreshSnapshotRefreshesCrossDayShiftWithOpenWindow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 26, 0, 0, 0, 0, time.Local)
		row      = testDaily(50, workDate, "1001")
		// 跨天班：下班窗口到次日 03:00 才关，凌晨 01:00 仍在窗口内。
		checkoutEnd = time.Date(2026, 11, 27, 3, 0, 0, 0, time.Local)
		now         = time.Date(2026, 11, 27, 1, 0, 0, 0, time.Local)
		input       = snapshotInputOf(50, workDate, "7647", "1002")
		store       = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1002"}: testShift("1002"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 50, workDate: workDate.Format(dateLayout)}: row,
			},
		}
	)
	row.CheckoutWindowEnd = &checkoutEnd
	input.OnlyIfWindowOpen = true
	outcomes, err := newTestService(store, now).RefreshSnapshot(context.Background(), []SnapshotInput{input})
	if err != nil {
		t.Fatalf("刷新快照不应失败：%v", err)
	}
	if outcomes[0] != SnapshotRewritten {
		t.Fatalf("跨天班窗口未关时应刷新，实际 %v", outcomes[0])
	}
	if store.snapshotCalls != 1 {
		t.Fatalf("应写回一次快照，实际 %d 次", store.snapshotCalls)
	}
}
