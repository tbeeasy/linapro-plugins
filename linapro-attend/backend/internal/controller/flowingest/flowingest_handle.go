// 本文件实现飞书事件回调（打卡流水与员工入职）的 HTTP 接入。
//
// 响应约定（design D2）：
//   - URL 校验请求原样回写 {"challenge": "..."}；
//   - 事件处理成功回写 {"code": 0}；
//   - 处理失败回写 HTTP 500，让飞书按退避策略重推（实测重推间隔约 20 秒、约 5 分钟）。
//
// 三种响应都由本函数直接写响应体，不返回业务 DTO：宿主统一响应中间件在检测到
// 「处理器已经写入字节」时不再包装（见 apps/lina-core/internal/service/middleware/middleware_response.go
// 的 BufferLength/BytesWritten 判断），因此 challenge 不会被套进 code/message/data 信封。
package flowingest

import (
	"context"
	"net/http"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"

	"lina-core/pkg/logger"
)

// 回调响应体里 code=0 表示成功，与飞书事件订阅的通用约定一致。
const responseCodeSuccess = 0

// Handle 处理一次飞书事件回调。
//
// 请求体原样交给接入服务解析：飞书 2.0 事件体字段较多且部分字段类型不稳定，
// 不在控制器层做结构体绑定，避免绑定失败把可处理的事件挡在外面。
func (c *Controller) Handle(r *ghttp.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), callbackTimeout)
	defer cancel()

	outcome, err := c.ingest.Handle(ctx, r.GetBody())
	if err != nil {
		// 失败详情只进日志：回调的调用方是飞书，它只看 HTTP 状态码。
		logger.Errorf(ctx, "linapro-attend：飞书事件回调处理失败：%v", err)
		r.Response.Status = http.StatusInternalServerError
		r.Response.WriteJson(g.Map{
			"code":    1,
			"message": "处理失败",
		})
		return
	}
	if outcome.URLVerification {
		// challenge 必须原样回写，不能加字段、不能包信封，否则飞书后台保存回调地址会失败。
		r.Response.WriteJson(g.Map{"challenge": outcome.Challenge})
		return
	}
	r.Response.WriteJson(g.Map{"code": responseCodeSuccess})
}
