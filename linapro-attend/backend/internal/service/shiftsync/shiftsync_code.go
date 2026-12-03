// 本文件集中定义考勤组与班次同步组件的业务错误码。
//
// 每个错误都是 bizerr.Code，对调用方可见的响应携带稳定 errorCode 与兜底中文文案；
// 插件未启用 i18n（design D1），不需要语言资源。具体失败原因（哪个应用、飞书返回什么）
// 只进日志与 cause，不进响应文案。
package shiftsync

import (
	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeSyncFailed：同步整体失败——没有配置任何应用，或全部应用都同步失败。
	// 单个应用失败不算整体失败，会出现在 RunResult.Apps 明细里。
	CodeSyncFailed = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_SYNC_FAILED",
		"考勤组与班次同步失败",
		gcode.CodeInternalError,
	)
)

// bizerrNewSyncFailed 返回同步失败错误，reason 作为 cause 只进日志。
func bizerrNewSyncFailed(reason string) error {
	return bizerr.WrapCode(gerror.New(reason), CodeSyncFailed)
}
