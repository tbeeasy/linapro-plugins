// 本文件测试 resume.go 的简历解析文本查询接口，使用 httptest 替身。

package moka

import (
	"context"
	"net/http"
	"testing"
)

// TestGetResumeContent_Success 验证请求体透传 applicationId 并解析简历 key 与纯文本。
func TestGetResumeContent_Success(t *testing.T) {
	// 来自 Moka 文档的真实示例（已裁剪）。
	const resp = `{"code":200,"msg":"success","data":{"resumeKey":"xingjia/2714f81f.pdf","resumeContent":"教育背景\n电子科技大学"}}`
	var gotPath string
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(p string, b []byte) { gotPath = p; gotBody = b })

	rc, err := c.GetResumeContent(context.Background(), 779645471)
	if err != nil {
		t.Fatalf("GetResumeContent: %v", err)
	}
	if gotPath != "/api-platform/application/resumeContent/get" {
		t.Fatalf("path: got %q", gotPath)
	}
	if string(gotBody) != `{"applicationId":779645471}` {
		t.Fatalf("request body: got %q", string(gotBody))
	}
	if rc.ResumeKey != "xingjia/2714f81f.pdf" {
		t.Fatalf("resumeKey: got %q", rc.ResumeKey)
	}
	if rc.ResumeContent == "" {
		t.Fatal("resumeContent should not be empty")
	}
}

// TestGetResumeContent_BusinessError 验证非 200 业务 code 返回 error。
func TestGetResumeContent_BusinessError(t *testing.T) {
	const resp = `{"code":400001,"msg":"application not found","data":null}`
	c := newTestServer(t, http.StatusOK, resp, nil)
	if _, err := c.GetResumeContent(context.Background(), 1); err == nil {
		t.Fatal("expected error on non-200 business code")
	}
}
