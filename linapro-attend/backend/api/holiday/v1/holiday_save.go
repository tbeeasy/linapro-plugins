// 本文件定义管理端「节假日日历」整周期覆盖保存接口（任务 7.3，design D7）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// SaveReq 是整周期覆盖保存的请求。
type SaveReq struct {
	g.Meta `path:"/holidays/periods/{name}" method:"put" tags:"节假日日历" summary:"保存周期日历" dc:"以提交的明细整周期覆盖该周期的日历：库里属于该周期但未提交的日期删除，新增的插入，内容有变化的更新，单事务完成，任一步失败整体回滚。提交空列表表示清空该周期。日期必须落在周期内且不重复，三个标记只能是 0 或 1，法定节假日不能同时标为上班，备注最多 255 字；任一行不合法整体拒绝、不写库。数据范围只支持「全部」与「本租户」" permission:"linapro-attend:holiday:edit"`
	Name   string         `json:"name" v:"required" dc:"周期名，格式 YYYY-MM（取周期结束月份）" eg:"2026-10"`
	Days   []*SaveDayItem `json:"days" dc:"该周期的全部例外日期（最多 62 行，一个周期最多 31 天；由接口实现校验行数）；不在列表里的已保存日期会被删除" eg:"[{\"workDate\":\"2026-10-01\",\"isWork\":0,\"isAttendance\":1,\"isStatutoryHoliday\":1,\"remark\":\"国庆\"}]"`
}

// SaveDayItem 是提交的一行。
type SaveDayItem struct {
	WorkDate           string `json:"workDate"           v:"required|date" dc:"日期（date-only，YYYY-MM-DD），必须落在周期内" eg:"2026-10-01"`
	IsWork             int    `json:"isWork"             dc:"当天是否上班：0=休息 1=上班（调休补班）" eg:"0"`
	IsAttendance       int    `json:"isAttendance"       dc:"是否计入应出勤：0=否 1=是（法定节假日带薪为 1，普通周末为 0）" eg:"1"`
	IsStatutoryHoliday int    `json:"isStatutoryHoliday" dc:"是否法定节假日：0=否 1=是；为 1 时是否上班必须为 0" eg:"1"`
	Remark             string `json:"remark"             dc:"节日名与备注，最多 255 字；首尾空白会被去掉" eg:"国庆"`
}

// SaveRes 是保存结果。
type SaveRes struct {
	Inserted int `json:"inserted" dc:"新插入的行数" eg:"3"`
	Updated  int `json:"updated"  dc:"内容有变化而更新的行数" eg:"1"`
	Deleted  int `json:"deleted"  dc:"未出现在提交列表里而删除的行数" eg:"1"`
}
