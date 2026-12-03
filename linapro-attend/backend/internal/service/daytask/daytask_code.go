// 本文件集中定义每日记录任务组件对外返回的业务错误码（目前只有管理端手动重拉的入参校验）。
//
// 插件未启用 i18n（design D1），文案直接写中文；{max} 等占位符由 bizerr.P 填充。
package daytask

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeRepullRangeInvalid：开始日期晚于结束日期。
	CodeRepullRangeInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_REPULL_RANGE_INVALID",
		"开始日期不能晚于结束日期",
		gcode.CodeInvalidParameter,
	)
	// CodeRepullFutureDate：结束日期晚于今天（未来的日期飞书没有流水与打卡结果）。
	CodeRepullFutureDate = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_REPULL_FUTURE_DATE",
		"结束日期不能晚于今天",
		gcode.CodeInvalidParameter,
	)
	// CodeRepullRangeTooLong：区间超过上限天数（design D22「手动重拉」：≤ 31 天）。
	CodeRepullRangeTooLong = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_REPULL_RANGE_TOO_LONG",
		"重拉区间最多 {max} 天，当前为 {days} 天",
		gcode.CodeInvalidParameter,
	)
	// CodeRepullTooManyEmployees：一次指定的工号超过上限。
	CodeRepullTooManyEmployees = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_REPULL_TOO_MANY_EMPLOYEES",
		"一次最多指定 {max} 个工号，不指定表示全体",
		gcode.CodeInvalidParameter,
	)
	// CodeRepullForceOutsidePeriod：勾选强制刷新但区间不全在当前考勤周期内（design D6 / D22）。
	CodeRepullForceOutsidePeriod = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_REPULL_FORCE_OUTSIDE_PERIOD",
		"强制刷新只能用于当前考勤周期（{start} 至 {end}）",
		gcode.CodeInvalidParameter,
	)
)
