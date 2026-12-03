// Package larkcfg 读取并校验 linapro-attend 自己的飞书考勤应用配置。
//
// 配置键是插件私有键 plugin.linapro-attend.lark_apps，值是一个数组，每个元素是
// 一个飞书企业（应用）的凭据与事件校验 Token：
//
//	plugin:
//	  linapro-attend:
//	    lark_apps:
//	      - app_id: cli_xxx
//	        secret_key: "xxx"
//	        verification_token: "xxx"
//	        name: 霍尔果斯
//
// 本包只负责「读 + 校验」，不建客户端、不调接口；客户端由考勤服务按应用各建一个。
// 凭据只允许来自宿主静态配置（密钥绝不入库），配置变更需要重启宿主才生效。
package larkcfg

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/util/gconv"

	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// ConfigKey 是本插件的飞书考勤应用配置键（插件私有，单消费方）。
const ConfigKey = "plugin.linapro-attend.lark_apps"

// App 是一个飞书考勤应用的配置。
type App struct {
	// AppID 是飞书应用的 App ID（cli_xxx）。
	AppID string `json:"app_id"`
	// SecretKey 是飞书应用的 App Secret，只用于换 tenant_access_token。
	SecretKey string `json:"secret_key"`
	// VerificationToken 是飞书开发者后台「事件订阅」页的 Token，回调按 header.token 比对。
	// 本任务组（考勤数据同步）只做客户端，事件回调在任务组 4 接入。
	VerificationToken string `json:"verification_token"`
	// Name 是显示名（例如「霍尔果斯」），只用于日志与结果标识，不参与寻址。
	Name string `json:"name"`
}

// Load 从宿主配置读取并校验全部考勤应用。
//
// 配置缺失时返回空切片且不报错，由调用方决定「没有应用」是否构成问题；配置存在但
// 含空 app_id、空 secret_key 或重复 app_id 时返回错误，且不返回部分结果——半份配置
// 比没有配置更难排查。重复 app_id 会让镜像表按 app_id 覆盖写入互相打架。
func Load(ctx context.Context, hostConfig hostconfigcap.Service) ([]App, error) {
	if hostConfig == nil {
		return nil, gerror.New("larkcfg：宿主配置能力不可用")
	}
	v, err := hostConfig.Get(ctx, ConfigKey, nil)
	if err != nil {
		return nil, gerror.Wrapf(err, "larkcfg：读取 %s 配置失败", ConfigKey)
	}
	if v == nil || v.IsNil() {
		return nil, nil
	}
	apps, err := decodeApps(v.Val())
	if err != nil {
		return nil, err
	}
	if err := validateApps(apps); err != nil {
		return nil, err
	}
	return apps, nil
}

// decodeApps 把配置值解析为应用清单。空值视为空清单。
func decodeApps(raw any) ([]App, error) {
	if raw == nil {
		return nil, nil
	}
	var apps []App
	if err := gconv.Structs(raw, &apps); err != nil {
		return nil, gerror.Wrapf(err, "larkcfg：%s 结构解析失败", ConfigKey)
	}
	return apps, nil
}

// validateApps 校验应用清单：app_id 与 secret_key 必填，app_id 不得重复。
func validateApps(apps []App) error {
	seen := make(map[string]struct{}, len(apps))
	for i := range apps {
		app := &apps[i]
		if app.AppID == "" {
			return gerror.Newf("larkcfg：%s 第 %d 项缺少 app_id", ConfigKey, i+1)
		}
		if app.SecretKey == "" {
			return gerror.Newf("larkcfg：%s 的 %s 缺少 secret_key", ConfigKey, app.AppID)
		}
		if _, dup := seen[app.AppID]; dup {
			return gerror.Newf("larkcfg：%s 中 app_id %s 重复", ConfigKey, app.AppID)
		}
		seen[app.AppID] = struct{}{}
	}
	return nil
}
