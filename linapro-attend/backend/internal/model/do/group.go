// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Group is the golang structure of table plugin_linapro_attend_group for DAO operations like Where/Data.
type Group struct {
	g.Meta                 `orm:"table:plugin_linapro_attend_group, do:true"`
	Id                     any        //
	AppId                  any        // 所属飞书应用 app_id
	GroupId                any        // 飞书考勤组 ID；组删除重建后会变
	GroupName              any        //
	GroupType              any        // 组类型：0=固定班制 2=排班制
	PunchDayShiftIds       any        // 固定班制周一至周日的班次映射 JSON
	AllowRemedy            any        // 是否允许飞书原生补卡
	RemedyLimitCount       any        // 补卡次数上限（飞书配置，本地不另建限制）
	RemedyDateNum          any        // 可补卡的天数范围
	AllowFieldPunch        any        // 是否开启外勤打卡
	FieldPunchNeedApproval any        // 外勤打卡是否需要事后审批
	NeedPunchMemberCount   any        // 需打卡成员数
	SyncedAt               *time.Time // 最后一次从飞书同步的时间
	CreatedAt              *time.Time //
	UpdatedAt              *time.Time //
	DeletedAt              *time.Time // 飞书侧已不存在时的标记时间；为空表示仍有效，再次出现时清空
}
