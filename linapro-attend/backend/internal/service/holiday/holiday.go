// Package holiday 维护按租户的节假日例外日历（任务组 7，design D7）。
//
// 日历只存例外日期：周六日、法定节假日、调休补班；表里没有的日期一律视为正常工作日。
// 管理端按考勤周期组织（上月起始日至本月起始日前一天，起始日读租户配置，周期计算复用 service/period）：
//   - ListPeriods：按年列出 12 个周期，每个周期一行，带例外日期的分类计数；
//   - Open：打开某个周期的编辑页，返回已保存的行，并按星期几预填未保存的周六日（预填不落库）；
//   - Save：整周期覆盖，单事务内插入新增行、更新改动行、删除未提交的行；
//   - Check：日历与飞书排班的一致性提示，只列差异，不改日历也不改排班。
//
// 日历是租户级配置，没有员工维度：调用方（管理端控制器）先经 empscope.ForAdmin 校验数据范围，
// 再把范围里的租户传进来，本组件所有查询与写入都以该租户为条件。
//
// 表没有 deleted_at：整周期覆盖要求「删掉的日期不再作为例外存在」，且 (tenant_id, work_date) 唯一，
// 软删除会让删了又加回同一天时撞唯一键，因此删除是硬删除（任务 7.1 记录）。
package holiday

import (
	"context"
	"time"

	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// Service 是节假日日历的查询、编辑与一致性校验。
type Service interface {
	// ListPeriods 按年返回该年 12 个周期（周期名 year-01 至 year-12，取结束月份），按周期名升序。
	//
	// 每个周期带已保存例外日期的分类计数；没有任何行的周期计数全为 0（前端据此显示「未配置」）。
	// 数据库只查 1 次：按 12 个周期合起来的日期区间取投影列，在内存里按周期分桶（周期边界取决于租户
	// 起始日配置，不在库里，按 SQL 表达式分组要用数据库专有的日期函数）。year 超出 MinYear~MaxYear
	// 返回 CodeYearInvalid；数据库读取失败返回错误。
	ListPeriods(ctx context.Context, tenantID, year int) ([]*PeriodSummary, error)
	// Open 返回周期编辑页的明细：已保存的行（Saved=true）加上按星期几预填的周六日（Saved=false）。
	//
	// 预填剔除该周期里已经保存的日期（不论是休息、法定节假日还是调休补班），因此重复打开不会出现
	// 同一日期两行；预填只出现在返回值里，不写库。明细按日期升序。周期名不是 yyyy-MM 返回
	// CodePeriodNameInvalid；数据库读取失败返回错误。
	Open(ctx context.Context, tenantID int, periodName string) (*PeriodDays, error)
	// Save 以 days 整周期覆盖该周期的日历，返回插入、更新、删除的行数。
	//
	// 校验全部通过后才开事务：日期必须落在周期内（CodeDateOutOfPeriod）、不能重复（CodeDateDuplicated），
	// 三个标记只能是 0 / 1（CodeFlagInvalid），法定节假日不能同时是上班日（CodeStatutoryMustRest），
	// 备注最多 MaxRemarkLength 个字（CodeRemarkTooLong）。事务内读出该周期现有行，删除未提交的、
	// 插入新增的、更新内容有变化的（内容没变的行不写，updated_at 保持不变）；任一步失败整体回滚，
	// 日历保持保存前的样子。days 为空表示把该周期清空。Days 的 Saved 字段被忽略。
	Save(ctx context.Context, tenantID int, periodName string, days []Day) (*SaveResult, error)
	// Check 列出该周期里日历与飞书排班不一致的日期，只做提示，不改任何数据。
	//
	// 飞书排班取自每日考勤记录（预建、排班刷新与对账从飞书 user_daily_shifts 写入的排班状态），只统计
	// 固定班制考勤组（group_type=0）的成员：排班制（主播、客服）本来就不按日历上下班，计入只会刷屏。
	// 一次分组聚合查询拿到「每天有班次 / 休息各几人」，与日历逐日比较：日历是上班日（无例外行或
	// is_work=1）但有人休息的列入 WorkButRest，日历是休息日但有人有班次的列入 RestButWork。
	// 还没有每日记录的日期（未来日期、预建之前）无法核对，不计入 CheckedDays。数据库读取失败返回错误。
	Check(ctx context.Context, tenantID int, periodName string) (*CheckResult, error)
}

// 年份范围：ListPeriods 只接受这个区间内的年份，防止任意大数造成无意义的区间查询。
const (
	// MinYear 是可查询的最早年份。
	MinYear = 2000
	// MaxYear 是可查询的最晚年份。
	MaxYear = 2100
	// MaxRemarkLength 是备注的最大字数，与表列 VARCHAR(255) 一致（PostgreSQL 按字符计）。
	MaxRemarkLength = 255
	// MaxPeriodDays 是一个周期最多能提交的行数：周期最长 31 天，每个日期最多一行，取两倍做宽松上限。
	// 它只限制提交列表的长度（请求体的字节上限由宿主 HTTP 中间件负责），避免超长列表进入逐行校验。
	MaxPeriodDays = 62
)

// PeriodSummary 是周期列表的一行。
type PeriodSummary struct {
	// Period 是周期名与起止日期。
	Period period.Period
	// Days 是已保存的例外日期总数。
	Days int
	// RestDays 是 is_work=0 的天数（周末与法定节假日）。
	RestDays int
	// WorkDays 是 is_work=1 的天数（调休补班）。
	WorkDays int
	// StatutoryDays 是法定节假日天数。
	StatutoryDays int
}

// Day 是日历里的一天。
type Day struct {
	// WorkDate 是日期（只看年月日）。
	WorkDate time.Time
	// IsWork 当天是否上班：0=休息 1=上班（调休补班）。
	IsWork int
	// IsAttendance 是否计入应出勤：0=否 1=是（法定节假日带薪为 1，普通周末为 0）。
	IsAttendance int
	// IsStatutoryHoliday 是否法定节假日：0=否 1=是。
	IsStatutoryHoliday int
	// Remark 是节日名与备注。
	Remark string
	// Saved 表示该行已保存在库里；false 表示本次打开按周六日预填、尚未保存。只在 Open 的返回中有意义。
	Saved bool
}

// PeriodDays 是周期编辑页的明细。
type PeriodDays struct {
	// Period 是周期名与起止日期。
	Period period.Period
	// Days 是已保存的行与预填的周六日，按日期升序。
	Days []*Day
}

// SaveResult 是整周期覆盖的结果。
type SaveResult struct {
	// Inserted 是新插入的行数。
	Inserted int
	// Updated 是内容有变化而更新的行数。
	Updated int
	// Deleted 是未出现在提交列表里而删除的行数。
	Deleted int
}

// CheckResult 是一致性校验结果。
type CheckResult struct {
	// Period 是周期名与起止日期。
	Period period.Period
	// CheckedDays 是周期内已有固定班制成员每日记录、能够核对的天数。
	CheckedDays int
	// WorkButRest 是日历判定为上班、但飞书排班有人休息的日期，按日期升序。
	WorkButRest []*Mismatch
	// RestButWork 是日历判定为休息、但飞书排班有人有班次的日期，按日期升序。
	RestButWork []*Mismatch
}

// Mismatch 是一个不一致的日期。
type Mismatch struct {
	// WorkDate 是日期。
	WorkDate time.Time
	// InCalendar 表示日历里有这一天的例外行；false 表示按默认正常工作日判定。
	InCalendar bool
	// Remark 是日历里的备注；不在日历里时为空。
	Remark string
	// ShiftMembers 是当天飞书排班有班次的固定班制成员数。
	ShiftMembers int
	// RestMembers 是当天飞书排班为休息的固定班制成员数。
	RestMembers int
}

// serviceImpl 是 Service 的默认实现。
type serviceImpl struct {
	// periods 是考勤周期服务，用来按租户读周期起始日；与手动重拉、当前周期接口共用注册期的同一实例。
	periods period.Service
	// upsert 是整周期覆盖的写入步骤（生产固定为 upsertHolidays）。单独成字段是为了让同包测试在
	// 「已删除、未写入」之间注入失败，验证整个事务回滚；不对包外暴露。
	upsert func(ctx context.Context, rows []*do.Holiday) error
}

// 编译期断言：Service 只有一个实现。
var _ Service = (*serviceImpl)(nil)

// New 构造节假日日历服务。periods 由插件注册期传入，不在方法内 New。
func New(periods period.Service) Service {
	return &serviceImpl{periods: periods, upsert: upsertHolidays}
}
