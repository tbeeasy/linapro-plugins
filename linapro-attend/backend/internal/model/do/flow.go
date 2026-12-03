// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Flow is the golang structure of table plugin_linapro_attend_flow for DAO operations like Where/Data.
type Flow struct {
	g.Meta       `orm:"table:plugin_linapro_attend_flow, do:true"`
	Id           any        //
	TenantId     any        // 所属租户；由身份映射推出，不从回调地址推断
	AppId        any        // 推送该流水的飞书应用 app_id
	RecordId     any        // 飞书流水唯一 ID，落库幂等键
	EmpId        any        // 员工内部 EmpID；解析不到为 0 并告警，不丢数据
	EmployeeNo   any        // 员工工号（飞书事件内携带）
	LarkUserId   any        // 飞书 user_id 原值，供 EmpID 未解析时人工补映射
	CheckTime    *time.Time // 实际打卡时间；补卡流水保留被补时间
	FlowType     any        // 流水类型：0=本人打卡 2=补卡
	IsField      any        // 是否外勤卡：0=场内 1=外勤；外勤卡经纬度为 0
	IsWifi       any        // 是否 Wi-Fi 打卡
	Ssid         any        // Wi-Fi 名称
	Bssid        any        // Wi-Fi 热点 MAC
	LocationName any        // 打卡地址文字；外勤卡唯一的定位依据
	Latitude     any        // 纬度；外勤卡实测为 0，不得用于距离校验
	Longitude    any        // 经度；外勤卡实测为 0，不得用于距离校验
	PhotoUrls    any        // 打卡照片地址，多个以逗号拼接
	Comment      any        // 打卡备注（员工填写）
	RiskResult   any        // 飞书风险识别结果；空表示未识别
	EventId      any        // 事件 ID，仅用于排障，不参与去重
	CreatedAt    *time.Time //
	UpdatedAt    *time.Time //
}
