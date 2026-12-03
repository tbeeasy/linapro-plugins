// 本文件集中定义考勤数据同步相关组件对外返回的业务错误码，供控制器与任务处理函数匹配。
//
// 每个错误都是 bizerr.Code，对调用方可见的响应携带稳定的 errorCode 与兜底文案；
// 插件未启用 i18n（design D1），不需要语言资源。飞书原始错误码、错误信息与 request_id
// 由共享库 larkattend 的 *FeishuError 承载，只进日志与 cause，不进响应文案。
package larksvc

import (
	"time"

	"github.com/gogf/gf/v2/errors/gcode"

	"lina-core/pkg/bizerr"
)

// 业务错误定义。
var (
	// CodeAppNotConfigured：请求的 app_id 不在 plugin.linapro-attend.lark_apps 配置里。
	// 这属于配置错误，不是可重试错误。
	CodeAppNotConfigured = bizerr.MustDefine(
		"PLUGIN_LINAPRO_ATTEND_LARK_APP_NOT_CONFIGURED",
		"飞书应用未配置",
		gcode.CodeInvalidParameter,
	)
)

// timeFromUnix 把秒级时间戳转换为 time.Time，供流水查询区间使用。
func timeFromUnix(seconds int64) time.Time {
	return time.Unix(seconds, 0)
}
