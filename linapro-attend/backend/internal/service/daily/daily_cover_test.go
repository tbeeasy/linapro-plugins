// 本文件覆盖请假与弹性调休的单据覆盖（任务 5.5 / 5.9，design D21）：
// 覆盖认定（交集看原班次、上班端看晚走晚到放宽后）、休息段边界、两张单据夹出整天、
// 被覆盖端按新基准判定、上班窗口按新基准重算、晚走晚到与请假基准取较晚者，以及撤回后清空。
package daily

import (
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// lunchRestSegments 是测试用的午休快照：12:30–14:00。
const lunchRestSegments = `[{"start":"12:30","end":"14:00"}]`

// testDocument 构造一条已通过的请假 / 弹性调休单据。
func testDocument(empID int64, docNo string, kind docenum.DocType, start, end time.Time) *entity.Document {
	return &entity.Document{
		DocNo:     docNo,
		DocType:   int(kind),
		EmpId:     empID,
		Status:    int(docenum.DocStatusApproved),
		StartTime: &start,
		EndTime:   &end,
	}
}

// lunchShift 返回带午休 12:30–14:00 的标准班次（09:30–18:30，阈值同 testShift）。
func lunchShift() *entity.Shift {
	shift := testShift("1001")
	shift.RestSegments = lunchRestSegments
	return shift
}

// standardCoverInput 返回 09:30–18:30、午休 12:30–14:00、不放宽的覆盖输入。
func standardCoverInput(empID int64) coverInput {
	return coverInput{
		shiftOn:   morning(judgeWorkDate, 9, 30),
		shiftOff:  morning(judgeWorkDate, 18, 30),
		allowedOn: morning(judgeWorkDate, 9, 30),
		rests:     restWindowsOf(lunchRestSegments, judgeWorkDate),
		empID:     empID,
	}
}

// coverWrite 用带午休的班次写一行每日记录并返回，now 为判定时刻。
func coverWrite(
	t *testing.T, empID int64, docs []*entity.Document, inAt, outAt *time.Time, now time.Time,
) *coverRow {
	t.Helper()
	var (
		workDate = judgeWorkDate
		flows    = map[string]*entity.Flow{}
		inID     string
		outID    string
	)
	if inAt != nil {
		inID = "in-cover"
		flows[inID] = testFlow(inID, *inAt, 0)
	}
	if outAt != nil {
		outID = "out-cover"
		flows[outID] = testFlow(outID, *outAt, 0)
	}
	store := &fakeStore{
		shifts: map[shiftKey]*entity.Shift{{appID: testAppID, shiftID: "1001"}: lunchShift()},
		flows:  flows,
		docs:   docs,
	}
	writeRound(t, store, now, []attribution.Subject{
		testSubject(empID, workDate, testTask(workDate, "1001", inID, outID)),
	})
	row := rowOf(t, store.rows, empID, workDate)
	return &coverRow{
		inStatus:  intOf(t, row.CheckInStatus, "check_in_status"),
		outStatus: intOf(t, row.CheckOutStatus, "check_out_status"),
		inType:    intOf(t, row.CheckInLeaveType, "check_in_leave_type"),
		outType:   intOf(t, row.CheckOutLeaveType, "check_out_leave_type"),
		inDocNo:   stringOf(t, row.CheckInDocNo, "check_in_doc_no"),
		outDocNo:  stringOf(t, row.CheckOutDocNo, "check_out_doc_no"),
		late:      intOf(t, row.LateMinutes, "late_minutes"),
		early:     intOf(t, row.EarlyMinutes, "early_minutes"),
		status:    intOf(t, row.Status, "status"),
	}
}

// coverRow 是写入结果里与覆盖判定相关的列。
type coverRow struct {
	inStatus, outStatus int
	inType, outType     int
	inDocNo, outDocNo   string
	late, early         int
	status              int
}

// at 返回考勤日 hh:mm 的时间指针。
func at(hour, minute int) *time.Time {
	value := morning(judgeWorkDate, hour, minute)
	return &value
}

// afterWindows 是两端窗口都已关闭的判定时刻（下班窗口 18:30 + 60 分钟 = 19:30）。
func afterWindows() time.Time {
	return morning(judgeWorkDate, 20, 0)
}

// TestApplyCoverageWholeDay 校验一张单据覆盖整个班次时两端都被覆盖、判为整天，并记下单据号。
func TestApplyCoverageWholeDay(t *testing.T) {
	docs := []*entity.Document{
		testDocument(31, "LEAVE-1", docenum.DocTypeLeave, morning(judgeWorkDate, 0, 0), morning(judgeWorkDate, 23, 59)),
	}
	cover := applyCoverage(docs, standardCoverInput(31))
	if !cover.full || cover.in.kind != docenum.DocTypeLeave || cover.out.kind != docenum.DocTypeLeave {
		t.Fatalf("整天覆盖应识别为请假，实际 %+v", cover)
	}
	if cover.in.docNo != "LEAVE-1" || cover.out.docNo != "LEAVE-1" {
		t.Fatalf("两端都应记录依据单据号，实际 %q / %q", cover.in.docNo, cover.out.docNo)
	}

	flexDocs := []*entity.Document{
		testDocument(32, "FLEX-1", docenum.DocTypeFlexRest, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 18, 30)),
	}
	if cover = applyCoverage(flexDocs, standardCoverInput(32)); !cover.full || cover.in.kind != docenum.DocTypeFlexRest {
		t.Fatalf("弹性调休覆盖整个班次应识别为整天，实际 %+v", cover)
	}
}

// TestApplyCoverageTwoDocsMakeWholeDay 校验上午 + 下午两张单据夹住午休时按整天覆盖（2026-11-26 用户确认）。
func TestApplyCoverageTwoDocsMakeWholeDay(t *testing.T) {
	docs := []*entity.Document{
		testDocument(33, "AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 12, 30)),
		testDocument(33, "PM", docenum.DocTypeFlexRest, morning(judgeWorkDate, 14, 0), morning(judgeWorkDate, 18, 30)),
	}
	cover := applyCoverage(docs, standardCoverInput(33))
	if !cover.full {
		t.Fatalf("上班基准 14:00 不早于下班基准 12:30，应按整天覆盖，实际 %+v", cover)
	}
	if cover.in.docNo != "AM" || cover.in.kind != docenum.DocTypeLeave ||
		cover.out.docNo != "PM" || cover.out.kind != docenum.DocTypeFlexRest {
		t.Fatalf("两端应各记各自的单据，实际 %+v", cover)
	}
}

// TestApplyCoverageRestBoundaries 校验单据边界落在休息段内时推到休息段另一端（design D21）。
func TestApplyCoverageRestBoundaries(t *testing.T) {
	inCases := []struct {
		name string
		end  time.Time
		want time.Time
	}{
		{name: "结束恰好等于午休开始取午休结束", end: morning(judgeWorkDate, 12, 30), want: morning(judgeWorkDate, 14, 0)},
		{name: "结束落在午休中取午休结束", end: morning(judgeWorkDate, 13, 0), want: morning(judgeWorkDate, 14, 0)},
		{name: "结束恰好等于午休结束", end: morning(judgeWorkDate, 14, 0), want: morning(judgeWorkDate, 14, 0)},
		{name: "结束在午休前直接用单据结束", end: morning(judgeWorkDate, 11, 0), want: morning(judgeWorkDate, 11, 0)},
	}
	for _, tc := range inCases {
		t.Run("上班端/"+tc.name, func(t *testing.T) {
			docs := []*entity.Document{testDocument(34, "AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), tc.end)}
			cover := applyCoverage(docs, standardCoverInput(34))
			if !cover.in.covered() || cover.out.covered() || !cover.in.base.Equal(tc.want) {
				t.Fatalf("上班基准应为 %s，实际 %+v", tc.want.Format(time.TimeOnly), cover)
			}
		})
	}

	outCases := []struct {
		name  string
		start time.Time
		want  time.Time
	}{
		{name: "开始恰好等于午休结束取午休开始", start: morning(judgeWorkDate, 14, 0), want: morning(judgeWorkDate, 12, 30)},
		{name: "开始落在午休中取午休开始", start: morning(judgeWorkDate, 13, 0), want: morning(judgeWorkDate, 12, 30)},
		{name: "开始恰好等于午休开始", start: morning(judgeWorkDate, 12, 30), want: morning(judgeWorkDate, 12, 30)},
		{name: "开始在午休后直接用单据开始", start: morning(judgeWorkDate, 15, 0), want: morning(judgeWorkDate, 15, 0)},
	}
	for _, tc := range outCases {
		t.Run("下班端/"+tc.name, func(t *testing.T) {
			docs := []*entity.Document{testDocument(35, "PM", docenum.DocTypeLeave, tc.start, morning(judgeWorkDate, 18, 30))}
			cover := applyCoverage(docs, standardCoverInput(35))
			if !cover.out.covered() || cover.in.covered() || !cover.out.base.Equal(tc.want) {
				t.Fatalf("下班基准应为 %s，实际 %+v", tc.want.Format(time.TimeOnly), cover)
			}
		})
	}
}

// TestApplyCoverageWithLateOnAllowance 校验晚走晚到放宽时的覆盖认定与基准（2026-11-26 用户确认）：
// 交集看原班次、上班端看放宽后的应上班，基准与放宽后的应上班取较晚者、不相加。
func TestApplyCoverageWithLateOnAllowance(t *testing.T) {
	cases := []struct {
		name      string
		start     time.Time
		end       time.Time
		allowedOn time.Time
		want      time.Time
	}{
		{
			name:  "只请到 10:00、放宽到 10:30 取 10:30",
			start: morning(judgeWorkDate, 9, 30), end: morning(judgeWorkDate, 10, 0),
			allowedOn: morning(judgeWorkDate, 10, 30), want: morning(judgeWorkDate, 10, 30),
		},
		{
			name:  "请到 11:00、放宽到 10:00 取 11:00",
			start: morning(judgeWorkDate, 9, 30), end: morning(judgeWorkDate, 11, 0),
			allowedOn: morning(judgeWorkDate, 10, 0), want: morning(judgeWorkDate, 11, 0),
		},
		{
			name:  "开始晚于原上班但不晚于放宽后仍覆盖上班端",
			start: morning(judgeWorkDate, 9, 45), end: morning(judgeWorkDate, 12, 30),
			allowedOn: morning(judgeWorkDate, 10, 0), want: morning(judgeWorkDate, 14, 0),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := standardCoverInput(36)
			input.allowedOn = tc.allowedOn
			docs := []*entity.Document{testDocument(36, "AM", docenum.DocTypeLeave, tc.start, tc.end)}
			cover := applyCoverage(docs, input)
			if !cover.in.covered() || cover.in.docNo != "AM" || !cover.in.base.Equal(tc.want) {
				t.Fatalf("上班端应被覆盖、基准 %s，实际 %+v", tc.want.Format(time.TimeOnly), cover)
			}
		})
	}
}

// TestApplyCoverageIgnoresUnrelated 校验与原班次无交集、别人的、时间缺失的、只落在班中的单据都不覆盖任何一端。
func TestApplyCoverageIgnoresUnrelated(t *testing.T) {
	cases := []struct {
		name  string
		empID int64
		docs  []*entity.Document
	}{
		{name: "别人的单据", empID: 99, docs: []*entity.Document{
			testDocument(37, "OTHER", docenum.DocTypeLeave, morning(judgeWorkDate, 0, 0), morning(judgeWorkDate, 23, 0)),
		}},
		{name: "时间缺失", empID: 37, docs: []*entity.Document{
			{DocNo: "NO-TIME", DocType: int(docenum.DocTypeLeave), EmpId: 37, Status: int(docenum.DocStatusApproved)},
		}},
		{name: "与班次无交集", empID: 37, docs: []*entity.Document{
			testDocument(37, "BEFORE", docenum.DocTypeLeave, morning(judgeWorkDate, 5, 0), morning(judgeWorkDate, 9, 30)),
		}},
		{name: "只落在班中", empID: 37, docs: []*entity.Document{
			testDocument(37, "MIDDLE", docenum.DocTypeLeave, morning(judgeWorkDate, 10, 30), morning(judgeWorkDate, 11, 30)),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if cover := applyCoverage(tc.docs, standardCoverInput(tc.empID)); cover.in.covered() || cover.out.covered() || cover.full {
				t.Fatalf("不应覆盖任何一端，实际 %+v", cover)
			}
		})
	}
}

// TestWriteMorningLeaveJudgesAgainstRestEnd 校验上午请假 09:30–12:30（午休 12:30–14:00）时上班基准为 14:00：
// 13:50 打卡正常，14:10 打卡迟到 10 分钟，覆盖类型都记请假。
func TestWriteMorningLeaveJudgesAgainstRestEnd(t *testing.T) {
	docs := []*entity.Document{
		testDocument(41, "LV-AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 12, 30)),
	}
	cases := []struct {
		name     string
		checkIn  *time.Time
		wantIn   checkStatus
		wantLate int
	}{
		{name: "13:50 正常", checkIn: at(13, 50), wantIn: statusNormal, wantLate: 0},
		{name: "14:10 迟到 10 分钟", checkIn: at(14, 10), wantIn: statusLate, wantLate: 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := coverWrite(t, 41, docs, tc.checkIn, at(18, 30), afterWindows())
			if row.inStatus != int(tc.wantIn) || row.late != tc.wantLate {
				t.Fatalf("上班端应为 %v / %d 分钟，实际 %d / %d 分钟", tc.wantIn, tc.wantLate, row.inStatus, row.late)
			}
			if row.inType != int(docenum.DocTypeLeave) || row.inDocNo != "LV-AM" {
				t.Fatalf("上班端覆盖类型应记请假并记录单据号，实际 %d / %q", row.inType, row.inDocNo)
			}
			if row.outStatus != int(statusNormal) || row.outType != int(coverNone) || row.outDocNo != "" {
				t.Fatalf("未被覆盖的下班端应照常判正常、无覆盖，实际 %+v", row)
			}
			if row.status != int(processDone) {
				t.Fatalf("两端都有结论时应为已完成，实际 %d", row.status)
			}
		})
	}
}

// TestWriteMorningLeaveMovesCheckinWindow 校验上班端被覆盖后上班窗口终点按新基准重算：
// 原窗口 11:30 已关，新窗口 14:00 + 120 = 16:00 未关，没卡时上班端保持未判定、整行待处理，不判缺卡。
func TestWriteMorningLeaveMovesCheckinWindow(t *testing.T) {
	docs := []*entity.Document{
		testDocument(42, "LV-AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 12, 30)),
	}
	row := coverWrite(t, 42, docs, nil, nil, morning(judgeWorkDate, 14, 30))
	if row.inStatus != int(statusUndecided) || row.status != int(processPending) {
		t.Fatalf("新上班窗口未关时上班端应未判定、记录待处理，实际 上班=%d 状态=%d", row.inStatus, row.status)
	}

	row = coverWrite(t, 42, docs, nil, at(18, 30), morning(judgeWorkDate, 16, 30))
	if row.inStatus != int(statusLack) || row.inType != int(docenum.DocTypeLeave) {
		t.Fatalf("新上班窗口关闭后仍没卡应记缺卡、覆盖类型仍为请假，实际 %+v", row)
	}
}

// TestWriteAfternoonLeaveJudgesAgainstRestStart 校验下午请假 14:00–18:30 时下班基准为 12:30：
// 12:35 正常、12:20 早退 10 分钟、没卡且窗口关闭记缺卡、窗口未关保持未判定。
func TestWriteAfternoonLeaveJudgesAgainstRestStart(t *testing.T) {
	docs := []*entity.Document{
		testDocument(43, "LV-PM", docenum.DocTypeLeave, morning(judgeWorkDate, 14, 0), morning(judgeWorkDate, 18, 30)),
	}
	cases := []struct {
		name       string
		checkOut   *time.Time
		now        time.Time
		wantOut    checkStatus
		wantEarly  int
		wantStatus processStatus
	}{
		{name: "12:35 正常", checkOut: at(12, 35), now: afterWindows(), wantOut: statusNormal, wantStatus: processDone},
		{name: "12:20 早退 10 分钟", checkOut: at(12, 20), now: afterWindows(), wantOut: statusEarly, wantEarly: 10, wantStatus: processDone},
		{name: "无卡窗口关闭记缺卡", checkOut: nil, now: afterWindows(), wantOut: statusLack, wantStatus: processDone},
		{name: "无卡窗口未关保持未判定", checkOut: nil, now: morning(judgeWorkDate, 15, 0), wantOut: statusUndecided, wantStatus: processPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := coverWrite(t, 43, docs, at(9, 30), tc.checkOut, tc.now)
			if row.outStatus != int(tc.wantOut) || row.early != tc.wantEarly || row.status != int(tc.wantStatus) {
				t.Fatalf("下班端应为 %v / %d 分钟 / 处理状态 %v，实际 %+v", tc.wantOut, tc.wantEarly, tc.wantStatus, row)
			}
			if row.outType != int(docenum.DocTypeLeave) || row.outDocNo != "LV-PM" {
				t.Fatalf("下班端覆盖类型应记请假并记录单据号，实际 %d / %q", row.outType, row.outDocNo)
			}
			if row.inStatus != int(statusNormal) || row.inType != int(coverNone) {
				t.Fatalf("未被覆盖的上班端应照常判正常，实际 %+v", row)
			}
		})
	}
}

// TestWriteLeaveFrom1500UsesDocStart 校验请假 15:00–18:30 时下班基准为 15:00（不在休息段内，直接用单据开始）。
func TestWriteLeaveFrom1500UsesDocStart(t *testing.T) {
	docs := []*entity.Document{
		testDocument(44, "LV-15", docenum.DocTypeLeave, morning(judgeWorkDate, 15, 0), morning(judgeWorkDate, 18, 30)),
	}
	if row := coverWrite(t, 44, docs, at(9, 30), at(15, 0), afterWindows()); row.outStatus != int(statusNormal) {
		t.Fatalf("15:00 下班不早于基准 15:00，应为正常，实际 %+v", row)
	}
	if row := coverWrite(t, 44, docs, at(9, 30), at(14, 50), afterWindows()); row.outStatus != int(statusEarly) || row.early != 10 {
		t.Fatalf("14:50 下班早于基准 15:00 应早退 10 分钟，实际 %+v", row)
	}
}

// TestWriteWholeDayLeaveNeedsNoPunch 校验整天覆盖（一张单据或上午 + 下午两张）两端记正常、覆盖类型记单据类型，不要求打卡。
func TestWriteWholeDayLeaveNeedsNoPunch(t *testing.T) {
	cases := []struct {
		name              string
		docs              []*entity.Document
		inDocNo, outDocNo string
		inType, outType   docenum.DocType
	}{
		{
			name: "一张单据覆盖整天",
			docs: []*entity.Document{
				testDocument(45, "LV-ALL", docenum.DocTypeLeave, morning(judgeWorkDate, 0, 0), morning(judgeWorkDate, 23, 59)),
			},
			inDocNo: "LV-ALL", outDocNo: "LV-ALL", inType: docenum.DocTypeLeave, outType: docenum.DocTypeLeave,
		},
		{
			name: "上午请假加下午弹性调休",
			docs: []*entity.Document{
				testDocument(45, "LV-AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 12, 30)),
				testDocument(45, "FR-PM", docenum.DocTypeFlexRest, morning(judgeWorkDate, 14, 0), morning(judgeWorkDate, 18, 30)),
			},
			inDocNo: "LV-AM", outDocNo: "FR-PM", inType: docenum.DocTypeLeave, outType: docenum.DocTypeFlexRest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := coverWrite(t, 45, tc.docs, nil, nil, afterWindows())
			if row.inStatus != int(statusNormal) || row.outStatus != int(statusNormal) {
				t.Fatalf("整天覆盖两端都应记正常、不判缺卡，实际 %+v", row)
			}
			if row.inType != int(tc.inType) || row.outType != int(tc.outType) ||
				row.inDocNo != tc.inDocNo || row.outDocNo != tc.outDocNo {
				t.Fatalf("覆盖类型与单据号不符，实际 %+v", row)
			}
			if row.status != int(processDone) || row.late != 0 || row.early != 0 {
				t.Fatalf("整天覆盖应为已完成且不计分钟，实际 %+v", row)
			}
		})
	}
}

// TestWriteFlexRestKeepsStatusAndType 校验弹性调休覆盖 17:00–18:30、17:10 下班记正常 + 覆盖类型弹性调休。
func TestWriteFlexRestKeepsStatusAndType(t *testing.T) {
	docs := []*entity.Document{
		testDocument(46, "FR-1", docenum.DocTypeFlexRest, morning(judgeWorkDate, 17, 0), morning(judgeWorkDate, 18, 30)),
	}
	row := coverWrite(t, 46, docs, at(9, 30), at(17, 10), afterWindows())
	if row.outStatus != int(statusNormal) || row.early != 0 || row.outType != int(docenum.DocTypeFlexRest) || row.outDocNo != "FR-1" {
		t.Fatalf("下班端应为正常 + 弹性调休，实际 %+v", row)
	}
}

// TestWriteLateOnAllowanceTakesLaterBase 校验晚走晚到与请假基准取较晚者、不相加：
// 请假 09:30–10:00，前一天晚走 60 分钟放宽 60 分钟（应上班 10:30），10:25 正常、10:35 迟到 5 分钟。
func TestWriteLateOnAllowanceTakesLaterBase(t *testing.T) {
	cases := []struct {
		name     string
		checkIn  *time.Time
		wantIn   checkStatus
		wantLate int
	}{
		{name: "10:25 正常", checkIn: at(10, 25), wantIn: statusNormal},
		// 若误把两者相加（10:00 + 60 = 11:00），10:35 会被判正常。
		{name: "10:35 迟到 5 分钟", checkIn: at(10, 35), wantIn: statusLate, wantLate: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				workDate = judgeWorkDate
				previous = workDate.AddDate(0, 0, -1)
				shift    = lunchShift()
				prevOff  = morning(previous, 18, 30)
				prevOut  = morning(previous, 19, 30)
			)
			shift.LateOffLateOnRule = `[{"late_off_minutes":60,"late_on_minutes":60}]`
			store := &fakeStore{
				shifts: map[shiftKey]*entity.Shift{{appID: testAppID, shiftID: "1001"}: shift},
				flows: map[string]*entity.Flow{
					"in-1":  testFlow("in-1", *tc.checkIn, 0),
					"out-1": testFlow("out-1", morning(workDate, 18, 30), 0),
				},
				docs: []*entity.Document{
					testDocument(47, "LV-EARLY", docenum.DocTypeLeave, morning(workDate, 9, 30), morning(workDate, 10, 0)),
				},
				dailies: map[dailyKey]*entity.Daily{
					{tenantID: testTenant, empID: 47, workDate: previous.Format(dateLayout)}: {
						ScheduleStatus: int(docenum.ScheduleShifted), ShiftOffTime: &prevOff, CheckOutTime: &prevOut,
					},
				},
			}
			writeRound(t, store, afterWindows(), []attribution.Subject{
				testSubject(47, workDate, testTask(workDate, "1001", "in-1", "out-1")),
			})
			row := rowOf(t, store.rows, 47, workDate)
			if intOf(t, row.CheckInStatus, "check_in_status") != int(tc.wantIn) || intOf(t, row.LateMinutes, "late_minutes") != tc.wantLate {
				t.Fatalf("上班端应为 %v / %d 分钟，实际 %v / %v", tc.wantIn, tc.wantLate, row.CheckInStatus, row.LateMinutes)
			}
			if intOf(t, row.CheckInLeaveType, "check_in_leave_type") != int(docenum.DocTypeLeave) {
				t.Fatalf("上班端覆盖类型应记请假，实际 %v", row.CheckInLeaveType)
			}
		})
	}
}

// TestWriteClearsCoverageAfterDocumentRevoked 校验单据不再命中时重算把覆盖类型与单据号清空、恢复按应上班判定。
func TestWriteClearsCoverageAfterDocumentRevoked(t *testing.T) {
	docs := []*entity.Document{
		testDocument(48, "LV-AM", docenum.DocTypeLeave, morning(judgeWorkDate, 9, 30), morning(judgeWorkDate, 12, 30)),
	}
	first := coverWrite(t, 48, docs, at(13, 50), at(18, 30), afterWindows())
	if first.inDocNo != "LV-AM" || first.inType != int(docenum.DocTypeLeave) || first.inStatus != int(statusNormal) {
		t.Fatalf("第一轮应按请假基准判正常并记录覆盖，前提不成立：%+v", first)
	}

	// 单据撤回后不再出现在查询结果里：覆盖类型与单据号清空，13:50 按 09:30 判为缺卡（晚 260 分钟超过 120）。
	second := coverWrite(t, 48, nil, at(13, 50), at(18, 30), afterWindows())
	if second.inDocNo != "" || second.inType != int(coverNone) || second.outType != int(coverNone) {
		t.Fatalf("撤回后覆盖类型与单据号应清空，实际 %+v", second)
	}
	if second.inStatus != int(statusLack) {
		t.Fatalf("撤回后应按应上班 09:30 判定（超过按缺卡计阈值记缺卡），实际 %+v", second)
	}
}
