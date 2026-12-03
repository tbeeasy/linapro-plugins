// 本文件集中定义单据锁对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；具体原因（哪个键、Redis 返回什么）只进 cause 与日志。
package doclock

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeDocBusy：同一员工的另一笔单据正在写入，短重试后仍未抢到锁（design D17）。
	CodeDocBusy = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_BUSY",
		"单据正在处理，请稍后再试",
		gcode.CodeOperationFailed,
	)
	// CodeLockUnavailable：抢锁时 Redis 不可用。
	CodeLockUnavailable = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_LOCK_UNAVAILABLE",
		"单据服务暂时不可用，请稍后再试",
		gcode.CodeInternalError,
	)
)
