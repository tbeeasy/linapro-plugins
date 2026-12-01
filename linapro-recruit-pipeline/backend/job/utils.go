// Package job 提供招聘流水线定时任务的共享工具函数。
package job

import (
	"strconv"
	"strings"
	"time"

	lark "linapro-lark-sdk/larkbitable"

	larkbitablesdk "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"

	mokabackend "linapro-moka-recruit/moka"
)

// beijingLocation 是北京时间（固定 +08:00，无夏令时）。Moka 的无时区日期字符串
// （如 get_handle_Result 的 handleTime）与「昨日 0 点」窗口统一按此时区解释。
var beijingLocation = time.FixedZone("CST", 8*3600)

// typeFields 把承载字符串值的 lark.WriteRow 按飞书列类型就地转成强类型，供共享库 verbatim 序列化：
//   - TypeDateTime → int64 毫秒（ParseEpochMillisUTC，ISO 无时区按 UTC、带 Z 按绝对时刻）；
//   - TypeNumber → float64（ParseNumberPlain）；
//   - 其余列保持 string 原样。
//
// 解析失败或空值的日期/数字列被删除（跳列），与改造前共享库默认 Encoder（UTC 日期 + Plain
// 数字）在 rowToFields 中的跳列行为逐值等价——recruit 各写入点均走默认日期/数字解析。
// 人员/附件列不在 WriteRow 中（各走 Persons/Attachments 旁路），无需处理；已是非字符串的值原样保留。
func typeFields(row lark.WriteRow, fieldTypes map[string]int) {
	for k, v := range row {
		s, ok := v.(string)
		if !ok {
			continue // 已是强类型（或非字符串），原样保留。
		}
		switch fieldTypes[k] {
		case larkbitablesdk.TypeDateTime:
			if ms, ok := lark.ParseEpochMillisUTC(s); ok {
				row[k] = ms
			} else {
				delete(row, k) // 空串或无法解析的时间跳列，避免 DatetimeFieldConvFail。
			}
		case larkbitablesdk.TypeNumber:
			if n, ok := lark.ParseNumberPlain(s); ok {
				row[k] = n
			} else {
				delete(row, k) // 无法解析的数字跳列。
			}
		}
	}
}

// typeCreateFields 对一批 CreateOp 的 Fields 依次做 typeFields 类型化（就地）。
func typeCreateFields(creates []lark.CreateOp, fieldTypes map[string]int) {
	for _, op := range creates {
		typeFields(op.Fields, fieldTypes)
	}
}

// typeUpdateFields 对一批 UpdateOp 的 Fields 依次做 typeFields 类型化（就地）。
func typeUpdateFields(updates []lark.UpdateOp, fieldTypes map[string]int) {
	for _, op := range updates {
		typeFields(op.Fields, fieldTypes)
	}
}

// normalizeID 归一化 applicationId（兼容科学计数法）
func normalizeID(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.FormatInt(int64(f), 10)
	}
	return s
}

// formatMokaTimeRange 将开始和结束时刻格式化为 Moka API 所需的 ISO 8601 格式。
// 用于 updateAtStartTime/updateAtEndTime 参数。
// Moka 官方示例为 YYYY-MM-DDTHH:mm:ss.sssZ（UTC，Z 结尾），
// 其日期解析不接受 +08:00 偏移形式，故此处统一转为 UTC 并以 Z 结尾输出。
func formatMokaTimeRange(start, end time.Time) (startStr, endStr string) {
	const layout = "2006-01-02T15:04:05.000Z07:00"
	return start.UTC().Format(layout), end.UTC().Format(layout)
}

// formatMokaTimestampRange 将时间转换为 Unix 毫秒时间戳字符串。
// 用于 applicationAppliedAtStartTime/applicationAppliedAtEndTime 参数。
func formatMokaTimestampRange(start, end time.Time) (startStr, endStr string) {
	return strconv.FormatInt(start.UnixMilli(), 10), strconv.FormatInt(end.UnixMilli(), 10)
}

// yesterdayStartInBeijing 计算北京时间的昨日 0 点。
func yesterdayStartInBeijing(now time.Time) time.Time {
	n := now.In(beijingLocation)
	return time.Date(n.Year(), n.Month(), n.Day()-1, 0, 0, 0, 0, beijingLocation)
}

// joinContact 按「电话 / 邮箱」拼接候选人联系方式，任一侧为空时只取另一侧，两侧都空返回空串。
// 候选人决策表与人才台账报表共用同一格式。
func joinContact(phone, email string) string {
	switch {
	case phone == "":
		return email
	case email == "":
		return phone
	default:
		return phone + " / " + email
	}
}

// applicationOwnerEmployeeNo 返回申请的简历归属人工号，取自 basicInfo.owner。
// Moka 在 owner 下同时返回 employeeId 与 number（同值、均为工号），优先取 employeeId、
// 为空时回退 number；owner 为 null 或无工号时返回空串。共享库只做字段投影，
// 「取哪个字段、如何降级」的取值口径由这里决定。
func applicationOwnerEmployeeNo(app mokabackend.EhrApplication) string {
	owner := app.BasicInfo.Owner
	if owner == nil {
		return ""
	}
	if no := strings.TrimSpace(owner.EmployeeID); no != "" {
		return no
	}
	return strings.TrimSpace(owner.Number)
}

// buildOwnerMap 按本轮 EhrApplications 返回的 basicInfo.owner 建「applicationId → 归属人工号」映射，
// 供「简历归属者」「招聘HR」两个人员列取值。applicationId 非正或无工号的申请跳过。
// 不再依赖 owner 报表与邮箱映射：工号直接来自接口，省一次 GetReportData。
func buildOwnerMap(apps []mokabackend.EhrApplication) map[string]string {
	ownerMap := make(map[string]string, len(apps))
	for _, app := range apps {
		empNo := applicationOwnerEmployeeNo(app)
		if empNo == "" {
			continue
		}
		id := app.BasicInfo.ApplicationID
		if id <= 0 {
			continue
		}
		ownerMap[strconv.FormatInt(id, 10)] = empNo
	}
	return ownerMap
}
