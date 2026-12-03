// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Flow is the golang structure for table flow.
type Flow struct {
	Id           int64      `json:"id"           orm:"id"            description:""`
	TenantId     int        `json:"tenantId"     orm:"tenant_id"     description:"所属租户；由身份映射推出，不从回调地址推断"`
	AppId        string     `json:"appId"        orm:"app_id"        description:"推送该流水的飞书应用 app_id"`
	RecordId     string     `json:"recordId"     orm:"record_id"     description:"飞书流水唯一 ID，落库幂等键"`
	EmpId        int64      `json:"empId"        orm:"emp_id"        description:"员工内部 EmpID；解析不到为 0 并告警，不丢数据"`
	EmployeeNo   string     `json:"employeeNo"   orm:"employee_no"   description:"员工工号（飞书事件内携带）"`
	LarkUserId   string     `json:"larkUserId"   orm:"lark_user_id"  description:"飞书 user_id 原值，供 EmpID 未解析时人工补映射"`
	CheckTime    *time.Time `json:"checkTime"    orm:"check_time"    description:"实际打卡时间；补卡流水保留被补时间"`
	FlowType     int        `json:"flowType"     orm:"flow_type"     description:"流水类型：0=本人打卡 2=补卡"`
	IsField      int        `json:"isField"      orm:"is_field"      description:"是否外勤卡：0=场内 1=外勤；外勤卡经纬度为 0"`
	IsWifi       int        `json:"isWifi"       orm:"is_wifi"       description:"是否 Wi-Fi 打卡"`
	Ssid         string     `json:"ssid"         orm:"ssid"          description:"Wi-Fi 名称"`
	Bssid        string     `json:"bssid"        orm:"bssid"         description:"Wi-Fi 热点 MAC"`
	LocationName string     `json:"locationName" orm:"location_name" description:"打卡地址文字；外勤卡唯一的定位依据"`
	Latitude     float64    `json:"latitude"     orm:"latitude"      description:"纬度；外勤卡实测为 0，不得用于距离校验"`
	Longitude    float64    `json:"longitude"    orm:"longitude"     description:"经度；外勤卡实测为 0，不得用于距离校验"`
	PhotoUrls    string     `json:"photoUrls"    orm:"photo_urls"    description:"打卡照片地址，多个以逗号拼接"`
	Comment      string     `json:"comment"      orm:"comment"       description:"打卡备注（员工填写）"`
	RiskResult   string     `json:"riskResult"   orm:"risk_result"   description:"飞书风险识别结果；空表示未识别"`
	EventId      string     `json:"eventId"      orm:"event_id"      description:"事件 ID，仅用于排障，不参与去重"`
	CreatedAt    *time.Time `json:"createdAt"    orm:"created_at"    description:""`
	UpdatedAt    *time.Time `json:"updatedAt"    orm:"updated_at"    description:""`
}
