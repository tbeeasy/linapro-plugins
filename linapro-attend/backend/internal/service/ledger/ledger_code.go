// 本文件集中定义假期余额台账对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；具体数量与额度行只进日志与 cause。
package ledger

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeBalanceNotFound：没有覆盖请假开始日的年假 / 病假台账行。
	CodeBalanceNotFound = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_BALANCE_NOT_FOUND",
		"没有覆盖请假日期的假期额度",
		gcode.CodeNotFound,
	)
	// CodeBalanceInsufficient：剩余额度（扣掉预占）不足，不允许超额（决策 22）。
	CodeBalanceInsufficient = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_BALANCE_INSUFFICIENT",
		"假期余额不足",
		gcode.CodeOperationFailed,
	)
	// CodeCompGrantRequired：调休请假没有选择额度（每次只能选一笔，决策 28）。
	CodeCompGrantRequired = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_COMP_GRANT_REQUIRED",
		"请选择一笔调休额度",
		gcode.CodeMissingParameter,
	)
	// CodeCompGrantNotFound：调休额度不存在、不属于本人或已作废（不区分，避免泄露他人额度存在性）。
	CodeCompGrantNotFound = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_COMP_GRANT_NOT_FOUND",
		"调休额度不存在",
		gcode.CodeNotFound,
	)
	// CodeCompGrantExpired：请假开始日晚于调休额度的到期日。
	CodeCompGrantExpired = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_COMP_GRANT_EXPIRED",
		"调休额度已过期",
		gcode.CodeOperationFailed,
	)
)
