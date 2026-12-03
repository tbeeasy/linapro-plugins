// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Shift is the golang structure of table plugin_linapro_attend_shift for DAO operations like Where/Data.
type Shift struct {
	g.Meta                   `orm:"table:plugin_linapro_attend_shift, do:true"`
	Id                       any        //
	AppId                    any        // 所属飞书应用 app_id
	ShiftId                  any        // 飞书班次 ID；班次删除重建后会变
	ShiftName                any        //
	OnTime                   any        // 上班时间原值，支持 24 点以上写法
	OffTime                  any        // 下班时间原值，例如 27:00 表示次日 03:00
	OnMinutes                any        // 上班时间分钟偏移，27:00 → 1620
	OffMinutes               any        // 下班时间分钟偏移，27:00 → 1620
	OnAdvanceMinutes         any        // 上班打卡窗口提前分钟数
	OffDelayMinutes          any        // 下班打卡窗口延后分钟数
	LateMinutesAsLate        any        // 迟到阈值（分钟）
	LateMinutesAsSeriousLate any        // 严重迟到阈值（分钟）
	LateMinutesAsLack        any        // 超过即按缺卡计的迟到分钟数
	EarlyMinutesAsEarly      any        // 早退阈值（分钟）
	EarlyMinutesAsLack       any        // 超过即按缺卡计的早退分钟数
	IsFlexible               any        // 是否弹性班次
	FlexibleMinutes          any        // 弹性分钟数
	RestSegments             any        // 休息段 JSON 数组
	LateOffLateOnRule        any        // 晚走晚到规则 JSON
	SyncedAt                 *time.Time // 最后一次从飞书同步的时间
	CreatedAt                *time.Time //
	UpdatedAt                *time.Time //
	DeletedAt                *time.Time // 飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空；按 id 写班次快照时不过滤
}
