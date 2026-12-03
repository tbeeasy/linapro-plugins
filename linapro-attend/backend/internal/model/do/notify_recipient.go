// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// NotifyRecipient is the golang structure of table plugin_linapro_attend_notify_recipient for DAO operations like Where/Data.
type NotifyRecipient struct {
	g.Meta       `orm:"table:plugin_linapro_attend_notify_recipient, do:true"`
	Id           any        //
	TenantId     any        //
	EmpId        any        // 员工内部 EmpID
	EmployeeNo   any        // 工号
	EmployeeName any        // 姓名，导入时保留原文
	Phone        any        // 短信收信手机号；为空表示不接收短信提醒
	Enabled      any        // 是否启用短信提醒：0=停用 1=启用
	NotifyTime   any        // 漏打卡提醒时间点 HH:mm；为空取租户配置默认值
	Remark       any        // 备注
	CreatedAt    *time.Time //
	UpdatedAt    *time.Time //
	DeletedAt    *time.Time //
}
