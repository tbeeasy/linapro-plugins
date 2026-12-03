// 本文件把单据实体投影为管理端 DTO：时间点转 Unix 毫秒，加班日期转 YYYY-MM-DD（date-only）。

package document

import (
	"time"

	"lina-plugin-linapro-attend/backend/api/document/v1"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
)

// dateLayout 是 date-only 字段的输出格式。
const dateLayout = "2006-01-02"

// itemOf 把一张单据投影为管理端 DTO。
func itemOf(row *entity.Document) *v1.DocumentItem {
	item := &v1.DocumentItem{
		DocNo:         row.DocNo,
		DocType:       row.DocType,
		Status:        row.Status,
		EmpId:         row.EmpId,
		EmployeeNo:    row.EmployeeNo,
		EmployeeName:  row.EmployeeName,
		Position:      row.Position,
		LeaveType:     row.LeaveType,
		StartTime:     millisOf(row.StartTime),
		EndTime:       millisOf(row.EndTime),
		DurationDays:  row.DurationDays,
		DurationHours: row.DurationHours,
		OtHours:       row.OtHours,
		OtComp:        row.OtComp,
		Reason:        row.Reason,
		InstanceCode:  row.InstanceCode,
		CreatedAt:     millisOf(row.CreatedAt),
		UpdatedAt:     millisOf(row.UpdatedAt),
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
