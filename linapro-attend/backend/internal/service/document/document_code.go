// 本文件集中定义单据组件对外返回的业务错误码。
//
// 插件未启用 i18n（design D1），文案直接写中文；{field} 等占位符由 bizerr.P 填充。
package document

import (
	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeFieldRequired：必填项为空（飞书不校验必填，本地拦截）。
	CodeFieldRequired = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_FIELD_REQUIRED",
		"{field}不能为空",
		gcode.CodeMissingParameter,
	)
	// CodeInvalidType：单据类型或假期类型不在字典取值内。
	CodeInvalidType = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_TYPE_INVALID",
		"单据类型或假期类型不正确",
		gcode.CodeInvalidParameter,
	)
	// CodeTimeRangeInvalid：结束时间不晚于开始时间。
	CodeTimeRangeInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_TIME_RANGE_INVALID",
		"结束时间必须晚于开始时间",
		gcode.CodeInvalidParameter,
	)
	// CodeDurationUnitMismatch：时长单位与假期类型不符（按天的填了小时，或反之；两个控件只填一个）。
	CodeDurationUnitMismatch = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_DURATION_UNIT_MISMATCH",
		"该假期类型按{unit}请，请填写时长（{unit}）",
		gcode.CodeInvalidParameter,
	)
	// CodeDurationInvalid：按天的时长不是 0.5 的正整数倍，或按小时的时长不是正数。
	CodeDurationInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_DURATION_INVALID",
		"时长不正确：按天须为 0.5 的倍数，按小时须大于 0",
		gcode.CodeInvalidParameter,
	)
	// CodeFlexRestExceedsOT：弹性调休的调休时长超过加班时长（design D9）。
	CodeFlexRestExceedsOT = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_FLEX_REST_EXCEEDS_OT",
		"调休时长不能超过加班时长",
		gcode.CodeInvalidParameter,
	)
	// CodeOTCompInvalid：普通加班选了「两者都要」或没有选补偿方式（决策 29）。
	CodeOTCompInvalid = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_OT_COMP_INVALID",
		"请在加班费与调休中选择一种补偿方式",
		gcode.CodeInvalidParameter,
	)
	// CodeOverlap：与同员工的有效单据（审批中、已通过）时间重叠（design D17）。
	CodeOverlap = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_OVERLAP",
		"时间区间与已有单据重叠",
		gcode.CodeOperationFailed,
	)
	// CodeDocumentNotFound：单据不存在或不在当前数据范围内（不区分，避免泄露存在性）。
	CodeDocumentNotFound = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_DOC_NOT_FOUND",
		"单据不存在",
		gcode.CodeNotFound,
	)
)
