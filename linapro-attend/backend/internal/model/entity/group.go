// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package entity

import (
	"time"
)

// Group is the golang structure for table group.
type Group struct {
	Id                     int64      `json:"id"                     orm:"id"                        description:""`
	AppId                  string     `json:"appId"                  orm:"app_id"                    description:"所属飞书应用 app_id"`
	GroupId                string     `json:"groupId"                orm:"group_id"                  description:"飞书考勤组 ID；组删除重建后会变"`
	GroupName              string     `json:"groupName"              orm:"group_name"                description:""`
	GroupType              int        `json:"groupType"              orm:"group_type"                description:"组类型：0=固定班制 2=排班制"`
	PunchDayShiftIds       string     `json:"punchDayShiftIds"       orm:"punch_day_shift_ids"       description:"固定班制周一至周日的班次映射 JSON"`
	AllowRemedy            int        `json:"allowRemedy"            orm:"allow_remedy"              description:"是否允许飞书原生补卡"`
	RemedyLimitCount       int        `json:"remedyLimitCount"       orm:"remedy_limit_count"        description:"补卡次数上限（飞书配置，本地不另建限制）"`
	RemedyDateNum          int        `json:"remedyDateNum"          orm:"remedy_date_num"           description:"可补卡的天数范围"`
	AllowFieldPunch        int        `json:"allowFieldPunch"        orm:"allow_field_punch"         description:"是否开启外勤打卡"`
	FieldPunchNeedApproval int        `json:"fieldPunchNeedApproval" orm:"field_punch_need_approval" description:"外勤打卡是否需要事后审批"`
	NeedPunchMemberCount   int        `json:"needPunchMemberCount"   orm:"need_punch_member_count"   description:"需打卡成员数"`
	SyncedAt               *time.Time `json:"syncedAt"               orm:"synced_at"                 description:"最后一次从飞书同步的时间"`
	CreatedAt              *time.Time `json:"createdAt"              orm:"created_at"                description:""`
	UpdatedAt              *time.Time `json:"updatedAt"              orm:"updated_at"                description:""`
	DeletedAt              *time.Time `json:"deletedAt"              orm:"deleted_at"                description:"飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空"`
}
