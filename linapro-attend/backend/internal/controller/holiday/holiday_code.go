// 本文件集中定义节假日日历控制器对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；{value} 占位符由 bizerr.P 填充。
package holiday

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeDateInvalid：提交的日期不是 YYYY-MM-DD 格式。
	CodeDateInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_HOLIDAY_DATE_INVALID",
		"日期「{value}」格式不正确，应为 YYYY-MM-DD",
		gcode.CodeInvalidParameter,
	)
)
