// 本文件集中定义数据范围对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文。
package empscope

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeEmployeeContextMissing：员工端请求缺少员工身份（未经 empcap.EmpAuth 或 token 无效）。
	CodeEmployeeContextMissing = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_EMPLOYEE_CONTEXT_MISSING",
		"员工身份无效，请重新登录",
		gcode.CodeNotAuthorized,
	)
	// CodeScopeUnsupported：管理端角色的数据范围不是「全部」或「本租户」（design D10：按失败关闭处理）。
	CodeScopeUnsupported = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_SCOPE_UNSUPPORTED",
		"当前角色的数据范围不支持访问考勤数据",
		gcode.CodeNotAuthorized,
	)
)
