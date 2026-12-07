// 本文件集中定义节假日日历对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；{name}、{date} 等占位符由 bizerr.P 填充。
package holiday

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeYearInvalid：年份超出可查询范围。
	CodeYearInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_YEAR_INVALID",
		"年份 {year} 超出范围 {min}~{max}",
		gcode.CodeInvalidParameter,
	)
	// CodePeriodNameInvalid：周期名不是 yyyy-MM。
	CodePeriodNameInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_PERIOD_INVALID",
		"考勤周期名「{name}」不正确，应为 YYYY-MM",
		gcode.CodeInvalidParameter,
	)
	// CodeDateOutOfPeriod：提交的日期不在周期内。
	CodeDateOutOfPeriod = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_DATE_OUT_OF_PERIOD",
		"{date} 不在 {name} 周期（{start} 至 {end}）内",
		gcode.CodeInvalidParameter,
	)
	// CodeDateDuplicated：同一日期提交了两次。
	CodeDateDuplicated = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_DATE_DUPLICATED",
		"{date} 重复出现，每个日期只能有一行",
		gcode.CodeInvalidParameter,
	)
	// CodeFlagInvalid：是否上班 / 计入应出勤 / 法定节假日不是 0 或 1。
	CodeFlagInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_FLAG_INVALID",
		"{date} 的「{field}」只能是 0 或 1",
		gcode.CodeInvalidParameter,
	)
	// CodeStatutoryMustRest：法定节假日同时标成了上班日。
	CodeStatutoryMustRest = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_STATUTORY_MUST_REST",
		"{date} 标为法定节假日时不能同时标为上班",
		gcode.CodeInvalidParameter,
	)
	// CodeRemarkTooLong：备注超长。
	CodeRemarkTooLong = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_REMARK_TOO_LONG",
		"{date} 的备注最多 {max} 个字",
		gcode.CodeInvalidParameter,
	)
	// CodeTooManyDays：一次提交的行数超过上限。
	CodeTooManyDays = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_TOO_MANY_DAYS",
		"一次最多提交 {max} 行，实际 {count} 行",
		gcode.CodeInvalidParameter,
	)
)
