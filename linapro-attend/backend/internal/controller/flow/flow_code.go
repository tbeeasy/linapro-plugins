// 本文件集中定义打卡流水控制器对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；{field} 占位符由 bizerr.P 填充。
package flow

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeDateInvalid：日期不是 YYYY-MM-DD 格式。
	CodeDateInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_FLOW_DATE_INVALID",
		"{field}格式不正确，应为 YYYY-MM-DD",
		gcode.CodeInvalidParameter,
	)
)
