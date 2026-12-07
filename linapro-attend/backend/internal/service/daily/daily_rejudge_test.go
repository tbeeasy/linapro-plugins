// 本文件覆盖审批后的批量重算 Rejudge（任务 6.3，design D18）：只动范围内已有、快照齐全的有班次记录
// （含只因窗口未关而待处理的当天记录）、跳过快照缺失的待处理 / 休息 / 无记录的日期、固定查询次数、
// 单据撤回后覆盖类型与单据号被清空、范围首日的前一天单独读取，
// 以及 dailyRowFromEntity 逐列复制（漏一列会让 upsert 把该列写成表默认值）。
package daily

import (
	"context"
	"reflect"
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// rejudgeEmp 是重算用例的员工。
const rejudgeEmp int64 = 61

// shiftedDaily 构造一条已完成、带标准班次快照（09:30–18:30，午休 12:30–14:00，上班窗口到 11:30、
// 下班窗口到 19:30）的记录。
func shiftedDaily(day time.Time, checkIn, checkOut *time.Time) *entity.Daily {
	return &entity.Daily{
		Id:                       day.Unix(),
		TenantId:                 testTenant,
		AppId:                    testAppID,
		EmpId:                    rejudgeEmp,
		WorkDate:                 day,
		ScheduleStatus:           int(docenum.ScheduleShifted),
		Status:                   int(processDone),
		ShiftId:                  "1001",
		ShiftName:                "标准班",
		ShiftOnTime:              timePtr(morning(day, 9, 30)),
		ShiftOffTime:             timePtr(morning(day, 18, 30)),
		CheckinWindowStart:       timePtr(morning(day, 8, 30)),
		CheckinWindowEnd:         timePtr(morning(day, 11, 30)),
		CheckoutWindowStart:      timePtr(morning(day, 18, 30)),
		CheckoutWindowEnd:        timePtr(morning(day, 19, 30)),
		RestSegments:             lunchRestSegments,
		LateMinutesAsSeriousLate: 60,
		LateMinutesAsLack:        120,
		EarlyMinutesAsLack:       120,
		CheckInRecordId:          "in-" + day.Format(dateLayout),
		CheckOutRecordId:         "out-" + day.Format(dateLayout),
		CheckInTime:              checkIn,
		CheckOutTime:             checkOut,
		CheckInStatus:            int(statusLate),
		CheckOutStatus:           int(statusNormal),
		LateMinutes:              10,
	}
}

// findRow 在写回行里找某个考勤日；找不到返回 nil。
func findRow(rows []*do.Daily, day time.Time) *do.Daily {
	for _, row := range rows {
		if workDate, ok := row.WorkDate.(time.Time); ok && workDate.Equal(day) {
			return row
		}
	}
	return nil
}

// TestRejudgeOnlyRewritesJudgeableDays 校验只重算快照齐全的有班次记录，流水缺失的待处理、休息日、没有记录的日期都不写，
// 且一次重算固定 4 次数据库交互（区间 1、前一天 1、单据 1、upsert 1）。
func TestRejudgeOnlyRewritesJudgeableDays(t *testing.T) {
	var (
		day1 = judgeWorkDate // 2026-11-20：全天请假，原记录迟到
		day2 = day1.AddDate(0, 0, 1)
		day3 = day1.AddDate(0, 0, 2) // 待处理（引用流水缺失，没有班次快照）
		day4 = day1.AddDate(0, 0, 3) // 休息日
		// day5 没有每日记录
		day5    = day1.AddDate(0, 0, 4)
		pending = shiftedDaily(day3, timePtr(morning(day3, 9, 40)), nil)
		rest    = &entity.Daily{TenantId: testTenant, EmpId: rejudgeEmp, WorkDate: day4,
			ScheduleStatus: int(docenum.ScheduleRest), Status: int(processDone),
			CheckInStatus: int(statusRest), CheckOutStatus: int(statusRest)}
		store *fakeStore
	)
	// 与 buildRow 流水缺失分支一致：照写归属与打卡时间，不写快照、不判定。
	pending.Status = int(processPending)
	pending.Remark = remarkFlowMissing
	pending.ShiftOnTime, pending.ShiftOffTime = nil, nil
	pending.CheckinWindowStart, pending.CheckinWindowEnd = nil, nil
	pending.CheckoutWindowStart, pending.CheckoutWindowEnd = nil, nil
	pending.CheckInStatus, pending.CheckOutStatus, pending.LateMinutes = int(statusUndecided), int(statusUndecided), 0
	store = &fakeStore{
		dailies: dailyRowsMap(
			shiftedDaily(day1, timePtr(morning(day1, 9, 40)), timePtr(morning(day1, 18, 40))),
			shiftedDaily(day2, timePtr(morning(day2, 9, 40)), timePtr(morning(day2, 18, 40))),
			pending,
			rest,
		),
		docs: []*entity.Document{
			testDocument(rejudgeEmp, "LV-ALL-DAY", docenum.DocTypeLeave, morning(day1, 0, 0), morning(day1, 23, 59)),
		},
	}
	result, err := newTestService(store, day5.AddDate(0, 0, 1)).
		Rejudge(context.Background(), testTenant, rejudgeEmp, day1, day5)
	if err != nil {
		t.Fatalf("重算失败：%v", err)
	}
	if store.txCalls != 1 || store.lockCalls != 1 || store.loadDailyCalls != 1 || store.loadDocCalls != 1 || store.upsertCalls != 1 {
		t.Fatalf("重算应固定 1 个事务 + 4 次交互，实际 事务=%d 加锁=%d 前一天=%d 单据=%d 写回=%d",
			store.txCalls, store.lockCalls, store.loadDailyCalls, store.loadDocCalls, store.upsertCalls)
	}
	if result.Loaded != 4 || result.Rewritten != 2 || result.Skipped != 2 {
		t.Fatalf("读到 / 重算 / 跳过期望 4 / 2 / 2，实际 %+v", result)
	}
	if len(store.rows) != 2 || findRow(store.rows, day3) != nil || findRow(store.rows, day4) != nil || findRow(store.rows, day5) != nil {
		t.Fatalf("只应写回 day1 与 day2，实际写回 %d 行", len(store.rows))
	}

	covered := findRow(store.rows, day1)
	if covered.CheckInStatus != int(statusNormal) || covered.CheckOutStatus != int(statusNormal) ||
		covered.CheckInLeaveType != int(docenum.DocTypeLeave) || covered.CheckOutLeaveType != int(docenum.DocTypeLeave) ||
		covered.CheckInDocNo != "LV-ALL-DAY" || covered.LateMinutes != 0 {
		t.Fatalf("全天请假应两端记正常 + 请假并记录单据号、迟到分钟清零，实际 %+v", covered)
	}
	// 未被单据覆盖的一天按原打卡重判：09:40 迟到 10 分钟，快照与打卡列原样保留。
	untouched := findRow(store.rows, day2)
	if untouched.CheckInStatus != int(statusLate) || untouched.LateMinutes != 10 || untouched.CheckInDocNo != "" ||
		untouched.CheckInLeaveType != int(coverNone) {
		t.Fatalf("无单据的日期应按打卡判迟到 10 分钟，实际 %+v", untouched)
	}
	if untouched.CheckInRecordId != "in-"+day2.Format(dateLayout) || untouched.ShiftName != "标准班" {
		t.Fatalf("重算不应改动归属与班次快照，实际 %+v", untouched)
	}
	// 单据窗口按区间铺开：首日前一天 0 点到末日后两天。
	if !store.loadedDocs.from.Equal(day1.AddDate(0, 0, -1)) || !store.loadedDocs.to.Equal(day5.AddDate(0, 0, 2)) {
		t.Fatalf("单据窗口不对：%s ~ %s", store.loadedDocs.from, store.loadedDocs.to)
	}
}

// TestRejudgeOpenDayCoveredByLeave 校验当天还没结束就审批通过的下午请假（14:00–18:30）：
// 记录只因下班窗口未关而待处理，或中午的下班卡已被判早退，都必须参与重算（2026-11-24 用户修正决策 6），
// 下班端改按基准 12:30 判定（design D21）：
//   - 中午 12:35 已打下班卡：由早退改判正常，覆盖类型记请假，记录置为已完成；
//   - 还没打下班卡：下班端保持未判定、记录仍为待处理，覆盖类型与单据号照写，窗口关闭后由缺卡结算补缺卡。
func TestRejudgeOpenDayCoveredByLeave(t *testing.T) {
	day := judgeWorkDate
	cases := []struct {
		name       string
		checkOut   *time.Time
		before     checkStatus
		beforeProc processStatus
		wantOut    checkStatus
		wantProc   processStatus
	}{
		{name: "中午已打下班卡", checkOut: timePtr(morning(day, 12, 35)),
			before: statusLack, beforeProc: processDone, wantOut: statusNormal, wantProc: processDone},
		{name: "还没打下班卡", checkOut: nil,
			before: statusUndecided, beforeProc: processPending, wantOut: statusUndecided, wantProc: processPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 09:20 打了上班卡（应上班 09:30，正常），下班窗口 19:30 才关，此刻 15:00。
			open := shiftedDaily(day, timePtr(morning(day, 9, 20)), tc.checkOut)
			open.Status = int(tc.beforeProc)
			open.CheckInStatus, open.CheckOutStatus, open.LateMinutes = int(statusNormal), int(tc.before), 0
			store := &fakeStore{
				dailies: dailyRowsMap(open),
				docs: []*entity.Document{
					testDocument(rejudgeEmp, "LV-AFTERNOON", docenum.DocTypeLeave, morning(day, 14, 0), morning(day, 18, 30)),
				},
			}
			result, err := newTestService(store, morning(day, 15, 0)).
				Rejudge(context.Background(), testTenant, rejudgeEmp, day.AddDate(0, 0, -1), day)
			if err != nil {
				t.Fatalf("重算失败：%v", err)
			}
			if result.Rewritten != 1 || result.Skipped != 0 {
				t.Fatalf("快照齐全的当天记录必须重算，实际 %+v", result)
			}
			row := findRow(store.rows, day)
			if row == nil {
				t.Fatal("当天记录没有写回")
			}
			if row.CheckOutStatus != int(tc.wantOut) || row.Status != int(tc.wantProc) || row.EarlyMinutes != 0 {
				t.Fatalf("下班端应为 %v、处理状态 %v，实际 下班=%v 状态=%v 早走=%v",
					tc.wantOut, tc.wantProc, row.CheckOutStatus, row.Status, row.EarlyMinutes)
			}
			if row.CheckOutLeaveType != int(docenum.DocTypeLeave) || row.CheckOutDocNo != "LV-AFTERNOON" {
				t.Fatalf("下班端覆盖类型应记请假并记录单据号，实际 %v / %v", row.CheckOutLeaveType, row.CheckOutDocNo)
			}
			if row.CheckInStatus != int(statusNormal) || row.CheckInLeaveType != int(coverNone) {
				t.Fatalf("上班端应保持正常且无覆盖，实际 %v / %v", row.CheckInStatus, row.CheckInLeaveType)
			}
		})
	}
}

// TestRejudgeClearsDocNoAfterRevoke 校验单据撤销后重算：覆盖类型与单据号被清空，恢复按打卡判定。
func TestRejudgeClearsDocNoAfterRevoke(t *testing.T) {
	day := judgeWorkDate
	row := shiftedDaily(day, timePtr(morning(day, 9, 45)), timePtr(morning(day, 18, 40)))
	row.CheckInStatus, row.CheckOutStatus = int(statusNormal), int(statusNormal)
	row.CheckInLeaveType, row.CheckOutLeaveType = int(docenum.DocTypeLeave), int(docenum.DocTypeLeave)
	row.CheckInDocNo, row.CheckOutDocNo, row.LateMinutes = "LV-OLD", "LV-OLD", 0
	store := &fakeStore{dailies: dailyRowsMap(row)}

	if _, err := newTestService(store, day.AddDate(0, 0, 1)).
		Rejudge(context.Background(), testTenant, rejudgeEmp, day.AddDate(0, 0, -1), day); err != nil {
		t.Fatalf("重算失败：%v", err)
	}
	got := findRow(store.rows, day)
	if got == nil {
		t.Fatal("应写回该日")
	}
	if got.CheckInDocNo != "" || got.CheckOutDocNo != "" ||
		got.CheckInLeaveType != int(coverNone) || got.CheckOutLeaveType != int(coverNone) {
		t.Fatalf("单据撤销后覆盖类型与单据号应清空，实际 %+v", got)
	}
	if got.CheckInStatus != int(statusLate) || got.LateMinutes != 15 || got.CheckOutStatus != int(statusNormal) {
		t.Fatalf("应恢复按打卡判定（迟到 15 分钟、下班正常），实际 %+v", got)
	}
}

// TestRejudgeReadsPreviousDaySeparately 校验范围首日的前一天单独读取并用于晚走晚到：
// 前一天 19:30 下班（晚走 60 分钟），规则放宽 30 分钟，首日 10:00 打卡应判正常。
func TestRejudgeReadsPreviousDaySeparately(t *testing.T) {
	var (
		day      = judgeWorkDate
		previous = day.AddDate(0, 0, -1)
		row      = shiftedDaily(day, timePtr(morning(day, 10, 0)), timePtr(morning(day, 18, 40)))
		store    = &fakeStore{
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: rejudgeEmp, workDate: day.Format(dateLayout)}: row,
				{tenantID: testTenant, empID: rejudgeEmp, workDate: previous.Format(dateLayout)}: {
					TenantId: testTenant, EmpId: rejudgeEmp, WorkDate: previous,
					ScheduleStatus: int(docenum.ScheduleShifted),
					ShiftOffTime:   timePtr(morning(previous, 18, 30)),
					CheckOutTime:   timePtr(morning(previous, 19, 30)),
				},
			},
		}
	)
	row.LateOffLateOnRule = `[{"late_off_minutes":60,"late_on_minutes":30}]`

	if _, err := newTestService(store, day.AddDate(0, 0, 1)).
		Rejudge(context.Background(), testTenant, rejudgeEmp, day, day); err != nil {
		t.Fatalf("重算失败：%v", err)
	}
	want := dailyKey{tenantID: testTenant, empID: rejudgeEmp, workDate: previous.Format(dateLayout)}
	if len(store.loadedDailyKeys) != 1 || store.loadedDailyKeys[0] != want {
		t.Fatalf("应单独读取范围首日的前一天 %+v，实际 %+v", want, store.loadedDailyKeys)
	}
	if got := findRow(store.rows, day); got == nil || got.CheckInStatus != int(statusNormal) {
		t.Fatalf("前一天晚走应放宽上班时间，10:00 打卡应为正常，实际 %+v", got)
	}
}

// TestRejudgeEmptyRange 校验区间颠倒或范围内没有记录时不查单据、不写库。
func TestRejudgeEmptyRange(t *testing.T) {
	store := &fakeStore{}
	svc := newTestService(store, judgeWorkDate)
	if _, err := svc.Rejudge(context.Background(), testTenant, rejudgeEmp, judgeWorkDate, judgeWorkDate.AddDate(0, 0, -1)); err != nil {
		t.Fatalf("区间颠倒不应报错：%v", err)
	}
	if store.lockCalls != 0 {
		t.Fatal("区间颠倒不应查库")
	}
	if _, err := svc.Rejudge(context.Background(), testTenant, rejudgeEmp, judgeWorkDate, judgeWorkDate); err != nil {
		t.Fatalf("没有记录不应报错：%v", err)
	}
	if store.lockCalls != 1 || store.loadDocCalls != 0 || store.upsertCalls != 0 {
		t.Fatalf("没有记录时只加锁读区间一次，实际 加锁=%d 单据=%d 写回=%d",
			store.lockCalls, store.loadDocCalls, store.upsertCalls)
	}
}

// TestDailyRowFromEntityCopiesEveryColumn 校验转换函数给每个业务列都赋了值。
//
// 除自增主键与自动时间列外，DO 的每个字段都必须非 nil：upsert 按显式全列清单整行覆盖，
// nil 字段会被 ORM 跳过，最终以表默认值覆盖旧值（任务 5.6）。新增列时若忘了同步本函数，本用例失败。
func TestDailyRowFromEntityCopiesEveryColumn(t *testing.T) {
	day := judgeWorkDate
	row := dailyRowFromEntity(shiftedDaily(day, timePtr(morning(day, 9, 0)), timePtr(morning(day, 18, 30))), day)
	skipped := map[string]bool{"Id": true, "CreatedAt": true, "UpdatedAt": true}
	value := reflect.ValueOf(row).Elem()
	for i := 0; i < value.NumField(); i++ {
		field := value.Type().Field(i)
		// g.Meta 等非 any 字段不是数据列，跳过。
		if !field.IsExported() || skipped[field.Name] || value.Field(i).Kind() != reflect.Interface {
			continue
		}
		if value.Field(i).IsNil() {
			t.Errorf("dailyRowFromEntity 漏了列 %s", field.Name)
		}
	}
}
