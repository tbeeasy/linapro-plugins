// 本文件测试 report.go 的招聘报表查询接口，覆盖文档冲突的两种成功码，使用 httptest 替身。

package moka

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

// TestGetReportData_AcceptsBothSuccessCodes 验证 200 与 1000000 两种成功码都被视为成功。
func TestGetReportData_AcceptsBothSuccessCodes(t *testing.T) {
	for _, code := range []int{200, 1000000} {
		resp := `{"code":` + strconv.Itoa(code) + `,"msg":"成功","data":{"headers":[{"dataIndex":"c_1","title":"性别","type":"HEADER"}],"rows":[{"c_1":"男性"}],"size":1}}`
		c := newTestServer(t, http.StatusOK, resp, nil)
		rd, err := c.GetReportData(context.Background(), 12318)
		if err != nil {
			t.Fatalf("code=%d: %v", code, err)
		}
		if rd.Size != 1 || len(rd.Headers) != 1 || rd.Headers[0].Title != "性别" {
			t.Fatalf("code=%d: report data mismatch: %+v", code, rd)
		}
	}
}
