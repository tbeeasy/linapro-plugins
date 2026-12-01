// 本文件是员工列表接口的单测：用 httptest 假服务器覆盖单页字段映射、
// 多页翻页终止、employee_status_id 优先于文本、以及非成功 code 的报错。
// 注意：测试以 noopAuthor 跳过真实签名，因此不校验签名参数。
package hcm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// newTestClient 使用虚拟凭证构建一个指向给定测试服务器 URL 的 Client。
// batchData 的 apiCode 已预先填充。
func newTestClient(baseURL string) *Client {
	cred := HCMCredential{
		APIKey:   "testkey",
		EntCode:  "testent",
		APICodes: map[string]string{APICodeKeyBatchData: "testcode"},
	}
	// 使用空实现的 Author，使测试无需真实 RSA 密钥。
	c := NewClient(baseURL, cred)
	c.auth = &noopAuthor{}
	return c
}

// noopAuthor 在单元测试中跳过所有认证头/查询参数的注入。
type noopAuthor struct{}

func (noopAuthor) ApplyAuth(_ context.Context, _ *http.Request, _ string, _ map[string]string) error {
	return nil
}

// batchResponse 构建一个与 Moka batch/data 结构相符的最小 JSON 信封。
func batchResponse(total int, records []map[string]any) []byte {
	env := map[string]any{
		"code": 200,
		"msg":  "操作成功",
		"data": map[string]any{
			"total":    total,
			"size":     len(records),
			"pageSize": 200,
			"pageNum":  1,
			"list":     records,
		},
	}
	b, _ := json.Marshal(env)
	return b
}

func TestListEmployees_SinglePage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 字段与 Moka batch/data 实际响应一致（员工任职数据接口）。
		w.Write(batchResponse(1, []map[string]any{
			{
				"employee_no":        "ae000344",
				"realname":           "摩小卡",
				"department":         "IM同步测试测试测试",
				"department_id":      "30774",
				"employee_type":      "正式",
				"employee_type_id":   1,
				"employee_status":    "在职",
				"employee_status_id": 1,
				"on_boarding_date":   "2011-03-30",
				"end_probation_date": "2022-11-01",
				"leave_date":         "",
			},
		}))
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	list, total, err := c.ListEmployees(context.Background(), EmployeeQuery{PageNum: 1, PageSize: 200})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if total != 1 {
		t.Fatalf("total: got %d want 1", total)
	}
	if len(list) != 1 {
		t.Fatalf("list len: got %d want 1", len(list))
	}
	e := list[0]
	if e.EmployeeNo != "ae000344" {
		t.Errorf("EmployeeNo: got %q want %q", e.EmployeeNo, "ae000344")
	}
	if e.Realname != "摩小卡" {
		t.Errorf("Realname: got %q want %q", e.Realname, "摩小卡")
	}
	if e.Department != "IM同步测试测试测试" {
		t.Errorf("Department: got %q want %q", e.Department, "IM同步测试测试测试")
	}
	if e.DepartmentID != "30774" {
		t.Errorf("DepartmentID: got %q want %q", e.DepartmentID, "30774")
	}
	if e.EmployeeType != "正式" {
		t.Errorf("EmployeeType: got %q want %q", e.EmployeeType, "正式")
	}
	if e.EmployeeTypeID != 1 {
		t.Errorf("EmployeeTypeID: got %d want 1", e.EmployeeTypeID)
	}
	if e.EmployeeStatus != "在职" {
		t.Errorf("EmployeeStatus: got %q want %q", e.EmployeeStatus, "在职")
	}
	if e.EmployeeStatusID != 1 {
		t.Errorf("EmployeeStatusID: got %d want 1", e.EmployeeStatusID)
	}
	if e.Status != 1 {
		t.Errorf("Status: got %d want 1", e.Status)
	}
	if e.OnBoardingDate != "2011-03-30" {
		t.Errorf("OnBoardingDate: got %q want %q", e.OnBoardingDate, "2011-03-30")
	}
	if e.EndProbationDate != "2022-11-01" {
		t.Errorf("EndProbationDate: got %q want %q", e.EndProbationDate, "2022-11-01")
	}
	if e.LeaveDate != "" {
		t.Errorf("LeaveDate: got %q want empty (active employee)", e.LeaveDate)
	}
}

func TestListAllEmployees_MultiPageTermination(t *testing.T) {
	// 总数为 3，pageSize 为 200 —— 服务器第 1 页返回 2 条、第 2 页返回 1 条。
	page := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		page++
		var records []map[string]any
		switch page {
		case 1:
			records = []map[string]any{
				{"employee_no": "E001", "realname": "Alice", "department_id": "1", "employee_status_id": 1},
				{"employee_no": "E002", "realname": "Bob", "department_id": "1", "employee_status_id": 1},
			}
		case 2:
			records = []map[string]any{
				{"employee_no": "E003", "realname": "Carol", "department_id": "2", "employee_status_id": 0, "employee_status": "离职"},
			}
		default:
			// 不应到达此处。
			t.Errorf("unexpected page request: %d", page)
			records = nil
		}
		w.Write(batchResponse(3, records))
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	all, err := c.ListAllEmployees(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 employees, got %d", len(all))
	}
	if page != 2 {
		t.Errorf("expected exactly 2 page requests, got %d", page)
	}
}

func TestEmployeeStatus_IDPriorityOverText(t *testing.T) {
	cases := []struct {
		name           string
		statusID       int
		statusText     string
		expectedStatus int
	}{
		// id=1 → 在职，即使文本为 离职（id 优先）
		{"id=1 text=离职 → active", 1, "离职", 1},
		// id=0（缺失）→ 回退到文本 "在职" → 在职
		{"id=0 text=在职 → active", 0, "在职", 1},
		// id=2（非 1）→ 离职，忽略文本
		{"id=2 text=在职 → inactive", 2, "在职", 0},
		// id=0 文本=离职 → 离职
		{"id=0 text=离职 → inactive", 0, "离职", 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write(batchResponse(1, []map[string]any{
					{
						"employee_no":        "X001",
						"realname":           "Test",
						"department_id":      "1",
						"employee_status_id": tc.statusID,
						"employee_status":    tc.statusText,
					},
				}))
			}))
			defer srv.Close()

			c := newTestClient(srv.URL)
			list, _, err := c.ListEmployees(context.Background(), EmployeeQuery{PageNum: 1, PageSize: 1})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(list) == 0 {
				t.Fatal("expected 1 employee")
			}
			if list[0].Status != tc.expectedStatus {
				t.Errorf("Status: got %d want %d", list[0].Status, tc.expectedStatus)
			}
		})
	}
}

func TestListEmployees_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":400,"msg":"invalid apiCode","data":null}`))
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	_, _, err := c.ListEmployees(context.Background(), EmployeeQuery{PageNum: 1, PageSize: 200})
	if err == nil {
		t.Fatal("expected error for non-200 API code, got nil")
	}
}

// TestListEmployees_EmployeeNoFilter 验证按工号过滤时请求体确实带上
// employeeNoList，且返回结果能正确解析。
func TestListEmployees_EmployeeNoFilter(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("解析请求体失败: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(batchResponse(1, []map[string]any{
			{
				"employee_no":        "GZ000015",
				"realname":           "吴泽铖",
				"department":         "广州星嘉/PM中台/PM中台/PM部/工作一室",
				"department_id":      "1047580",
				"employee_type":      "正式",
				"employee_type_id":   1,
				"employee_status":    "在职",
				"employee_status_id": 1,
			},
		}))
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	list, total, err := c.ListEmployees(context.Background(), EmployeeQuery{
		PageNum:     1,
		PageSize:    10,
		EmployeeNos: []string{"GZ000015"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 请求体必须带上过滤字段，并与入参一致。
	noList, ok := gotBody["employeeNoList"]
	if !ok {
		t.Fatalf("请求体缺少 employeeNoList 字段: %v", gotBody)
	}
	if !reflect.DeepEqual(noList, []any{"GZ000015"}) {
		t.Errorf("employeeNoList: got %v want [GZ000015]", noList)
	}
	if gotBody["pageNum"] != float64(1) || gotBody["pageSize"] != float64(10) {
		t.Errorf("分页参数: got pageNum=%v pageSize=%v want 1/10", gotBody["pageNum"], gotBody["pageSize"])
	}

	// 返回结果只含该工号的人。
	if total != 1 {
		t.Errorf("total: got %d want 1", total)
	}
	if len(list) != 1 {
		t.Fatalf("list len: got %d want 1", len(list))
	}
	if list[0].EmployeeNo != "GZ000015" {
		t.Errorf("EmployeeNo: got %q want %q", list[0].EmployeeNo, "GZ000015")
	}
	if list[0].Department != "广州星嘉/PM中台/PM中台/PM部/工作一室" {
		t.Errorf("Department: got %q want %q", list[0].Department, "广州星嘉/PM中台/PM中台/PM部/工作一室")
	}
}

// TestListEmployees_EmptyFilterOmitsEmployeeNoList 验证 EmployeeNos 为空时
// 请求体完全不含 employeeNoList，防止空切片被序列化为 employeeNoList:[] 而改变接口语义。
func TestListEmployees_EmptyFilterOmitsEmployeeNoList(t *testing.T) {
	var (
		gotBody map[string]any
		rawBody string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("读取请求体失败: %v", err)
		}
		rawBody = string(b)
		if err := json.Unmarshal(b, &gotBody); err != nil {
			t.Errorf("解析请求体失败: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(batchResponse(0, nil))
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	if _, _, err := c.ListEmployees(context.Background(), EmployeeQuery{PageNum: 1, PageSize: 200}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, ok := gotBody["employeeNoList"]; ok {
		t.Errorf("EmployeeNos 为空时请求体不应包含 employeeNoList: %s", rawBody)
	}
	if strings.Contains(rawBody, "employeeNoList") {
		t.Errorf("请求体原始文本不应出现 employeeNoList: %s", rawBody)
	}
}
