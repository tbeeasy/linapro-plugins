// 本文件定义管理端「节假日日历」周期编辑页的明细接口（任务 7.3，design D7）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// GetReq 是打开周期编辑页的请求。
type GetReq struct {
	g.Meta `path:"/holidays/periods/{name}" method:"get" tags:"节假日日历" summary:"周期编辑页明细" dc:"返回某个考勤周期的日历明细：已保存的例外日期（saved=true），以及按星期几预填、尚未保存的周六日（saved=false）。预填会剔除该周期已保存的日期（含已标为调休上班的周六日），因此重复打开不会出现同一日期两行；预填不落库，点保存后才写入。数据范围只支持「全部」与「本租户」" permission:"linapro-attend:holiday:query"`
	Name   string `json:"name" v:"required" dc:"周期名，格式 YYYY-MM（取周期结束月份）" eg:"2026-10"`
}

// GetRes 是周期编辑页明细。
type GetRes struct {
	Name      string     `json:"name"      dc:"周期名，格式 YYYY-MM" eg:"2026-10"`
	StartDate string     `json:"startDate" dc:"周期起始日（date-only，YYYY-MM-DD，含当天）" eg:"2026-09-26"`
	EndDate   string     `json:"endDate"   dc:"周期结束日（date-only，YYYY-MM-DD，含当天）" eg:"2026-10-25"`
	Days      []*DayItem `json:"days"      dc:"明细，按日期升序" eg:"[]"`
}

// DayItem 是日历里的一天。
type DayItem struct {
	WorkDate           string `json:"workDate"           dc:"日期（date-only，YYYY-MM-DD）" eg:"2026-10-01"`
	IsWork             int    `json:"isWork"             dc:"当天是否上班：0=休息 1=上班（调休补班）" eg:"0"`
	IsAttendance       int    `json:"isAttendance"       dc:"是否计入应出勤：0=否 1=是（法定节假日带薪为 1，普通周末为 0；一期只保存不参与计算）" eg:"1"`
	IsStatutoryHoliday int    `json:"isStatutoryHoliday" dc:"是否法定节假日：0=否 1=是（用于区分加班倍数）" eg:"1"`
	Remark             string `json:"remark"             dc:"节日名与备注" eg:"国庆"`
	Saved              bool   `json:"saved"              dc:"是否已保存：true=库里已有 false=按周六日预填、尚未保存" eg:"true"`
}
