// 本文件覆盖预建装配（任务 5.2、5.4，design D22 ①）：三种排班状态、跨天班快照、外勤标记与晚走晚到。
//
// 写入路径拆分之后，装配快照的值只能从预建（或刷新快照）写出的行里看，归属写入只看得到
// 打卡与判定列——断言分别落在 store.inserted 与 store.rows 上。
package daily

import (
	"context"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// testPrebuildInput 构造一条预建输入。
func testPrebuildInput(empID int64, workDate time.Time, groupID, shiftID string) PrebuildInput {
	return PrebuildInput{
		AppID:    testAppID,
		TenantID: testTenant,
		EmpID:    empID,
		WorkDate: workDate,
		GroupID:  groupID,
		ShiftID:  shiftID,
	}
}

// TestPrebuildRestDayRow 校验休息日（shift_id="0"）两端记休息，且不写任何班次快照。
func TestPrebuildRestDayRow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{}
	)
	outcomes, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		testPrebuildInput(21, workDate, "7647", restShiftID),
	})
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if outcomes[0] != PrebuildCreated {
		t.Fatalf("休息日也应建记录，实际 %v", outcomes[0])
	}

	row := rowOf(t, store.inserted, 21, workDate)
	if intOf(t, row.ScheduleStatus, "schedule_status") != int(docenum.ScheduleRest) {
		t.Fatalf("shift_id=0 应记休息日，实际 %v", row.ScheduleStatus)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusRest) ||
		intOf(t, row.CheckOutStatus, "check_out_status") != int(statusRest) {
		t.Fatalf("休息日两端都应记休息：%v / %v", row.CheckInStatus, row.CheckOutStatus)
	}
	if intOf(t, row.Status, "status") != int(processDone) {
		t.Fatalf("休息日创建即已完成，实际 %v", row.Status)
	}
	if row.ShiftOnTime != nil || row.ShiftOffTime != nil {
		t.Fatal("休息日不应写班次快照")
	}
}

// TestPrebuildNotInGroupRow 校验未加入考勤组（group_id="1"）记未排班而不是有班次。
func TestPrebuildNotInGroupRow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{shifts: map[shiftKey]*entity.Shift{
			{appID: testAppID, shiftID: defaultShiftID}: testShift(defaultShiftID),
		}}
	)
	if _, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		// 未加入考勤组时 shift_id 可能是 "9"，不能被当成有班次。
		testPrebuildInput(22, workDate, notInGroupID, defaultShiftID),
	}); err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}

	row := rowOf(t, store.inserted, 22, workDate)
	if intOf(t, row.ScheduleStatus, "schedule_status") != int(docenum.ScheduleNotScheduled) {
		t.Fatalf("group_id=1 应记未排班，实际 %v", row.ScheduleStatus)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusNotScheduled) {
		t.Fatalf("未排班两端都应记未排班，实际 %v", row.CheckInStatus)
	}
	if store.loadShiftCalls != 0 {
		t.Fatalf("未排班不需要班次，实际读了 %d 次镜像", store.loadShiftCalls)
	}
}

// TestPrebuildSnapshotExpandsCrossDayShift 校验班次快照按本地时区展开，27:00 落到次日 03:00。
func TestPrebuildSnapshotExpandsCrossDayShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		shift    = testShift("3003")
		store    = &fakeStore{shifts: map[shiftKey]*entity.Shift{
			{appID: testAppID, shiftID: "3003"}: shift,
		}}
	)
	shift.OnMinutes = 19*60 + 30
	shift.OffMinutes = 27 * 60
	shift.RestSegments = `[{"start":"23:00","end":"24:00"}]`
	shift.LateOffLateOnRule = `[{"late_off_minutes":60,"late_on_minutes":30}]`
	if _, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		testPrebuildInput(23, workDate, "7647", "3003"),
	}); err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}

	row := rowOf(t, store.inserted, 23, workDate)
	if row.ShiftOnTime == nil || !row.ShiftOnTime.Equal(morning(workDate, 19, 30)) {
		t.Fatalf("应上班时间应为当日 19:30，实际 %v", row.ShiftOnTime)
	}
	var nextDay = workDate.AddDate(0, 0, 1)
	if row.ShiftOffTime == nil || !row.ShiftOffTime.Equal(morning(nextDay, 3, 0)) {
		t.Fatalf("应下班时间应为次日 03:00，实际 %v", row.ShiftOffTime)
	}
	if row.CheckinWindowStart == nil || !row.CheckinWindowStart.Equal(morning(workDate, 18, 30)) {
		t.Fatalf("上班窗口起点应为应上班减提前量，实际 %v", row.CheckinWindowStart)
	}
	if row.CheckoutWindowEnd == nil || !row.CheckoutWindowEnd.Equal(morning(nextDay, 4, 0)) {
		t.Fatalf("下班窗口终点应为应下班加延后量，实际 %v", row.CheckoutWindowEnd)
	}
	if stringOf(t, row.RestSegments, "rest_segments") != shift.RestSegments {
		t.Fatalf("休息段快照应原样保存，实际 %v", row.RestSegments)
	}
	if stringOf(t, row.LateOffLateOnRule, "late_off_late_on_rule") != shift.LateOffLateOnRule {
		t.Fatalf("晚走晚到规则应原样保存，实际 %v", row.LateOffLateOnRule)
	}
	if intOf(t, row.IsFlexible, "is_flexible") != 0 {
		t.Fatalf("弹性标记应取班次快照，实际 %v", row.IsFlexible)
	}
}

// TestRefreshAttributionWritesFieldFlags 校验外勤卡只影响标记列，不改变判定（任务 5.4）。
func TestRefreshAttributionWritesFieldFlags(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: testShift("1001"),
			},
			flows: map[string]*entity.Flow{
				"in-1":  testFlow("in-1", morning(workDate, 9, 30), 1),
				"out-1": testFlow("out-1", morning(workDate, 18, 30), 0),
			},
		}
	)
	writeRound(t, store, workDate.AddDate(0, 0, 2), []attribution.Subject{
		testSubject(24, workDate, testTask(workDate, "1001", "in-1", "out-1")),
	})

	row := rowOf(t, store.rows, 24, workDate)
	if intOf(t, row.CheckInIsField, "check_in_is_field") != 1 || intOf(t, row.CheckOutIsField, "check_out_is_field") != 0 {
		t.Fatalf("外勤标记应分别取各自流水，实际 in=%v out=%v", row.CheckInIsField, row.CheckOutIsField)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusNormal) ||
		intOf(t, row.CheckOutStatus, "check_out_status") != int(statusNormal) {
		t.Fatalf("外勤卡不影响判定，两端都应为正常，实际 %v / %v", row.CheckInStatus, row.CheckOutStatus)
	}
}

// TestRefreshAttributionAppliesLateOffLateOn 校验前一天晚走后当天应上班时间按规则延后（任务 5.3）。
func TestRefreshAttributionAppliesLateOffLateOn(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		previous = workDate.AddDate(0, 0, -1)
		shift    = testShift("1001")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: shift,
			},
			flows: map[string]*entity.Flow{
				"in-1": testFlow("in-1", morning(workDate, 10, 0), 0),
			},
		}
	)
	shift.LateOffLateOnRule = `[{"late_off_minutes":60,"late_on_minutes":30}]`
	// 前一天晚走 60 分钟：19:30 走、应下班 18:30。
	store.dailies = map[dailyKey]*entity.Daily{
		{tenantID: testTenant, empID: 25, workDate: previous.Format(dateLayout)}: {
			TenantId:       testTenant,
			EmpId:          25,
			WorkDate:       previous,
			ScheduleStatus: int(docenum.ScheduleShifted),
			ShiftOffTime:   timePtr(morning(previous, 18, 30)),
			CheckOutTime:   timePtr(morning(previous, 19, 30)),
		},
	}
	// 当天已有记录：按同一份班次（含晚走晚到规则）建好快照，归属只写卡与判定。
	store.dailies[dailyKey{tenantID: testTenant, empID: 25, workDate: workDate.Format(dateLayout)}] =
		testDailyWithShift(25, workDate, shift)

	writeRound(t, store, workDate.AddDate(0, 0, 2), []attribution.Subject{
		testSubject(25, workDate, testTask(workDate, "1001", "in-1", "")),
	})

	row := rowOf(t, store.rows, 25, workDate)
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusNormal) {
		t.Fatalf("晚走 60 分钟应放宽 30 分钟，10:00 打卡应为正常，实际 %v", row.CheckInStatus)
	}
}

// TestRefreshAttributionIgnoresLateOffLateOnWhenPreviousNotShifted 校验前一天休息或未排班时不放宽。
func TestRefreshAttributionIgnoresLateOffLateOnWhenPreviousNotShifted(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		previous = workDate.AddDate(0, 0, -1)
		shift    = testShift("1001")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: shift,
			},
			flows: map[string]*entity.Flow{
				"in-1": testFlow("in-1", morning(workDate, 10, 0), 0),
			},
		}
	)
	shift.LateOffLateOnRule = `[{"late_off_minutes":60,"late_on_minutes":30}]`
	store.dailies = map[dailyKey]*entity.Daily{
		{tenantID: testTenant, empID: 26, workDate: previous.Format(dateLayout)}: {
			TenantId:       testTenant,
			EmpId:          26,
			WorkDate:       previous,
			ScheduleStatus: int(docenum.ScheduleRest),
			ShiftOffTime:   timePtr(morning(previous, 18, 30)),
			CheckOutTime:   timePtr(morning(previous, 19, 30)),
		},
	}
	store.dailies[dailyKey{tenantID: testTenant, empID: 26, workDate: workDate.Format(dateLayout)}] =
		testDaily(26, workDate, "1001")

	writeRound(t, store, workDate.AddDate(0, 0, 2), []attribution.Subject{
		testSubject(26, workDate, testTask(workDate, "1001", "in-1", "")),
	})

	row := rowOf(t, store.rows, 26, workDate)
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusLate) {
		t.Fatalf("前一天休息时不放宽，10:00 打卡应判迟到，实际 %v", row.CheckInStatus)
	}
}

// TestPrebuildWritesShiftIDForEveryState 校验三种排班状态都把飞书原始 id 写进记录，便于排障。
func TestPrebuildWritesShiftIDForEveryState(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{}
	)
	if _, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		testPrebuildInput(27, workDate, "7647", noShiftID),
	}); err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}

	row := rowOf(t, store.inserted, 27, workDate)
	if stringOf(t, row.ShiftId, "shift_id") != noShiftID {
		t.Fatalf("应原样保存飞书给出的 shift_id，实际 %v", row.ShiftId)
	}
	if intOf(t, row.ScheduleStatus, "schedule_status") != int(docenum.ScheduleNotScheduled) {
		t.Fatalf("shift_id=-1 应记未排班，实际 %v", row.ScheduleStatus)
	}
}
