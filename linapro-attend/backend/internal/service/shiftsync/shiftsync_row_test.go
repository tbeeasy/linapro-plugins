// 本文件覆盖班次镜像行的解析：跨天 27:00、休息段、晚走晚到规则与多段规则取首段。
package shiftsync

import (
	"encoding/json"
	"testing"

	"linapro-lark-sdk/larkattend"
)

// TestParseClockMinutes 覆盖跨天写法与非法输入。
func TestParseClockMinutes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  int
	}{
		{name: "普通上班时间", input: "09:30", want: 570},
		{name: "跨天下班时间 27:00", input: "27:00", want: 1620},
		{name: "零点", input: "00:00", want: 0},
		{name: "带空格", input: " 19:30 ", want: 1170},
		{name: "空串按零处理", input: "", want: 0},
		{name: "缺少冒号", input: "2730", want: 0},
		{name: "分钟越界", input: "09:75", want: 0},
		{name: "小时非数字", input: "aa:30", want: 0},
		{name: "负小时", input: "-1:30", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseClockMinutes(tc.input); got != tc.want {
				t.Errorf("parseClockMinutes(%q) 期望 %d，实际 %d", tc.input, tc.want, got)
			}
		})
	}
}

// TestToShiftRowParsesCrossDayShift 校验跨天班次行的完整投影。
func TestToShiftRowParsesCrossDayShift(t *testing.T) {
	shift := larkattend.Shift{
		ShiftID:         "7709330164458474791",
		ShiftName:       "夜班",
		IsFlexible:      true,
		FlexibleMinutes: 30,
		PunchTimeRules: []larkattend.PunchTimeRule{
			{
				OnTime:                   "19:30",
				OffTime:                  "27:00",
				LateMinutesAsLate:        5,
				LateMinutesAsLack:        120,
				LateMinutesAsSeriousLate: 60,
				EarlyMinutesAsEarly:      5,
				EarlyMinutesAsLack:       120,
				OnAdvanceMinutes:         60,
				OffDelayMinutes:          120,
			},
			// 第二段属于多段班次，一期只取第一段。
			{OnTime: "09:00", OffTime: "18:00"},
		},
		RestRules: []larkattend.RestRule{
			{BeginTime: "23:00", EndTime: "24:00"},
			{BeginTime: "03:00", EndTime: "04:00"},
		},
		LateOffLateOnRules: []larkattend.LateOffLateOnRule{
			{LateOffMinutes: 60, LateOnMinutes: 30},
		},
	}

	row := toShiftRow("cli_hegs", shift)
	if row.AppID != "cli_hegs" || row.ShiftID != shift.ShiftID {
		t.Errorf("应用或班次标识不符合预期：%+v", row)
	}
	if row.OnTime != "19:30" || row.OffTime != "27:00" {
		t.Errorf("原值应原样保留，实际 on=%q off=%q", row.OnTime, row.OffTime)
	}
	if row.OnMinutes != 1170 || row.OffMinutes != 1620 {
		t.Errorf("分钟偏移不符合预期：on=%d off=%d", row.OnMinutes, row.OffMinutes)
	}
	if row.OnAdvanceMinutes != 60 || row.OffDelayMinutes != 120 {
		t.Errorf("打卡窗口偏置不符合预期：%+v", row)
	}
	if row.LateMinutesAsSeriousLate != 60 || row.LateMinutesAsLack != 120 || row.EarlyMinutesAsLack != 120 {
		t.Errorf("阈值不符合预期：%+v", row)
	}
	if row.IsFlexible != 1 || row.FlexibleMinutes != 30 {
		t.Errorf("弹性字段不符合预期：%+v", row)
	}
	// 多段规则只取第一段：若取了第二段，OnMinutes 会是 540。
	if row.OnMinutes == 540 {
		t.Errorf("多段打卡规则应只取第一段，实际取了第二段")
	}

	var segments []restSegment
	if err := json.Unmarshal([]byte(row.RestSegments), &segments); err != nil {
		t.Fatalf("休息段不是合法 JSON：%v（原始=%q）", err, row.RestSegments)
	}
	if len(segments) != 2 || segments[0].Start != "23:00" || segments[1].End != "04:00" {
		t.Errorf("休息段解析不符合预期：%+v", segments)
	}

	var rules []LateOffLateOnRule
	if err := json.Unmarshal([]byte(row.LateOffLateOnRule), &rules); err != nil {
		t.Fatalf("晚走晚到规则不是合法 JSON：%v（原始=%q）", err, row.LateOffLateOnRule)
	}
	if len(rules) != 1 || rules[0].LateOffMinutes != 60 || rules[0].LateOnMinutes != 30 {
		t.Errorf("晚走晚到规则解析不符合预期：%+v", rules)
	}
}

// TestToShiftRowWithoutPunchRules 校验没有打卡规则的班次不报错，时间列留空。
func TestToShiftRowWithoutPunchRules(t *testing.T) {
	row := toShiftRow("cli_xj", larkattend.Shift{ShiftID: "9", ShiftName: "休息日"})
	if row.OnTime != "" || row.OffMinutes != 0 || row.RestSegments != "" || row.LateOffLateOnRule != "" {
		t.Errorf("无规则班次应留空时间与 JSON 列：%+v", row)
	}
}

// TestEncodeRestSegmentsSkipsEmptyRules 校验全空的休息段不产生 JSON。
func TestEncodeRestSegmentsSkipsEmptyRules(t *testing.T) {
	if got := encodeRestSegments(nil); got != "" {
		t.Errorf("无休息段应返回空串，实际 %q", got)
	}
	if got := encodeRestSegments([]larkattend.RestRule{{}, {BeginTime: "", EndTime: ""}}); got != "" {
		t.Errorf("全空休息段应返回空串，实际 %q", got)
	}
}

// TestEncodeStringList 校验星期映射的 JSON 编码。
func TestEncodeStringList(t *testing.T) {
	if got := encodeStringList(nil); got != "" {
		t.Errorf("空列表应返回空串，实际 %q", got)
	}
	got := encodeStringList([]string{"11", "12", "0"})
	if got != `["11","12","0"]` {
		t.Errorf("星期映射编码不符合预期：%s", got)
	}
}

// TestToGroupRowProjectsFlags 校验考勤组布尔字段转为 0/1 标记。
func TestToGroupRowProjectsFlags(t *testing.T) {
	row := toGroupRow("cli_hegs", &larkattend.GroupDetail{
		GroupID:                  "7647",
		GroupName:                "客服组",
		GroupType:                2,
		PunchDayShiftIDs:         []string{"11", "12"},
		AllowRemedy:              true,
		RemedyLimitCount:         3,
		RemedyDateNum:            5,
		AllowOutPunch:            true,
		OutPunchNeedPostApproval: false,
		NeedPunchMemberCount:     18,
	})
	if row.AllowRemedy != 1 || row.AllowFieldPunch != 1 || row.FieldPunchNeedApproval != 0 {
		t.Errorf("布尔标记转换不符合预期：%+v", row)
	}
	if row.GroupType != 2 || row.NeedPunchMemberCount != 18 {
		t.Errorf("考勤组字段不符合预期：%+v", row)
	}
	if encodeStringList(row.PunchDayShiftIDs) != `["11","12"]` {
		t.Errorf("星期映射不符合预期：%s", encodeStringList(row.PunchDayShiftIDs))
	}
}

// TestDecodeRestSegments 校验休息段快照解码：分钟偏移（含 24 点以上写法）、编码往返、
// 空串 / 非法 JSON 返回 nil、起止非法或结束不晚于开始的段被跳过（任务 5.9，design D21）。
func TestDecodeRestSegments(t *testing.T) {
	encoded := encodeRestSegments([]larkattend.RestRule{
		{BeginTime: "12:30", EndTime: "14:00"},
		{BeginTime: "23:00", EndTime: "24:30"},
	})
	got := DecodeRestSegments(encoded)
	want := []RestSpan{{StartMinutes: 750, EndMinutes: 840}, {StartMinutes: 1380, EndMinutes: 1470}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("解码结果不符：期望 %+v，实际 %+v", want, got)
	}

	for name, raw := range map[string]string{"空串": "", "空白": "  ", "非法 JSON": "{"} {
		if spans := DecodeRestSegments(raw); spans != nil {
			t.Errorf("%s 应返回 nil，实际 %+v", name, spans)
		}
	}

	spans := DecodeRestSegments(`[{"start":"14:00","end":"12:30"},{"start":"x","end":"13:00"},{"start":"18:00","end":"18:30"}]`)
	if len(spans) != 1 || spans[0] != (RestSpan{StartMinutes: 1080, EndMinutes: 1110}) {
		t.Fatalf("应只保留合法的一段，实际 %+v", spans)
	}
}
