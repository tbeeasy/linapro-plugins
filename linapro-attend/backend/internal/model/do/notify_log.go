// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// NotifyLog is the golang structure of table plugin_linapro_attend_notify_log for DAO operations like Where/Data.
type NotifyLog struct {
	g.Meta     `orm:"table:plugin_linapro_attend_notify_log, do:true"`
	Id         any        //
	TenantId   any        //
	EmpId      any        // 员工内部 EmpID
	WorkDate   any        // 提醒对应的考勤日
	NotifyType any        // 提醒类型：lack_punch=漏打卡 weekend_ot=周末加班未申请 punch=打卡提醒
	Channel    any        // 发送渠道：sms=LinkedSee 短信 lark=飞书推送
	Status     any        // 发送状态：1=成功 0=失败
	FailReason any        // 失败原因
	CreatedAt  *time.Time //
	UpdatedAt  *time.Time //
}
