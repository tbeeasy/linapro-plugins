// 本文件集中定义审批结果同步对外返回的业务错误码。
//
// 这些错误只会出现在飞书事件回调的处理结果里（调用方是飞书，只看 HTTP 状态码），文案仅供日志排查。
package approvalsync

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeDocumentUnmatched：按 uuid 与 instance_code 都找不到本地单据。返回失败让飞书重推：
	// 事件可能早于本地回填 instance_code 到达（决策 17）。
	CodeDocumentUnmatched = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_APPROVAL_DOCUMENT_UNMATCHED",
		"审批事件找不到对应的本地单据",
		gcode.CodeNotFound,
	)
	// CodeAppMismatch：事件来源应用与单据提交时使用的应用不一致，拒绝入账。
	CodeAppMismatch = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_APPROVAL_APP_MISMATCH",
		"审批事件来源应用与单据不一致",
		gcode.CodeNotAuthorized,
	)
	// CodeDocumentAmbiguous：同一个 uuid 命中多张单据（单据号生成异常），拒绝入账等人工处理。
	CodeDocumentAmbiguous = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_APPROVAL_DOCUMENT_AMBIGUOUS",
		"审批事件对应多张本地单据",
		gcode.CodeInternalError,
	)
)
