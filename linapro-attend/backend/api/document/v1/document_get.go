// 本文件定义管理端单据详情接口（任务 6.1d，design D10）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// GetReq 是管理端单据详情请求。
type GetReq struct {
	g.Meta `path:"/documents/{docNo}" method:"get" tags:"考勤单据" summary:"单据详情" dc:"按单据号查询一张单据。只在当前租户内查找，其他租户的单据与不存在的单据一律返回「单据不存在」，不区分两者" permission:"linapro-attend:document:query"`
	DocNo  string `json:"docNo" v:"required" dc:"本地单据号" eg:"LV20261120093000a1b2c3d4"`
}

// GetRes 是管理端单据详情响应。
type GetRes struct {
	*DocumentItem
}
