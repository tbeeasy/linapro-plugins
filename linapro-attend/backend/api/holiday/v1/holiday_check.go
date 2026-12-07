// 本文件定义管理端「节假日日历」与飞书排班的一致性校验接口（任务 7.4，design D7）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// CheckReq 是一致性校验的请求。
type CheckReq struct {
	g.Meta `path:"/holidays/periods/{name}/checks" method:"get" tags:"节假日日历" summary:"日历与排班一致性校验" dc:"列出该周期里「日历是上班日但飞书排班有人休息」与「日历是休息日但飞书排班有人有班次」的日期，供 HR 核对；只提示，不修改日历也不修改排班。飞书排班取自每日考勤记录（预建、排班刷新与对账按飞书排班写入），只统计固定班制考勤组的成员，排班制（主播、客服）不参与；还没有每日记录的日期无法核对。一次分组聚合查询完成，与员工人数无关。数据范围只支持「全部」与「本租户」" permission:"linapro-attend:holiday:query"`
	Name   string `json:"name" v:"required" dc:"周期名，格式 YYYY-MM（取周期结束月份）" eg:"2026-10"`
}

// CheckRes 是一致性校验结果。
type CheckRes struct {
	Name        string          `json:"name"        dc:"周期名，格式 YYYY-MM" eg:"2026-10"`
	StartDate   string          `json:"startDate"   dc:"周期起始日（date-only，YYYY-MM-DD）" eg:"2026-09-26"`
	EndDate     string          `json:"endDate"     dc:"周期结束日（date-only，YYYY-MM-DD）" eg:"2026-10-25"`
	CheckedDays int             `json:"checkedDays" dc:"能够核对的天数（周期内已有固定班制成员每日记录的天数）" eg:"20"`
	WorkButRest []*MismatchItem `json:"workButRest" dc:"日历为上班日、但飞书排班有人休息的日期，按日期升序" eg:"[]"`
	RestButWork []*MismatchItem `json:"restButWork" dc:"日历为休息日、但飞书排班有人有班次的日期，按日期升序" eg:"[]"`
}

// MismatchItem 是一个不一致的日期。
type MismatchItem struct {
	WorkDate     string `json:"workDate"     dc:"日期（date-only，YYYY-MM-DD）" eg:"2026-10-10"`
	InCalendar   bool   `json:"inCalendar"   dc:"日历里是否有这一天：true=有例外行 false=按默认正常工作日判定" eg:"true"`
	Remark       string `json:"remark"       dc:"日历里的备注；不在日历里时为空串" eg:"周末"`
	ShiftMembers int    `json:"shiftMembers" dc:"当天飞书排班有班次的固定班制成员数" eg:"35"`
	RestMembers  int    `json:"restMembers"  dc:"当天飞书排班为休息的固定班制成员数" eg:"0"`
}
