// 本文件测试 stage.go 的招聘阶段列表查询接口，使用 httptest 替身。

package moka

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGetStagesList_Success 验证以 GET 调用阶段列表接口并解析阶段 ID、名称与类型。
func TestGetStagesList_Success(t *testing.T) {
	// 来自 Moka 文档的真实示例（已裁剪）。
	const resp = `{"code":200,"msg":"success","data":[{"id":105019,"name":"初筛","type":100},{"id":105021,"name":"面试","type":201}]}`
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if _, err := w.Write([]byte(resp)); err != nil {
			t.Errorf("写响应体失败: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))

	stages, err := c.GetStagesList(context.Background())
	if err != nil {
		t.Fatalf("GetStagesList: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("method: got %q want GET", gotMethod)
	}
	if gotPath != "/api-platform/v2/stage/getStagesList" {
		t.Fatalf("path: got %q", gotPath)
	}
	if len(stages) != 2 {
		t.Fatalf("expected 2 stages, got %d", len(stages))
	}
	if stages[0].Name != "初筛" || stages[0].Type != 100 {
		t.Fatalf("stage[0] mismatch: %+v", stages[0])
	}
}
