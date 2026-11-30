// 本文件测试 client.go 的传输层与鉴权头，并提供本包各接口测试共用的 httptest 客户端替身。

package moka

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newTestServer 返回一个指向测试服务器的客户端，该服务器按给定的状态码与
// 响应体应答，并捕获最近一次请求的路径与请求体。服务器随当前测试结束关闭。
func newTestServer(t *testing.T, status int, respBody string, capture func(path string, reqBody []byte)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("读取请求体失败: %v", err)
		}
		if capture != nil {
			capture(r.URL.Path, body)
		}
		w.WriteHeader(status)
		if _, err := w.Write([]byte(respBody)); err != nil {
			t.Errorf("写响应体失败: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))
}

func TestBasicAuthHeader_TrailingColon(t *testing.T) {
	// Basic base64("mykey:") —— 密码为空，冒号是必须的。
	got := BasicAuthHeader("mykey")
	const want = "Basic bXlrZXk6"
	if got != want {
		t.Fatalf("basic auth header mismatch: got=%q want=%q", got, want)
	}
}

func TestBasicAuth_SetsHeaderNoQuery(t *testing.T) {
	auth := NewBasicAuth(BasicCredential{APIKey: "mykey"})
	req, err := http.NewRequest(http.MethodGet, "https://api.mokahr.com/api-platform/v2/stage/getStagesList", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.ApplyAuth(context.Background(), req); err != nil {
		t.Fatalf("ApplyAuth: %v", err)
	}
	if got := req.Header.Get("Authorization"); got != "Basic bXlrZXk6" {
		t.Fatalf("Authorization header mismatch: got=%q", got)
	}
	// Basic Auth 绝不能追加任何签名查询参数。
	if req.URL.RawQuery != "" {
		t.Fatalf("BasicAuth must not add query params, got RawQuery=%q", req.URL.RawQuery)
	}
}

func TestPutQuery_EncodesParamsAndSucceeds(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))
	params := map[string][]string{
		"applicationId": {"96"},
		"stageId":       {"4"},
	}
	if err := c.PutQuery(context.Background(), "/api-platform/v1/applications/move_application_stage", params); err != nil {
		t.Fatalf("PutQuery: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Fatalf("method: got %q want PUT", gotMethod)
	}
	if gotPath != "/api-platform/v1/applications/move_application_stage" {
		t.Fatalf("path: got %q", gotPath)
	}
	// url.Values.Encode 会对 key 排序：applicationId 在 stageId 之前。
	if gotQuery != "applicationId=96&stageId=4" {
		t.Fatalf("query: got %q want applicationId=96&stageId=4", gotQuery)
	}
	if gotAuth != "Basic azo=" {
		t.Fatalf("auth: got %q", gotAuth)
	}
}

func TestPutQuery_Non2xxIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		if _, err := w.Write([]byte("forbidden")); err != nil {
			t.Errorf("写响应体失败: %v", err)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))
	err := c.PutQuery(context.Background(), "/x", nil)
	if err == nil {
		t.Fatal("expected error on 403")
	}
}

func TestGetJSON_ReturnsBodyOn2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Errorf("写响应体失败: %v", err)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))
	body, err := c.GetJSON(context.Background(), "/x")
	if err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("body mismatch: got %q", string(body))
	}
}

func TestGetJSON_Non2xxIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))
	if _, err := c.GetJSON(context.Background(), "/x"); err == nil {
		t.Fatal("expected error on 500")
	}
}

func TestNewClient_DefaultBaseURL(t *testing.T) {
	c := NewClient("", NewBasicAuth(BasicCredential{APIKey: "k"}))
	if c.baseURL != DefaultBaseURL {
		t.Fatalf("empty baseURL should fall back to %q, got %q", DefaultBaseURL, c.baseURL)
	}
}
