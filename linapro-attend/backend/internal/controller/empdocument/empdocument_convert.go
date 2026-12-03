// 本文件把单据实体投影为员工端 DTO：时间点转 Unix 毫秒，加班日期转 YYYY-MM-DD（date-only）。
// 员工端不返回申请人工号、飞书实例 code 等管理字段。

package empdocument

import (
	"time"

	"lina-plugin-linapro-attend/backend/api/empdocument/v1"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// dateLayout 是 date-only 字段的输出格式。
const dateLayout = "2006-01-02"

// itemOf 把一张单据投影为员工端 DTO。
func itemOf(row *entity.Document) *v1.DocumentItem {
	item := &v1.DocumentItem{
		DocNo:         row.DocNo,
		DocType:       row.DocType,
		Status:        row.Status,
		Position:      row.Position,
		LeaveType:     row.LeaveType,
		StartTime:     millisOf(row.StartTime),
		EndTime:       millisOf(row.EndTime),
		DurationDays:  row.DurationDays,
		DurationHours: row.DurationHours,
		OtHours:       row.OtHours,
		OtComp:        row.OtComp,
		Reason:        row.Reason,
		CreatedAt:     millisOf(row.CreatedAt),
	}
	if !row.OtDate.IsZero() {
		item.OtDate = row.OtDate.Format(dateLayout)
	}
	return item
}

// millisOf 把可空时间转成 Unix 毫秒；nil 返回 0。
func millisOf(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}
