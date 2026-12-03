// 本文件把飞书考勤组与班次投影为镜像表行，并负责班次时间解析。
//
// 时间解析约定（design D16）：
//   - 飞书用「24 小时累加」写法表达跨天，例如 "27:00" 表示次日 03:00；
//   - on_time / off_time 原值原样保留，同时存分钟偏移（"27:00" → 1620），
//     判定侧只用分钟偏移，避免每次判定重复解析字符串；
//   - 休息段与晚走晚到规则按本插件自己的紧凑 JSON 存储，不保存飞书原始 JSON。
package shiftsync

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/do"
)

// minutesPerHour 是每小时的分钟数。
const minutesPerHour = 60

// restSegment 是镜像表 rest_segments 列的元素结构。
type restSegment struct {
	// Start 是休息开始时间原值，可能超过 24 点。
	Start string `json:"start"`
	// End 是休息结束时间原值，可能超过 24 点。
	End string `json:"end"`
}

// LateOffLateOnRule 是镜像表 late_off_late_on_rule 列的元素结构。
//
// 该结构同时是每日记录快照列的存储格式，因此导出给判定侧解码使用（见 DecodeLateOffLateOn）。
type LateOffLateOnRule struct {
	// LateOffMinutes 是晚走分钟数。
	LateOffMinutes int `json:"late_off_minutes"`
	// LateOnMinutes 是次日可晚到的分钟数。
	LateOnMinutes int `json:"late_on_minutes"`
}

// groupRow 是一条待写入的考勤组镜像行。
type groupRow struct {
	// AppID 是所属飞书应用 app_id。
	AppID string
	// GroupID 是飞书考勤组 ID。
	GroupID string
	// GroupName 是考勤组名称。
	GroupName string
	// GroupType 是组类型原值：0=固定班制 2=排班制 3=自由班次。
	GroupType int
	// PunchDayShiftIDs 是固定班制的星期 → 班次 id 映射，按 JSON 数组存储。
	PunchDayShiftIDs []string
	// AllowRemedy 是是否允许补卡（镜像列是 0/1）。
	AllowRemedy int
	// RemedyLimitCount 是补卡次数上限。
	RemedyLimitCount int
	// RemedyDateNum 是可补卡天数范围。
	RemedyDateNum int
	// AllowFieldPunch 是是否开启外勤打卡（0/1）。
	AllowFieldPunch int
	// FieldPunchNeedApproval 是外勤打卡是否需要事后审批（0/1）。
	FieldPunchNeedApproval int
	// NeedPunchMemberCount 是需打卡成员数。
	NeedPunchMemberCount int
}

// shiftRow 是一条待写入的班次镜像行。
type shiftRow struct {
	// AppID 是所属飞书应用 app_id。
	AppID string
	// ShiftID 是飞书班次 ID。
	ShiftID string
	// ShiftName 是班次名称。
	ShiftName string
	// OnTime 是上班时间原值。
	OnTime string
	// OffTime 是下班时间原值，支持 24 点以上写法。
	OffTime string
	// OnMinutes 是上班时间分钟偏移。
	OnMinutes int
	// OffMinutes 是下班时间分钟偏移。
	OffMinutes int
	// OnAdvanceMinutes 是上班打卡窗口提前量（分钟）。
	OnAdvanceMinutes int
	// OffDelayMinutes 是下班打卡窗口延后量（分钟）。
	OffDelayMinutes int
	// LateMinutesAsLate 是迟到阈值。
	LateMinutesAsLate int
	// LateMinutesAsSeriousLate 是严重迟到阈值。
	LateMinutesAsSeriousLate int
	// LateMinutesAsLack 是按缺卡计的迟到分钟数。
	LateMinutesAsLack int
	// EarlyMinutesAsEarly 是早退阈值。
	EarlyMinutesAsEarly int
	// EarlyMinutesAsLack 是按缺卡计的早退分钟数。
	EarlyMinutesAsLack int
	// IsFlexible 是是否弹性班次（0/1）。
	IsFlexible int
	// FlexibleMinutes 是弹性分钟数。
	FlexibleMinutes int
	// RestSegments 是休息段 JSON 数组。
	RestSegments string
	// LateOffLateOnRule 是晚走晚到规则 JSON 数组。
	LateOffLateOnRule string
}

// toGroupRow 把飞书考勤组详情投影为镜像行。
func toGroupRow(appID string, detail *larkattend.GroupDetail) *groupRow {
	return &groupRow{
		AppID:                  appID,
		GroupID:                detail.GroupID,
		GroupName:              detail.GroupName,
		GroupType:              detail.GroupType,
		PunchDayShiftIDs:       detail.PunchDayShiftIDs,
		AllowRemedy:            boolToFlag(detail.AllowRemedy),
		RemedyLimitCount:       detail.RemedyLimitCount,
		RemedyDateNum:          detail.RemedyDateNum,
		AllowFieldPunch:        boolToFlag(detail.AllowOutPunch),
		FieldPunchNeedApproval: boolToFlag(detail.OutPunchNeedPostApproval),
		NeedPunchMemberCount:   detail.NeedPunchMemberCount,
	}
}

// buildShiftRows 把飞书班次列表投影为镜像行。
func buildShiftRows(appID string, shifts []larkattend.Shift) []*shiftRow {
	rows := make([]*shiftRow, 0, len(shifts))
	for _, shift := range shifts {
		rows = append(rows, toShiftRow(appID, shift))
	}
	return rows
}

// toShiftRow 把单个飞书班次投影为镜像行。
//
// 多段打卡规则只取第一段：一期班次都是一上一下，出现多段属于配置超出当前支持范围，
// 取第一段并保持其余字段为空比报错更符合「镜像尽量可用」的定位。
// is_flexible、flexible_minutes、休息段与晚走晚到规则取班次级字段。
func toShiftRow(appID string, shift larkattend.Shift) *shiftRow {
	row := &shiftRow{
		AppID:             appID,
		ShiftID:           shift.ShiftID,
		ShiftName:         shift.ShiftName,
		IsFlexible:        boolToFlag(shift.IsFlexible),
		FlexibleMinutes:   shift.FlexibleMinutes,
		RestSegments:      encodeRestSegments(shift.RestRules),
		LateOffLateOnRule: encodeLateOffLateOnRules(shift.LateOffLateOnRules),
	}
	if len(shift.PunchTimeRules) == 0 {
		return row
	}
	rule := shift.PunchTimeRules[0]
	row.OnTime = rule.OnTime
	row.OffTime = rule.OffTime
	row.OnMinutes = parseClockMinutes(rule.OnTime)
	row.OffMinutes = parseClockMinutes(rule.OffTime)
	row.OnAdvanceMinutes = rule.OnAdvanceMinutes
	row.OffDelayMinutes = rule.OffDelayMinutes
	row.LateMinutesAsLate = rule.LateMinutesAsLate
	row.LateMinutesAsSeriousLate = rule.LateMinutesAsSeriousLate
	row.LateMinutesAsLack = rule.LateMinutesAsLack
	row.EarlyMinutesAsEarly = rule.EarlyMinutesAsEarly
	row.EarlyMinutesAsLack = rule.EarlyMinutesAsLack
	return row
}

// parseClockMinutes 把 "HH:MM" 或跨天的 "HH:MM"（HH 可 ≥24）解析为当日分钟偏移。
// "27:00" → 1620；格式非法时返回 0，由调用方按「无有效班次时间」处理。
func parseClockMinutes(value string) int {
	minutes, _ := parseClock(value)
	return minutes
}

// parseClock 与 parseClockMinutes 相同，但额外返回是否合法，用于区分 "00:00" 与非法输入。
func parseClock(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	hourPart, minutePart, found := strings.Cut(value, ":")
	if !found {
		return 0, false
	}
	hour, err := strconv.Atoi(strings.TrimSpace(hourPart))
	if err != nil || hour < 0 {
		return 0, false
	}
	minute, err := strconv.Atoi(strings.TrimSpace(minutePart))
	if err != nil || minute < 0 || minute >= minutesPerHour {
		return 0, false
	}
	return hour*minutesPerHour + minute, true
}

// encodeRestSegments 把休息段编码为紧凑 JSON 数组；无休息段时返回空串。
func encodeRestSegments(rules []larkattend.RestRule) string {
	segments := make([]restSegment, 0, len(rules))
	for _, rule := range rules {
		if rule.BeginTime == "" && rule.EndTime == "" {
			continue
		}
		segments = append(segments, restSegment{Start: rule.BeginTime, End: rule.EndTime})
	}
	if len(segments) == 0 {
		return ""
	}
	encoded, err := json.Marshal(segments)
	if err != nil {
		// 结构固定且只含字符串，Marshal 不会失败；兜底返回空串，避免写入垃圾数据。
		return ""
	}
	return string(encoded)
}

// encodeLateOffLateOnRules 把晚走晚到规则编码为紧凑 JSON 数组；无规则时返回空串。
func encodeLateOffLateOnRules(rules []larkattend.LateOffLateOnRule) string {
	items := make([]LateOffLateOnRule, 0, len(rules))
	for _, rule := range rules {
		if rule.LateOffMinutes <= 0 && rule.LateOnMinutes <= 0 {
			continue
		}
		items = append(items, LateOffLateOnRule{
			LateOffMinutes: rule.LateOffMinutes,
			LateOnMinutes:  rule.LateOnMinutes,
		})
	}
	if len(items) == 0 {
		return ""
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// DecodeLateOffLateOn 解析晚走晚到规则 JSON，供判定侧读取每日记录里的快照列。
//
// 空串或格式非法时返回 nil：快照列由本包写入，格式异常只可能是历史脏数据，
// 此时按「没有规则」处理（不放宽），不让判定因为一条脏快照失败。
func DecodeLateOffLateOn(raw string) []LateOffLateOnRule {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var rules []LateOffLateOnRule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil
	}
	return rules
}

// RestSpan 是一段休息区间的分钟偏移（相对考勤日 0 点，可超过 24 点，"24:00" → 1440）。
type RestSpan struct {
	// StartMinutes 是休息开始的分钟偏移。
	StartMinutes int
	// EndMinutes 是休息结束的分钟偏移。
	EndMinutes int
}

// DecodeRestSegments 解析休息段 JSON，供判定侧读取每日记录里的 rest_segments 快照列（design D21）。
//
// 空串或格式非法时返回 nil；单段的起止解析失败或结束不晚于开始时跳过该段。与 DecodeLateOffLateOn
// 同理，脏快照按「没有休息段」处理，判定直接用单据边界，不让整行判定失败。
func DecodeRestSegments(raw string) []RestSpan {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var segments []restSegment
	if err := json.Unmarshal([]byte(raw), &segments); err != nil {
		return nil
	}
	spans := make([]RestSpan, 0, len(segments))
	for _, segment := range segments {
		start, startOK := parseClock(segment.Start)
		end, endOK := parseClock(segment.End)
		if !startOK || !endOK || end <= start {
			continue
		}
		spans = append(spans, RestSpan{StartMinutes: start, EndMinutes: end})
	}
	return spans
}

// encodeStringList 把字符串列表编码为 JSON 数组；空列表返回空串。
func encodeStringList(values []string) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// boolToFlag 把布尔值转成镜像表的 0/1 标记。
func boolToFlag(value bool) int {
	if value {
		return 1
	}
	return 0
}

// groupRowsToDo 把考勤组行转为批量写入的 DO 切片；删除标记由 groupUpsertSet 清空。
func groupRowsToDo(rows []*groupRow, syncedAt time.Time) []*do.Group {
	items := make([]*do.Group, 0, len(rows))
	for _, row := range rows {
		items = append(items, &do.Group{
			GroupId:                row.GroupID,
			GroupName:              row.GroupName,
			GroupType:              row.GroupType,
			PunchDayShiftIds:       encodeStringList(row.PunchDayShiftIDs),
			AllowRemedy:            row.AllowRemedy,
			RemedyLimitCount:       row.RemedyLimitCount,
			RemedyDateNum:          row.RemedyDateNum,
			AllowFieldPunch:        row.AllowFieldPunch,
			FieldPunchNeedApproval: row.FieldPunchNeedApproval,
			NeedPunchMemberCount:   row.NeedPunchMemberCount,
			SyncedAt:               &syncedAt,
			AppId:                  row.AppID,
		})
	}
	return items
}

// shiftRowsToDo 把班次行转为批量写入的 DO 切片；删除标记由 shiftUpsertSet 清空。
func shiftRowsToDo(rows []*shiftRow, syncedAt time.Time) []*do.Shift {
	items := make([]*do.Shift, 0, len(rows))
	for _, row := range rows {
		items = append(items, &do.Shift{
			AppId:                    row.AppID,
			ShiftId:                  row.ShiftID,
			ShiftName:                row.ShiftName,
			OnTime:                   row.OnTime,
			OffTime:                  row.OffTime,
			OnMinutes:                row.OnMinutes,
			OffMinutes:               row.OffMinutes,
			OnAdvanceMinutes:         row.OnAdvanceMinutes,
			OffDelayMinutes:          row.OffDelayMinutes,
			LateMinutesAsLate:        row.LateMinutesAsLate,
			LateMinutesAsSeriousLate: row.LateMinutesAsSeriousLate,
			LateMinutesAsLack:        row.LateMinutesAsLack,
			EarlyMinutesAsEarly:      row.EarlyMinutesAsEarly,
			EarlyMinutesAsLack:       row.EarlyMinutesAsLack,
			IsFlexible:               row.IsFlexible,
			FlexibleMinutes:          row.FlexibleMinutes,
			RestSegments:             row.RestSegments,
			LateOffLateOnRule:        row.LateOffLateOnRule,
			SyncedAt:                 &syncedAt,
		})
	}
	return items
}
