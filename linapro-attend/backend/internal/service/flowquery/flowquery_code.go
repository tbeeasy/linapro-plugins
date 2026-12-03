// 本文件集中定义流水查询对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；{max} 等占位符由 bizerr.P 填充。
package flowquery

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeRangeInvalid：开始日期晚于结束日期。
	CodeRangeInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_FLOW_RANGE_INVALID",
		"开始日期不能晚于结束日期",
		gcode.CodeInvalidParameter,
	)
	// CodeRangeTooLong：日期区间超过上限。
	CodeRangeTooLong = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_FLOW_RANGE_TOO_LONG",
		"查询区间最多 {max} 天",
		gcode.CodeInvalidParameter,
	)
)
