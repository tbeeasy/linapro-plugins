// 本文件覆盖「按人预建」（design D22 ①，任务 8.4f）：幂等不覆盖、班次镜像缺行时按 id 补拉、
// 补拉失败不建行、排到默认班次 "9" 不建行（且每次都告警）。
package daily

import (
	"context"
	"errors"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// TestPrebuildNeverOverwritesExisting 校验已有记录一律不动（INSERT ... ON CONFLICT DO NOTHING）。
func TestPrebuildNeverOverwritesExisting(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		existing = testDaily(31, workDate, "1001")
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "2002"}: testShift("2002"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 31, workDate: workDate.Format(dateLayout)}: existing,
			},
		}
	)
	outcomes, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		// 排班已经换成 2002，但这一行早就按 1001 建好了。
		testPrebuildInput(31, workDate, "7647", "2002"),
	})
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if outcomes[0] != PrebuildExists {
		t.Fatalf("已有记录应报已存在，实际 %v", outcomes[0])
	}
	if len(store.inserted) != 0 {
		t.Fatalf("已有记录时不应插入，实际插入 %d 行", len(store.inserted))
	}
	if store.loadShiftCalls != 0 {
		t.Fatalf("已有记录时不需要班次，实际读了 %d 次镜像", store.loadShiftCalls)
	}
	if existing.ShiftId != "1001" {
		t.Fatalf("已有记录不应被改动，实际班次变成 %s", existing.ShiftId)
	}
}

// TestPrebuildFetchesMissingShift 校验镜像缺行时按 id 调飞书补拉，补到就照常建记录。
func TestPrebuildFetchesMissingShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		fetcher  = &fakeShiftSource{mirrors: map[shiftKey]*entity.Shift{
			{appID: testAppID, shiftID: "7709"}: testShift("7709"),
		}}
		store = &fakeStore{fetcher: fetcher}
	)
	outcomes, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		testPrebuildInput(32, workDate, "7647", "7709"),
	})
	if err != nil {
		t.Fatalf("预建不应失败：%v", err)
	}
	if outcomes[0] != PrebuildCreated {
		t.Fatalf("补到班次后应建记录，实际 %v", outcomes[0])
	}
	if len(fetcher.calls) != 1 || fetcher.calls[0].shiftID != "7709" {
		t.Fatalf("应按 id 补拉一次，实际 %+v", fetcher.calls)
	}
	row := rowOf(t, store.inserted, 32, workDate)
	if intOf(t, row.ScheduleStatus, "schedule_status") != int(docenum.ScheduleShifted) {
		t.Fatalf("补到班次后应记有班次，实际 %v", row.ScheduleStatus)
	}
	if row.ShiftOnTime == nil || !row.ShiftOnTime.Equal(morning(workDate, 9, 30)) {
		t.Fatalf("应按补拉到的班次写快照，实际 %v", row.ShiftOnTime)
	}
}

// TestPrebuildSkipsWhenShiftFetchFails 校验班次补拉失败时不建任何行（绝不写「有班次 id、没快照」的记录）。
func TestPrebuildSkipsWhenShiftFetchFails(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		wantErr  = errors.New("飞书班次接口不可用")
		fetcher  = &fakeShiftSource{err: wantErr}
		store    = &fakeStore{fetcher: fetcher}
	)
	outcomes, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{
		testPrebuildInput(33, workDate, "7647", "7709"),
	})
	if err != nil {
		t.Fatalf("单个班次补不到属于告警不失败，实际 %v", err)
	}
	if outcomes[0] != PrebuildSkipped {
		t.Fatalf("补拉失败应跳过，实际 %v", outcomes[0])
	}
	if len(store.inserted) != 0 {
		t.Fatalf("补拉失败不应建记录，实际建了 %d 行", len(store.inserted))
	}
}

// TestPrebuildSkipsDefaultShift 校验排到默认班次 "9" 时不建记录，且每次调用都仍然告警、仍然不建。
func TestPrebuildSkipsDefaultShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		fetcher  = &fakeShiftSource{mirrors: map[shiftKey]*entity.Shift{
			{appID: testAppID, shiftID: defaultShiftID}: testShift(defaultShiftID),
		}}
		store = &fakeStore{fetcher: fetcher}
		input = testPrebuildInput(34, workDate, "7647", defaultShiftID)
	)
	for round := 1; round <= 2; round++ {
		outcomes, err := newTestService(store, workDate).Prebuild(context.Background(), []PrebuildInput{input})
		if err != nil {
			t.Fatalf("第 %d 轮预建不应失败：%v", round, err)
		}
		if outcomes[0] != PrebuildSkipped {
			t.Fatalf("第 %d 轮排到默认班次应跳过，实际 %v", round, outcomes[0])
		}
	}
	if len(store.inserted) != 0 {
		t.Fatalf("默认班次不应建记录，实际建了 %d 行", len(store.inserted))
	}
	if len(fetcher.calls) != 0 {
		t.Fatalf("默认班次不需要补拉，实际调了 %d 次", len(fetcher.calls))
	}
}

// TestPrebuildEmptyInputs 校验空入参不查库。
func TestPrebuildEmptyInputs(t *testing.T) {
	store := &fakeStore{}
	outcomes, err := newTestService(store, time.Now()).Prebuild(context.Background(), nil)
	if err != nil || len(outcomes) != 0 {
		t.Fatalf("空入参应返回空结果，实际 outcomes=%d err=%v", len(outcomes), err)
	}
	if store.loadDailyCalls != 0 || store.insertCalls != 0 {
		t.Fatalf("空入参不应访问数据库：读=%d 写=%d", store.loadDailyCalls, store.insertCalls)
	}
}
