// 本文件集中定义打卡事件接入组件对外返回的业务错误码。
//
// 每个错误都是 bizerr.Code，携带稳定的 errorCode 与兜底中文文案；插件未启用 i18n
// （design D1），不需要语言资源。具体原因（哪个应用、哪条记录、数据库返回什么）只进日志
// 与 cause，不进响应文案——回调的失败信息只对飞书可见，飞书只看 HTTP 状态码。
package flowingest

import (
	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeInvalidCallback：请求体不是合法的飞书事件回调（缺少 record_id、check_time 无法解析等）。
	// 返回失败让飞书重推没有意义，但也不返回成功，避免静默丢数据。
	CodeInvalidCallback = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_INVALID",
		"打卡事件格式不正确",
		gcode.CodeInvalidParameter,
	)
	// CodeTokenMismatch：header.token 与该应用配置的 Verification Token 不一致。
	CodeTokenMismatch = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_TOKEN_MISMATCH",
		"打卡事件校验失败",
		gcode.CodeNotAuthorized,
	)
	// CodeUnknownApp：header.app_id 不属于任何已配置的飞书应用。
	CodeUnknownApp = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_APP_UNKNOWN",
		"打卡事件来源应用未配置",
		gcode.CodeInvalidParameter,
	)
	// CodeStoreFailed：流水落库失败。
	CodeStoreFailed = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_STORE_FAILED",
		"打卡流水落库失败",
		gcode.CodeInternalError,
	)
	// CodeEmployeeUnresolved：员工目录可用，但查不到该飞书身份（通常是两次员工同步之间入职的新人）。
	// 流水已落库（emp_id=0），返回失败让飞书重推；员工同步后重推即可回填员工（design D3）。
	CodeEmployeeUnresolved = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_EMPLOYEE_UNRESOLVED",
		"打卡员工尚未同步",
		gcode.CodeNotFound,
	)
	// CodeCallbackTimeout：回调处理超过 2 秒时限（design D3），返回失败让飞书重推。
	CodeCallbackTimeout = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_CALLBACK_TIMEOUT",
		"打卡事件处理超时",
		gcode.CodeInternalError,
	)
)

// bizerrWrap 把技术错误包装成对调用方可见的业务错误，原始原因只作为 cause 进日志。
func bizerrWrap(cause error, code *bizerr.Code) error {
	return bizerr.WrapCode(cause, code)
}

// bizerrNew 返回只带原因的调用方可见业务错误。
func bizerrNew(reason string, code *bizerr.Code) error {
	return bizerr.WrapCode(gerror.New(reason), code)
}
