// =================================================================================
// Code generated and maintained by GoFrame CLI tool. DO NOT EDIT.
// =================================================================================

package do

import (
	"time"

	"github.com/gogf/gf/v2/frame/g"
)

// Holiday is the golang structure of table plugin_linapro_attend_holiday for DAO operations like Where/Data.
type Holiday struct {
	g.Meta             `orm:"table:plugin_linapro_attend_holiday, do:true"`
	Id                 any        //
	TenantId           any        //
	WorkDate           any        // 日期；与 tenant_id 联合唯一
	IsWork             any        // 当天是否上班：0=休息 1=上班（补班）
	IsAttendance       any        // 是否计入应出勤：法定节假日带薪为 1，普通周末为 0
	IsStatutoryHoliday any        // 是否法定节假日：用于区分加班倍数
	Remark             any        // 节日名与备注，例如「国庆补班」
	CreatedAt          *time.Time //
	UpdatedAt          *time.Time //
}
