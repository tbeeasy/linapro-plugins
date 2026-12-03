// 本文件覆盖回调 HTTP 接入的响应约定：challenge 原样返回、不写数据、失败返回 500。
//
// 用例启动一个真实 HTTP 服务，并挂上与宿主统一响应中间件同构的 ghttp.MiddlewareHandlerResponse，
// 用于证明控制器自己写响应体后不会被包装成 code/message/data 信封。
package flowingest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"

	flowingestsvc "lina-plugin-linapro-attend/backend/internal/service/flowingest"
)

// fakeIngest 是接入服务的替身：按调用次数返回预置结果。
type fakeIngest struct {
	// outcome 是每次调用返回的处理结果。
	outcome *flowingestsvc.Outcome
	// err 非空时返回该错误。
	err error
	// bodies 记录收到的原始请求体，用于确认控制器没有提前改写请求。
	bodies [][]byte
}

// Handle 记录请求体并返回预置结果。
func (f *fakeIngest) Handle(_ context.Context, body []byte) (*flowingestsvc.Outcome, error) {
	f.bodies = append(f.bodies, body)
	return f.outcome, f.err
}

// newCallbackServer 按生产装配启动最小回调服务：统一响应中间件 + 回调控制器。
func newCallbackServer(t *testing.T, ingest flowingestsvc.Service) string {
	t.Helper()
	server := ghttp.GetServer("attend-flow-callback-test-" + t.Name())
	server.SetAddr("127.0.0.1:0")
	server.SetDumpRouterMap(false)
	controller := New(ingest)
	server.Group("/open/v1", func(group *ghttp.RouterGroup) {
		group.Middleware(ghttp.MiddlewareHandlerResponse)
		group.POST("/event", controller.Handle)
	})
	if err := server.Start(); err != nil {
		t.Fatalf("启动测试服务失败：%v", err)
	}
	t.Cleanup(func() {
		if err := server.Shutdown(); err != nil {
			t.Logf("关闭测试服务失败：%v", err)
		}
	})
	return "http://" + server.GetListenedAddress() + "/open/v1/event"
}

// postCallback 以 JSON 请求体触发一次回调，返回状态码与原始响应体。
func postCallback(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := g.Client().ContentJson().Post(context.Background(), url, body)
	if err != nil {
		t.Fatalf("请求回调地址失败：%v", err)
	}
	defer func() {
		if closeErr := resp.Close(); closeErr != nil {
			t.Logf("关闭响应失败：%v", closeErr)
		}
	}()
	return resp.StatusCode, string(resp.ReadAll())
}

// TestHandleWritesChallengeVerbatim 校验 URL 校验响应只有 challenge 字段，不被统一响应包装改写。
func TestHandleWritesChallengeVerbatim(t *testing.T) {
	ingest := &fakeIngest{outcome: &flowingestsvc.Outcome{URLVerification: true, Challenge: "abc"}}
	url := newCallbackServer(t, ingest)

	status, raw := postCallback(t, url, `{"type":"url_verification","challenge":"abc"}`)
	if status != http.StatusOK {
		t.Fatalf("状态码期望 200，实际 %d（响应：%s）", status, raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%s", raw)
	}
	if len(payload) != 1 || payload["challenge"] != "abc" {
		t.Fatalf("响应必须原样回写 challenge，实际：%s", raw)
	}
	if len(ingest.bodies) != 1 || string(ingest.bodies[0]) != `{"type":"url_verification","challenge":"abc"}` {
		t.Fatalf("控制器应把原始请求体交给接入服务，实际：%q", ingest.bodies)
	}
}

// TestHandleWritesSuccessCode 校验事件处理成功时回写 {"code":0}。
func TestHandleWritesSuccessCode(t *testing.T) {
	ingest := &fakeIngest{outcome: &flowingestsvc.Outcome{RecordID: "rec-1", EmpID: 42}}
	url := newCallbackServer(t, ingest)

	status, raw := postCallback(t, url, `{"schema":"2.0","event":{"record_id":"rec-1"}}`)
	if status != http.StatusOK {
		t.Fatalf("状态码期望 200，实际 %d（响应：%s）", status, raw)
	}
	if raw != `{"code":0}` {
		t.Fatalf("成功响应期望 {\"code\":0}，实际：%s", raw)
	}
}

// TestHandleReturnsFailureStatus 校验处理失败返回 500，让飞书按退避策略重推。
func TestHandleReturnsFailureStatus(t *testing.T) {
	ingest := &fakeIngest{err: errors.New("落库失败")}
	url := newCallbackServer(t, ingest)

	status, raw := postCallback(t, url, `{"schema":"2.0","event":{"record_id":"rec-2"}}`)
	if status != http.StatusInternalServerError {
		t.Fatalf("状态码期望 500，实际 %d（响应：%s）", status, raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("失败响应必须是 JSON：%s", raw)
	}
	if payload["code"] != float64(1) {
		t.Fatalf("失败响应 code 期望 1，实际：%s", raw)
	}
}
