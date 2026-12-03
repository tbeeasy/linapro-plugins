// 本文件定义员工端「我的单据」详情接口（任务 6.1d，design D10）。
package v1

import (
	"github.com/gogf/gf/v2/frame/g"
)

// GetReq 是员工端单据详情请求。
type GetReq struct {
	g.Meta `path:"/documents/{docNo}" method:"get" tags:"员工端-考勤单据" summary:"我的单据详情" dc:"员工按单据号查看本人的一张单据。他人的单据与不存在的单据一律返回「单据不存在」，不泄露他人单据是否存在"`
	DocNo  string `json:"docNo" v:"required" dc:"本地单据号" eg:"LV20261120093000a1b2c3d4"`
}

// GetRes 是员工端单据详情响应。
type GetRes struct {
	*DocumentItem
}
