// report_sync_test.go 验证需求3「人才台账报表回写」两路合并后的关键行为：
//   - fetchReportApplications 两次拉取的查询参数（阶段 × 归档 × 回溯窗口、不带结束时间）、回溯窗口取自配置与去重；
//   - buildReportBasicRows 基础字段装配（学历中文原值、联系方式拼接、岗位级别多值、从业年限 0）；
//   - collectFirstAcceptTimes 取最早 accept 的 handleTime、按北京时间解析、非 accept/解析失败跳过、分批与降级；
//   - planReportSync 名单边界（接口有报表无、报表独有只记日志）、通过日期只补空、招聘HR 人员列、
//     评分持续更新、多报表后者覆盖、数字等价冻结、无报表 ID 仍写基础字段；
//   - mapReportColumns 按 report_field_mapping 桥接 Moka 源列标题与飞书目标列；
//   - RunReportSync 在人才台账报表未配置时跳过、在名单拉取失败时返回 error。
//
// 测试自包含且顺序无关：每个测试自行构造 Moka HTTP 替身、配置与现有行，不依赖共享状态或真实网络。
// 飞书共享库客户端不支持替换服务地址，故飞书侧以内存现有行（existingRow）替身驱动规划器，
// 覆盖 ListFields/ListRecordsByID 之后、BatchCreate/BatchUpdate 之前的全部逻辑。
package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"

	larkbitablesdk "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"

	mokabackend "linapro-moka-recruit/moka"
)

const (
	// reportDataPath 与 moka-recruit 客户端约定的 getReportData 路径一致。
	reportDataPath = "/api-platform/v1/getReportData"
	// ehrApplicationsPath 与 moka-recruit 客户端约定的 ehrApplications 路径一致。
	ehrApplicationsPath = "/api-platform/v2/data/ehrApplications"
	// handleResultPath 与 moka-recruit 客户端约定的 get_handle_Result 路径一致。
	handleResultPath = "/api-platform/candidate/v1/get_handle_Result"

	// 测试用阶段 ID，与插件默认值一致。
	testDeptStageID      int64 = 105020
	testInterviewStageID int64 = 105021
)

// writeBody 向替身响应写入 body，写失败时标记测试失败（不丢弃 error）。
func writeBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("写替身响应失败: %v", err)
	}
}

// readBody 读取替身请求体，读失败时标记测试失败。
func readBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("读替身请求体失败: %v", err)
	}
	return body
}

// newMokaDouble 按路径分派的 Moka HTTP 替身，未注册路径判为测试失败。
func newMokaDouble(t *testing.T, handlers map[string]http.HandlerFunc) *mokabackend.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := handlers[r.URL.Path]
		if !ok {
			t.Errorf("unexpected moka path: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return mokabackend.NewClient(srv.URL, mokabackend.NewBasicAuth(mokabackend.BasicCredential{APIKey: "k"}))
}

// reportFieldMappingFixture 返回评分侧列映射（与插件默认一致，不含「候选人 → 姓名」）。
func reportFieldMappingFixture() map[string]string {
	return map[string]string{
		config.ReportSourceApplicationTitle: "applicationId",
		"最终总分":                              "人才画像评分",
		"匹配度等级-初":                           "匹配度等级",
		"匹配度等级-中":                           "匹配度等级",
	}
}

// reportAPIFieldMappingFixture 返回基础字段列映射（与插件默认、design D9 一致）。
func reportAPIFieldMappingFixture() map[string]string {
	return map[string]string{
		config.ReportFieldKeyName:           "姓名",
		config.ReportFieldKeyJobTitle:       "岗位名称",
		config.ReportFieldKeyAcademicDegree: "学历",
		config.ReportFieldKeyExperience:     "从业年限",
		config.ReportFieldKeyContact:        "联系方式",
		config.ReportFieldKeySource:         "简历来源",
		config.ReportFieldKeyRecruitHR:      "招聘HR",
		config.ReportFieldKeyPassDate:       "通过日期",
	}
}

// reportSyncConfig 构造规划器测试用配置，回溯窗口取默认 7 天 / 2 天。
func reportSyncConfig(reportIDs ...int64) *config.Config {
	return &config.Config{
		DeptScreeningStageID:     testDeptStageID,
		InterviewStageID:         testInterviewStageID,
		RecruitReportIDs:         reportIDs,
		ReportFieldMapping:       reportFieldMappingFixture(),
		ReportAPIFieldMapping:    reportAPIFieldMappingFixture(),
		ReportUnarchivedLookback: 7 * 24 * time.Hour,
		ReportArchivedLookback:   2 * 24 * time.Hour,
	}
}

// reportColumnsFixture 返回测试用的人才台账报表列映射：Moka 报表源列标题与飞书目标列名故意不同。
func reportColumnsFixture() reportColumns {
	return resolveReportColumns(reportFieldMappingFixture())
}

// scoreReportResponse 构造一个成功报表响应：headers 使用 Moka 侧列标题（申请/最终总分/匹配度等级-初），
// 每行为 {app, score, match}。
func scoreReportResponse(t *testing.T, rows ...[3]string) string {
	t.Helper()
	headers := []map[string]string{
		{"dataIndex": "app", "title": "申请", "type": "text"},
		{"dataIndex": "score", "title": "最终总分", "type": "number"},
		{"dataIndex": "match", "title": "匹配度等级-初", "type": "text"},
	}
	data := make([]map[string]string, 0, len(rows))
	for _, r := range rows {
		data = append(data, map[string]string{"app": r[0], "score": r[1], "match": r[2]})
	}
	b, err := json.Marshal(map[string]any{"code": 200, "msg": "success", "data": map[string]any{"headers": headers, "rows": data}})
	if err != nil {
		t.Fatalf("序列化报表替身响应失败: %v", err)
	}
	return string(b)
}

// handleResultResponse 构造 get_handle_Result 成功响应（code=0）。每条为 {applicationId, handleResult, handleTime}。
func handleResultResponse(items ...[3]string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf(`{"applicationId":%s,"handleResult":%q,"handleTime":%q,"stageId":105020}`, it[0], it[1], it[2]))
	}
	return `{"code":0,"msg":"成功","data":[` + strings.Join(parts, ",") + `]}`
}

// testApp 构造一个基础字段齐全的申请：后端开发 / P5 / 本科 / 3 年 / 仅电话 / Boss直聘。
func testApp(id int64, name string) mokabackend.EhrApplication {
	return mokabackend.EhrApplication{
		BasicInfo: mokabackend.ApplicationBasicInfo{
			ApplicationID:  id,
			Name:           name,
			Phone:          "13800000000",
			Experience:     3,
			AcademicDegree: "本科",
			SourceName:     "Boss直聘",
		},
		JobInfo: mokabackend.JobInfo{Title: "后端开发", JobRanksInfo: []mokabackend.JobRank{{Name: "P5"}}},
	}
}

// testExistingFields 返回与 testApp 基础字段完全一致的现有行文本投影，用于构造冻结场景。
func testExistingFields(id int64, name string) lark.Row {
	return lark.Row{
		"applicationId": strconv.FormatInt(id, 10),
		"姓名":            name,
		"岗位名称":          "后端开发",
		"岗位级别":          "P5",
		"学历":            "本科",
		"从业年限":          "3",
		"联系方式":          "13800000000",
		"简历来源":          "Boss直聘",
	}
}

// beijingMillis 返回北京时间给定时刻的毫秒值，供断言 handleTime 解析结果。
func beijingMillis(t *testing.T, s string) int64 {
	t.Helper()
	tm, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.FixedZone("UTC+8", 8*3600))
	if err != nil {
		t.Fatalf("解析期望时间 %q 失败: %v", s, err)
	}
	return tm.UnixMilli()
}

// TestFetchReportApplications_TwoQueriesAndDedup 验证 design D2 的两次拉取：
// 面试阶段未归档回溯 7 天、面试阶段已归档回溯 2 天（已不再拉取用人部门筛选阶段）；只带
// applicationAppliedAtStartTime 不带结束时间；两次结果按 applicationId 去重，
// applicationId 为 0 的条目被跳过。
func TestFetchReportApplications_TwoQueriesAndDedup(t *testing.T) {
	type ehrReq struct {
		StageIDs []int64 `json:"stageIds"`
		Archived *bool   `json:"archived"`
		Start    string  `json:"applicationAppliedAtStartTime"`
	}
	var (
		mu       sync.Mutex
		requests []ehrReq
		rawKeys  []map[string]json.RawMessage
	)
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		ehrApplicationsPath: func(w http.ResponseWriter, r *http.Request) {
			body := readBody(t, r)
			var req ehrReq
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("解析 ehrApplications 请求体失败: %v", err)
			}
			if err := json.Unmarshal(body, &raw); err != nil {
				t.Errorf("解析 ehrApplications 请求体失败: %v", err)
			}
			mu.Lock()
			requests = append(requests, req)
			rawKeys = append(rawKeys, raw)
			mu.Unlock()
			// 未归档返回 201（重复一次，验证去重）与缺失 applicationId 的 0；已归档返回 203。
			if req.Archived != nil && !*req.Archived {
				writeBody(t, w, `{"code":200,"data":[{"basicInfo":{"applicationId":201,"name":"甲"}},{"basicInfo":{"applicationId":0,"name":"无ID"}}]}`)
				return
			}
			writeBody(t, w, `{"code":200,"data":[{"basicInfo":{"applicationId":201,"name":"甲"}},{"basicInfo":{"applicationId":202,"name":"乙"}},{"basicInfo":{"applicationId":203,"name":"丙"}}]}`)
		},
	})
	now := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)

	apps, err := fetchReportApplications(context.Background(), reportSyncConfig(), mokaClient, now)
	if err != nil {
		t.Fatalf("fetchReportApplications 不应报错: %v", err)
	}

	if len(requests) != 2 {
		t.Fatalf("应发起 2 次 EhrApplications 调用, got %d", len(requests))
	}
	start7 := strconv.FormatInt(now.Add(-7*24*time.Hour).UnixMilli(), 10)
	start2 := strconv.FormatInt(now.Add(-2*24*time.Hour).UnixMilli(), 10)
	want := []struct {
		stage    int64
		archived bool
		start    string
	}{
		{testInterviewStageID, false, start7},
		{testInterviewStageID, true, start2},
	}
	for i, w := range want {
		got := requests[i]
		if len(got.StageIDs) != 1 || got.StageIDs[0] != w.stage {
			t.Fatalf("第 %d 次 stageIds: got=%v want=[%d]", i+1, got.StageIDs, w.stage)
		}
		if got.StageIDs[0] == testDeptStageID {
			t.Fatalf("第 %d 次不应再拉取用人部门筛选阶段", i+1)
		}
		if got.Archived == nil || *got.Archived != w.archived {
			t.Fatalf("第 %d 次 archived: got=%v want=%t", i+1, got.Archived, w.archived)
		}
		if got.Start != w.start {
			t.Fatalf("第 %d 次 applicationAppliedAtStartTime: got=%q want=%q", i+1, got.Start, w.start)
		}
		for _, forbidden := range []string{"applicationAppliedAtEndTime", "updateAtStartTime", "updateAtEndTime"} {
			if _, ok := rawKeys[i][forbidden]; ok {
				t.Fatalf("第 %d 次请求不应携带 %s: %v", i+1, forbidden, rawKeys[i])
			}
		}
	}

	gotIDs := make([]int64, 0, len(apps))
	for _, app := range apps {
		gotIDs = append(gotIDs, app.BasicInfo.ApplicationID)
	}
	if fmt.Sprint(gotIDs) != fmt.Sprint([]int64{201, 202, 203}) {
		t.Fatalf("名单应按 applicationId 去重并跳过 0: got=%v want=[201 202 203]", gotIDs)
	}
}

// TestFetchReportApplications_CustomLookback 验证回溯窗口取自配置而非固定常量：
// 运营临时把两个窗口调到 31 天补历史数据时，两次调用的起始时间都按 31 天计算。
func TestFetchReportApplications_CustomLookback(t *testing.T) {
	var (
		mu     sync.Mutex
		starts []string
	)
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		ehrApplicationsPath: func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Start string `json:"applicationAppliedAtStartTime"`
			}
			if err := json.Unmarshal(readBody(t, r), &req); err != nil {
				t.Errorf("解析 ehrApplications 请求体失败: %v", err)
			}
			mu.Lock()
			starts = append(starts, req.Start)
			mu.Unlock()
			writeBody(t, w, `{"code":200,"data":[]}`)
		},
	})
	cfg := reportSyncConfig()
	cfg.ReportUnarchivedLookback = 31 * 24 * time.Hour
	cfg.ReportArchivedLookback = 31 * 24 * time.Hour
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if _, err := fetchReportApplications(context.Background(), cfg, mokaClient, now); err != nil {
		t.Fatalf("fetchReportApplications 不应报错: %v", err)
	}

	want := strconv.FormatInt(now.Add(-31*24*time.Hour).UnixMilli(), 10)
	if len(starts) != 2 || starts[0] != want || starts[1] != want {
		t.Fatalf("两次调用起始时间都应为 31 天前: got=%v want=%s", starts, want)
	}
}

// TestFetchReportApplications_ErrorReturns 验证任一次拉取失败即返回 error，不以不完整名单继续。
func TestFetchReportApplications_ErrorReturns(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		ehrApplicationsPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})
	if _, err := fetchReportApplications(context.Background(), reportSyncConfig(), mokaClient, time.Now()); err == nil {
		t.Fatalf("EhrApplications 失败时应返回 error")
	}
}

// TestBuildReportBasicRows_Fields 验证基础字段装配：学历中文原值、联系方式按「电话 / 邮箱」拼接
// （任一侧为空取另一侧）、从业年限 0 仍写 "0"、空文本字段不写入、唯一键列恒定写入；
// 岗位级别按业务要求不同步，即使接口返回了 jobRanksInfo 也不写入。
func TestBuildReportBasicRows_Fields(t *testing.T) {
	apps := []mokabackend.EhrApplication{
		{
			BasicInfo: mokabackend.ApplicationBasicInfo{ApplicationID: 1, Name: "张三", Phone: "138", Email: "a@x.com", AcademicDegree: "硕士", SourceName: "内推"},
			JobInfo: mokabackend.JobInfo{Title: "算法", JobRanksInfo: []mokabackend.JobRank{
				{Name: "初级"}, {Name: "高级"}, {Name: "初级"}, {Name: " "},
			}},
		},
		{BasicInfo: mokabackend.ApplicationBasicInfo{ApplicationID: 2, Name: "李四", Email: "b@x.com"}},
		{BasicInfo: mokabackend.ApplicationBasicInfo{ApplicationID: 3, Name: "王五", Phone: "139"}},
	}

	rows := buildReportBasicRows(apps, resolveReportAPIColumns(reportAPIFieldMappingFixture()), "applicationId")

	if len(rows) != 3 {
		t.Fatalf("期望 3 行, got %d", len(rows))
	}
	first := rows[0].fields
	wantFirst := map[string]string{
		"applicationId": "1", "姓名": "张三", "岗位名称": "算法",
		"学历": "硕士", "从业年限": "0", "联系方式": "138 / a@x.com", "简历来源": "内推",
	}
	for col, want := range wantFirst {
		if got := asString(first[col]); got != want {
			t.Fatalf("申请 1 列 %q: got=%q want=%q", col, got, want)
		}
	}
	if _, ok := first["岗位级别"]; ok {
		t.Fatalf("岗位级别不应再写入, got=%v", first["岗位级别"])
	}
	if rows[0].key != "1" {
		t.Fatalf("唯一键: got=%q want=1", rows[0].key)
	}
	if got := asString(rows[1].fields["联系方式"]); got != "b@x.com" {
		t.Fatalf("仅邮箱时联系方式: got=%q want=b@x.com", got)
	}
	if got := asString(rows[2].fields["联系方式"]); got != "139" {
		t.Fatalf("仅电话时联系方式: got=%q want=139", got)
	}
	// 申请 2 无岗位信息、学历、来源：空文本列不写入，从业年限 0 照写。
	for _, col := range []string{"岗位名称", "学历", "简历来源"} {
		if _, ok := rows[1].fields[col]; ok {
			t.Fatalf("申请 2 空值列 %q 不应写入: %v", col, rows[1].fields)
		}
	}
	if got := asString(rows[1].fields["从业年限"]); got != "0" {
		t.Fatalf("从业年限 0 应写入 \"0\": got=%q", got)
	}
}

// TestReportSourceName 验证「简历来源」的 Boss直聘细分：sourceName 为「Boss直聘」时
// sourceType=1 追加「-搜」、=2 追加「-投」、=3 与缺失保持原值；其它渠道不受 sourceType 影响。
func TestReportSourceName(t *testing.T) {
	cases := []struct {
		name       string
		sourceName string
		sourceType string
		want       string
	}{
		{"Boss直聘 主动搜索", "Boss直聘", mokabackend.SourceTypeSearch, "Boss直聘-搜"},
		{"Boss直聘 主动投递", "Boss直聘", mokabackend.SourceTypeApply, "Boss直聘-投"},
		{"Boss直聘 人才推荐不改", "Boss直聘", mokabackend.SourceTypeReferral, "Boss直聘"},
		{"Boss直聘 sourceType 缺失", "Boss直聘", "", "Boss直聘"},
		{"Boss直聘 sourceType 未知值", "Boss直聘", "9", "Boss直聘"},
		{"其它渠道不受影响", "内推", mokabackend.SourceTypeSearch, "内推"},
		{"带后缀的渠道不重复追加", "Boss直聘-猎头", mokabackend.SourceTypeSearch, "Boss直聘-猎头"},
		{"空来源保持空", "", mokabackend.SourceTypeSearch, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var info mokabackend.ApplicationBasicInfo
			raw := fmt.Sprintf(`{"sourceName":%q,"sourceType":%q}`, c.sourceName, c.sourceType)
			if err := json.Unmarshal([]byte(raw), &info); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got := reportSourceName(info); got != c.want {
				t.Fatalf("reportSourceName: got=%q want=%q", got, c.want)
			}
		})
	}
}

// TestBuildReportBasicRows_SourceType 验证细分后的简历来源经 buildReportBasicRows 落到
// 「简历来源」列，且 sourceType 缺失时列值仍为原始「Boss直聘」。
func TestBuildReportBasicRows_SourceType(t *testing.T) {
	var search, apply, plain mokabackend.EhrApplication
	_ = json.Unmarshal([]byte(`{"basicInfo":{"applicationId":11,"sourceName":"Boss直聘","sourceType":1}}`), &search)
	_ = json.Unmarshal([]byte(`{"basicInfo":{"applicationId":12,"sourceName":"Boss直聘","sourceType":2}}`), &apply)
	_ = json.Unmarshal([]byte(`{"basicInfo":{"applicationId":13,"sourceName":"Boss直聘","sourceType":3}}`), &plain)

	rows := buildReportBasicRows(
		[]mokabackend.EhrApplication{search, apply, plain},
		resolveReportAPIColumns(reportAPIFieldMappingFixture()),
		"applicationId",
	)
	want := map[string]string{"11": "Boss直聘-搜", "12": "Boss直聘-投", "13": "Boss直聘"}
	for _, row := range rows {
		if got := asString(row.fields["简历来源"]); got != want[row.key] {
			t.Fatalf("申请 %s 简历来源: got=%q want=%q", row.key, got, want[row.key])
		}
	}
}

// TestCollectFirstAcceptTimes_EarliestAccept 验证通过日期取值：
//   - 同一申请多条 accept 取 handleTime 最早的一条，按北京时间解析为毫秒；
//   - reject / noReply 不取；handleTime 为空或格式不符的 accept 跳过该条；
//   - 请求体同时携带 applicationIdList 与 stageIdList（两个阶段）。
func TestCollectFirstAcceptTimes_EarliestAccept(t *testing.T) {
	var gotBody []byte
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, r *http.Request) {
			gotBody = readBody(t, r)
			writeBody(t, w, handleResultResponse(
				[3]string{"101", "accept", "2026-09-25 10:00:00"},
				[3]string{"101", "accept", "2026-09-20 21:51:43"},
				[3]string{"102", "reject", "2026-09-20 08:00:00"},
				[3]string{"103", "noReply", "2026-09-20 08:00:00"},
				[3]string{"104", "accept", "2026/09/20"},
				[3]string{"105", "accept", ""},
			))
		},
	})

	got := collectFirstAcceptTimes(context.Background(), mokaClient, []int64{101, 102, 103, 104, 105}, []int64{testDeptStageID, testInterviewStageID})

	if len(got) != 1 {
		t.Fatalf("仅 101 有可解析的 accept, 期望 1 条, got %d (%v)", len(got), got)
	}
	if want := beijingMillis(t, "2026-09-20 21:51:43"); got["101"] != want {
		t.Fatalf("101 应取最早 accept 的北京时间毫秒: got=%d want=%d", got["101"], want)
	}
	var req struct {
		ApplicationIDList []int64 `json:"applicationIdList"`
		StageIDList       []int64 `json:"stageIdList"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("解析 get_handle_Result 请求体失败: %v", err)
	}
	if len(req.ApplicationIDList) != 5 {
		t.Fatalf("applicationIdList: got=%v", req.ApplicationIDList)
	}
	if fmt.Sprint(req.StageIDList) != fmt.Sprint([]int64{testDeptStageID, testInterviewStageID}) {
		t.Fatalf("stageIdList 应为两个阶段: got=%v", req.StageIDList)
	}
}

// TestCollectFirstAcceptTimes_BatchesOf50 验证按 50 个一批分批调用：120 个申请发起 3 次请求。
func TestCollectFirstAcceptTimes_BatchesOf50(t *testing.T) {
	var (
		mu    sync.Mutex
		sizes []int
	)
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ApplicationIDList []int64 `json:"applicationIdList"`
			}
			if err := json.Unmarshal(readBody(t, r), &req); err != nil {
				t.Errorf("解析请求体失败: %v", err)
			}
			mu.Lock()
			sizes = append(sizes, len(req.ApplicationIDList))
			mu.Unlock()
			writeBody(t, w, handleResultResponse())
		},
	})
	ids := make([]int64, 120)
	for i := range ids {
		ids[i] = int64(i + 1)
	}

	collectFirstAcceptTimes(context.Background(), mokaClient, ids, []int64{testDeptStageID})

	if fmt.Sprint(sizes) != fmt.Sprint([]int{50, 50, 20}) {
		t.Fatalf("分批大小: got=%v want=[50 50 20]", sizes)
	}
}

// TestCollectFirstAcceptTimes_ErrorDegrades 验证 get_handle_Result 失败时返回 nil（本轮跳过通过日期列）。
func TestCollectFirstAcceptTimes_ErrorDegrades(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})
	if got := collectFirstAcceptTimes(context.Background(), mokaClient, []int64{101}, nil); got != nil {
		t.Fatalf("失败应降级返回 nil, got %v", got)
	}
}

// TestPlanReportSync_ListBoundaries 验证名单边界：
//   - 接口有、报表无（301）→ 新建，含基础字段、无评分列；
//   - 接口有、报表有（302）→ 新建，基础字段 + 评分列合并为同一行；
//   - 报表独有（399）→ 不产生新建或更新，计入报表独有数。
func TestPlanReportSync_ListBoundaries(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t, [3]string{"302", "88", "A"}, [3]string{"399", "70", "C"}))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})
	apps := []mokabackend.EhrApplication{testApp(301, "甲"), testApp(302, "乙")}

	res, stats := planReportSync(context.Background(), reportSyncConfig(1001), mokaClient, apps, map[string]existingRow{}, map[string]int{}, nil, nil)

	if stats.listed != 2 || stats.reportHit != 1 || stats.reportOnly != 1 {
		t.Fatalf("统计: got=%+v want={listed:2 reportHit:1 reportOnly:1}", stats)
	}
	if len(res.updates) != 0 || len(res.creates) != 2 {
		t.Fatalf("期望 2 条新建 0 条更新, got creates=%d updates=%d", len(res.creates), len(res.updates))
	}
	byApp := map[string]lark.WriteRow{}
	for _, c := range res.creates {
		byApp[asString(c.Fields["applicationId"])] = c.Fields
	}
	if _, ok := byApp["399"]; ok {
		t.Fatalf("报表独有的 399 不应被新建: %v", byApp)
	}
	only := byApp["301"]
	if asString(only["姓名"]) != "甲" || asString(only["岗位名称"]) != "后端开发" {
		t.Fatalf("301 应写基础字段: %v", only)
	}
	if _, ok := only["人才画像评分"]; ok {
		t.Fatalf("301 不在报表中, 评分列应留空: %v", only)
	}
	both := byApp["302"]
	if asString(both["姓名"]) != "乙" || asString(both["人才画像评分"]) != "88" || asString(both["匹配度等级"]) != "A" {
		t.Fatalf("302 应合并基础字段与评分列: %v", both)
	}
}

// TestPlanReportSync_ReportOnlyUpdatesExistingRow 验证「报表有、名单没有」的细分语义：
//   - 表内已有该 applicationId（451）→ 产出仅含评分列的更新，不刷新基础字段、不新建；
//   - 表内也没有（452）→ 丢弃并计入 reportOnly，不新建。
func TestPlanReportSync_ReportOnlyUpdatesExistingRow(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t, [3]string{"451", "77", "B"}, [3]string{"452", "66", "D"}))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})
	// 451 是上一轮写入的旧行（含旧姓名等基础字段），本轮已掉出 7 天 / 2 天名单。
	old := lark.Row{
		"applicationId": "451",
		"姓名":            "旧姓名",
		"岗位名称":          "旧岗位",
		"人才画像评分":        "60",
		"匹配度等级":         "A",
	}
	existingRows := map[string]existingRow{"451": {recordID: "rec451", fields: old}}
	apps := []mokabackend.EhrApplication{testApp(450, "甲")}

	res, stats := planReportSync(context.Background(), reportSyncConfig(1001), mokaClient, apps, existingRows, map[string]int{}, nil, nil)

	if stats.listed != 1 || stats.reportHit != 1 || stats.scoreOnly != 1 || stats.reportOnly != 1 {
		t.Fatalf("统计: got=%+v want={listed:1 reportHit:1 scoreOnly:1 reportOnly:1}", stats)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields["applicationId"]) != "450" {
		t.Fatalf("只应为名单内的 450 新建, got %v", res.creates)
	}
	if len(res.updates) != 1 || res.updates[0].RecordID != "rec451" {
		t.Fatalf("应为表内已有的 451 产出更新, got %v", res.updates)
	}
	upd := res.updates[0].Fields
	if asString(upd["人才画像评分"]) != "77" || asString(upd["匹配度等级"]) != "B" {
		t.Fatalf("451 应更新评分列, got %v", upd)
	}
	for _, baseCol := range []string{"姓名", "岗位名称"} {
		if _, ok := upd[baseCol]; ok {
			t.Fatalf("451 不在名单内, 不应刷新基础字段 %q, got %v", baseCol, upd)
		}
	}
	if asString(res.creates[0].Fields["人才画像评分"]) != "" {
		t.Fatalf("450 不在报表中, 新建行不应带评分: %v", res.creates[0].Fields)
	}
}

// TestPlanReportSync_PassDateOnlyFillsEmpty 验证通过日期只补空：
//   - 现有行该列已有值（401）→ 不出现在更新中，其余列相等时冻结；
//   - 现有行该列为空（402）→ 更新只含通过日期毫秒；
//   - 新建行（403）→ 写入通过日期毫秒。
func TestPlanReportSync_PassDateOnlyFillsEmpty(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				[3]string{"401", "accept", "2026-09-25 10:00:00"},
				[3]string{"402", "accept", "2026-09-21 09:30:00"},
				[3]string{"403", "accept", "2026-09-22 18:00:00"},
			))
		},
	})
	filled := testExistingFields(401, "甲")
	filled["通过日期"] = "1758000000000" // 已有值（与本轮 handleTime 不同）
	empty := testExistingFields(402, "乙")
	existingRows := map[string]existingRow{
		"401": {recordID: "rec401", fields: filled},
		"402": {recordID: "rec402", fields: empty},
	}
	fieldTypes := map[string]int{"通过日期": larkbitablesdk.TypeDateTime}
	apps := []mokabackend.EhrApplication{testApp(401, "甲"), testApp(402, "乙"), testApp(403, "丙")}

	res, _ := planReportSync(context.Background(), reportSyncConfig(), mokaClient, apps, existingRows, fieldTypes, nil, nil)

	if res.frozen != 1 {
		t.Fatalf("401 通过日期已有值且其余列相等, 应冻结: frozen=%d updates=%v", res.frozen, res.updates)
	}
	if len(res.updates) != 1 || res.updates[0].RecordID != "rec402" {
		t.Fatalf("应仅更新 rec402, got %v", res.updates)
	}
	wantPass := strconv.FormatInt(beijingMillis(t, "2026-09-21 09:30:00"), 10)
	if len(res.updates[0].Fields) != 1 || asString(res.updates[0].Fields["通过日期"]) != wantPass {
		t.Fatalf("rec402 更新应只含通过日期=%s, got %v", wantPass, res.updates[0].Fields)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields["通过日期"]) != strconv.FormatInt(beijingMillis(t, "2026-09-22 18:00:00"), 10) {
		t.Fatalf("新建行 403 应写入通过日期, got %v", res.creates)
	}
}

// TestPlanReportSync_PassDateErrorKeepsOtherColumns 验证 get_handle_Result 失败时只跳过通过日期列，
// 其余基础字段照常写入。
func TestPlanReportSync_PassDateErrorKeepsOtherColumns(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})

	res, _ := planReportSync(context.Background(), reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(411, "甲")}, map[string]existingRow{}, map[string]int{}, nil, nil)

	if len(res.creates) != 1 {
		t.Fatalf("期望 1 条新建, got %d", len(res.creates))
	}
	if _, ok := res.creates[0].Fields["通过日期"]; ok {
		t.Fatalf("通过日期查询失败时不应写该列: %v", res.creates[0].Fields)
	}
	if asString(res.creates[0].Fields["姓名"]) != "甲" {
		t.Fatalf("其余列应照常写入: %v", res.creates[0].Fields)
	}
}

// TestPlanReportSync_RecruitHRPersons 验证招聘HR 人员列：
//   - 工号解析命中 → 经 Persons 旁路写入 open_id，不进 Fields；
//   - 工号解析不到 / 名单中该申请无归属人工号 → 不写人员列，其余列照写；
//   - 现有行人员集合等价 → 冻结；
//   - 解析按唯一工号进行，不随行数增长。
func TestPlanReportSync_RecruitHRPersons(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})
	var resolveCalls int
	resolveHR := func(employeeNos []string) []string {
		resolveCalls++
		return fakeOwnerResolver(employeeNos)
	}
	ownerMap := map[string]string{"501": "GZ001", "502": "GZ404", "503": "GZ001"}
	existingRows := map[string]existingRow{
		"503": {recordID: "rec503", fields: testExistingFields(503, "丙"), personIDs: map[string][]string{"招聘HR": {"ou_101"}}},
	}
	apps := []mokabackend.EhrApplication{testApp(501, "甲"), testApp(502, "乙"), testApp(503, "丙"), testApp(504, "丁")}

	res, _ := planReportSync(context.Background(), reportSyncConfig(), mokaClient, apps, existingRows, map[string]int{}, ownerMap, resolveHR)

	if resolveCalls != 2 {
		t.Fatalf("应按唯一工号（GZ001/GZ404）各解析一次, got %d 次", resolveCalls)
	}
	if res.frozen != 1 || len(res.updates) != 0 {
		t.Fatalf("503 人员集合等价应冻结: frozen=%d updates=%v", res.frozen, res.updates)
	}
	byApp := map[string]lark.CreateOp{}
	for _, c := range res.creates {
		byApp[asString(c.Fields["applicationId"])] = c
	}
	if got := byApp["501"].Persons["招聘HR"]; fmt.Sprint(got) != "[ou_101]" {
		t.Fatalf("501 招聘HR 应写 [ou_101], got %v", got)
	}
	if _, ok := byApp["501"].Fields["招聘HR"]; ok {
		t.Fatalf("人员列不应进入 Fields: %v", byApp["501"].Fields)
	}
	for _, id := range []string{"502", "504"} {
		c := byApp[id]
		if len(c.Persons) != 0 {
			t.Fatalf("%s 解析不到 open_id, 不应写人员列: %v", id, c.Persons)
		}
		if asString(c.Fields["姓名"]) == "" {
			t.Fatalf("%s 其余列应照常写入: %v", id, c.Fields)
		}
	}
}

// TestPlanReportSync_ScoreKeepsUpdating 验证评分持续更新：第一轮 80→90 产出只含评分列的更新；
// 写入后第二轮 90→95 仍产出更新（不被「已写即冻结」挡住）；评分不变时冻结（幂等）。
func TestPlanReportSync_ScoreKeepsUpdating(t *testing.T) {
	// score 由测试 goroutine 改写、由替身 handler goroutine 读取，用互斥锁保护。
	var (
		mu    sync.Mutex
		score = "90"
	)
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			current := score
			mu.Unlock()
			writeBody(t, w, scoreReportResponse(t, [3]string{"601", current, "A"}))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})
	apps := []mokabackend.EhrApplication{testApp(601, "甲")}
	existingWith := func(current string) map[string]existingRow {
		fields := testExistingFields(601, "甲")
		fields["人才画像评分"] = current
		fields["匹配度等级"] = "A"
		return map[string]existingRow{"601": {recordID: "rec601", fields: fields}}
	}
	plan := func(current string) planResult {
		res, _ := planReportSync(context.Background(), reportSyncConfig(1001), mokaClient, apps, existingWith(current), map[string]int{}, nil, nil)
		return res
	}

	first := plan("80")
	if len(first.updates) != 1 || len(first.updates[0].Fields) != 1 || asString(first.updates[0].Fields["人才画像评分"]) != "90" {
		t.Fatalf("第一轮应只更新人才画像评分=90, got %v", first.updates)
	}

	mu.Lock()
	score = "95"
	mu.Unlock()
	second := plan("90")
	if len(second.updates) != 1 || asString(second.updates[0].Fields["人才画像评分"]) != "95" {
		t.Fatalf("第二轮评分变化应再次更新为 95, got %v", second.updates)
	}

	third := plan("95")
	if len(third.updates) != 0 || third.frozen != 1 {
		t.Fatalf("评分未变化应冻结, got updates=%v frozen=%d", third.updates, third.frozen)
	}
}

// TestPlanReportSync_NumberEquivalentFreezes 验证数字列按 float64 等价时冻结：
// 现有回读 "80"、报表值 "80.0"，人才画像评分列声明为 TypeNumber。
func TestPlanReportSync_NumberEquivalentFreezes(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t, [3]string{"611", "80.0", "A"}))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})
	fields := testExistingFields(611, "甲")
	fields["人才画像评分"] = "80"
	fields["匹配度等级"] = "A"
	existingRows := map[string]existingRow{"611": {recordID: "rec611", fields: fields}}

	res, _ := planReportSync(context.Background(), reportSyncConfig(1001), mokaClient, []mokabackend.EhrApplication{testApp(611, "甲")}, existingRows, map[string]int{"人才画像评分": larkbitablesdk.TypeNumber}, nil, nil)

	if len(res.creates) != 0 || len(res.updates) != 0 || res.frozen != 1 {
		t.Fatalf("数字 float64 等价应冻结, got creates=%d updates=%d frozen=%d", len(res.creates), len(res.updates), res.frozen)
	}
}

// TestPlanReportSync_MultiReportLaterWins 验证同一 applicationId 在多个报表命中时按配置顺序后者覆盖前者，
// 单个报表失败不阻断其余报表，且只产出一条新建。
func TestPlanReportSync_MultiReportLaterWins(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ReportID int64 `json:"reportId"`
			}
			if err := json.Unmarshal(readBody(t, r), &req); err != nil {
				t.Errorf("解析 getReportData 请求体失败: %v", err)
			}
			switch req.ReportID {
			case 1001:
				writeBody(t, w, scoreReportResponse(t, [3]string{"701", "80", "初级"}))
			case 1002:
				http.Error(w, "boom", http.StatusInternalServerError)
			case 1003:
				writeBody(t, w, scoreReportResponse(t, [3]string{"701", "85", "高级"}))
			}
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})

	res, stats := planReportSync(context.Background(), reportSyncConfig(1001, 1002, 1003), mokaClient, []mokabackend.EhrApplication{testApp(701, "甲")}, map[string]existingRow{}, map[string]int{}, nil, nil)

	if len(res.creates) != 1 || stats.reportHit != 1 {
		t.Fatalf("同一 applicationId 应只新建一行, got creates=%d stats=%+v", len(res.creates), stats)
	}
	if got := asString(res.creates[0].Fields["匹配度等级"]); got != "高级" {
		t.Fatalf("匹配度等级应被后出现的报表覆盖: got=%q want=高级", got)
	}
	if got := asString(res.creates[0].Fields["人才画像评分"]); got != "85" {
		t.Fatalf("人才画像评分应被后出现的报表覆盖: got=%q want=85", got)
	}
}

// TestPlanReportSync_NoReportIDsStillWritesBase 验证 recruit_report_ids 为空时跳过报表拉取，
// 基础字段仍按接口名单回写。
func TestPlanReportSync_NoReportIDsStillWritesBase(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			t.Errorf("报表 ID 为空时不应调用 getReportData")
			http.Error(w, "unexpected", http.StatusInternalServerError)
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse())
		},
	})

	res, stats := planReportSync(context.Background(), reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(801, "甲")}, map[string]existingRow{}, map[string]int{}, nil, nil)

	if len(res.creates) != 1 || asString(res.creates[0].Fields["姓名"]) != "甲" {
		t.Fatalf("应按接口名单新建基础字段行, got %v", res.creates)
	}
	if stats.reportHit != 0 || stats.reportOnly != 0 {
		t.Fatalf("未配置报表时命中/独有均为 0, got %+v", stats)
	}
}

// TestRunReportSync_SkipsWhenReportTableUnconfigured 验证人才台账报表 table id 未配置时
// 直接跳过本轮（不回退候选人决策表），不发起任何 Moka 或 Bitable 网络调用。
func TestRunReportSync_SkipsWhenReportTableUnconfigured(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	cfg := reportSyncConfig(1001)
	cfg.MokaBaseURL = srv.URL
	mokaClient := mokabackend.NewClient(cfg.MokaBaseURL, mokabackend.NewBasicAuth(mokabackend.BasicCredential{APIKey: "k"}))

	if err := RunReportSync(context.Background(), cfg, mokaClient); err != nil {
		t.Fatalf("RunReportSync 在报表表未配置时应返回 nil, got %v", err)
	}
	if hit {
		t.Fatalf("RunReportSync 在报表表未配置时不应发起网络调用")
	}
}

// TestRunReportSync_ApplicationsErrorReturns 验证名单拉取失败时返回 error，且不会进入飞书读写。
func TestRunReportSync_ApplicationsErrorReturns(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		ehrApplicationsPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})
	cfg := reportSyncConfig(1001)
	cfg.ReportBitableTableID = "tblReport"

	if err := RunReportSync(context.Background(), cfg, mokaClient); err == nil {
		t.Fatalf("EhrApplications 失败时 RunReportSync 应返回 error")
	}
}

// TestMapReportColumns_BridgesMokaTitleToLarkColumn 是 FB-12 的核心回归：报表 headers 使用
// Moka 侧列标题（申请/最终总分/匹配度等级-初），与飞书目标列名（applicationId/人才画像评分/匹配度等级）不同。
// 验证 mapReportColumns 按 report_field_mapping 的 key（Moka 标题）定位 dataIndex、以 value（飞书列名）
// 作为 colIndex 的键。
func TestMapReportColumns_BridgesMokaTitleToLarkColumn(t *testing.T) {
	headers := []mokabackend.ReportHeader{
		{DataIndex: "app", Title: "申请"},
		{DataIndex: "score", Title: "最终总分"},
		{DataIndex: "match", Title: "匹配度等级-初"},
	}

	appDataIndex, colIndex, err := mapReportColumns(context.Background(), headers, reportColumnsFixture())
	if err != nil {
		t.Fatalf("mapReportColumns 不应报错: %v", err)
	}
	if appDataIndex != "app" {
		t.Fatalf("「申请」列 dataIndex: got=%q want=app", appDataIndex)
	}
	want := map[string]string{"人才画像评分": "score", "匹配度等级": "match"}
	if len(colIndex) != len(want) {
		t.Fatalf("colIndex 应含 %d 个目标列, got %d (%v)", len(want), len(colIndex), colIndex)
	}
	for larkCol, wantDI := range want {
		if got := colIndex[larkCol]; got != wantDI {
			t.Fatalf("飞书列 %q → dataIndex: got=%q want=%q", larkCol, got, wantDI)
		}
	}
}

// TestMapReportColumns_MissingApplicationErrors 验证报表缺少固定「申请」列时返回 error（供逐表跳过）。
func TestMapReportColumns_MissingApplicationErrors(t *testing.T) {
	headers := []mokabackend.ReportHeader{{DataIndex: "score", Title: "最终总分"}}
	if _, _, err := mapReportColumns(context.Background(), headers, reportColumnsFixture()); err == nil {
		t.Fatalf("缺少「申请」列时应返回 error")
	}
}

// TestMapReportColumns_MissingSourceColumnSkipped 验证某个评分列的 Moka 源标题在报表中缺失时
// 仅跳过该列（记录 warn），其余列正常映射，不阻断整轮。
func TestMapReportColumns_MissingSourceColumnSkipped(t *testing.T) {
	headers := []mokabackend.ReportHeader{
		{DataIndex: "app", Title: "申请"},
		{DataIndex: "match", Title: "匹配度等级-初"},
	}

	_, colIndex, err := mapReportColumns(context.Background(), headers, reportColumnsFixture())
	if err != nil {
		t.Fatalf("mapReportColumns 不应报错: %v", err)
	}
	if _, ok := colIndex["人才画像评分"]; ok {
		t.Fatalf("缺失源列「最终总分」对应的飞书列「人才画像评分」不应出现在 colIndex: %v", colIndex)
	}
	if colIndex["匹配度等级"] != "match" {
		t.Fatalf("其余列应正常映射, got=%v", colIndex)
	}
}

// TestMapReportColumns_MultiSourceToSingleLarkColumn 是 FB-14 的回归：匹配度列来自三个不同
// 报表数据源（匹配度等级-初/中/高），都映射到飞书同一列「匹配度等级」。
func TestMapReportColumns_MultiSourceToSingleLarkColumn(t *testing.T) {
	cols := resolveReportColumns(map[string]string{
		config.ReportSourceApplicationTitle: "applicationId",
		"匹配度等级-初":                           "匹配度等级",
		"匹配度等级-中":                           "匹配度等级",
		"匹配度等级-高":                           "匹配度等级",
	})

	cases := []struct{ title, dataIndex string }{
		{"匹配度等级-初", "m1"},
		{"匹配度等级-中", "m2"},
		{"匹配度等级-高", "m3"},
	}
	for _, c := range cases {
		headers := []mokabackend.ReportHeader{
			{DataIndex: "app", Title: "申请"},
			{DataIndex: c.dataIndex, Title: c.title},
		}
		_, colIndex, err := mapReportColumns(context.Background(), headers, cols)
		if err != nil {
			t.Fatalf("源列 %q: mapReportColumns 不应报错: %v", c.title, err)
		}
		if got := colIndex["匹配度等级"]; got != c.dataIndex {
			t.Fatalf("源列 %q 应映射到飞书「匹配度等级」列 dataIndex=%q, got=%q (colIndex=%v)", c.title, c.dataIndex, got, colIndex)
		}
	}
}

// TestMapReportColumns_MultiSourceAllMissingSkipped 是 FB-15 的回归：匹配度三个候选源列全部
// 缺失时，「匹配度等级」目标列被跳过，其余单源列（人才画像评分）正常映射。
func TestMapReportColumns_MultiSourceAllMissingSkipped(t *testing.T) {
	cols := resolveReportColumns(map[string]string{
		config.ReportSourceApplicationTitle: "applicationId",
		"最终总分":                              "人才画像评分",
		"匹配度等级-初":                           "匹配度等级",
		"匹配度等级-中":                           "匹配度等级",
		"匹配度等级-高":                           "匹配度等级",
	})
	headers := []mokabackend.ReportHeader{
		{DataIndex: "app", Title: "申请"},
		{DataIndex: "score", Title: "最终总分"},
	}

	_, colIndex, err := mapReportColumns(context.Background(), headers, cols)
	if err != nil {
		t.Fatalf("mapReportColumns 不应报错: %v", err)
	}
	if _, ok := colIndex["匹配度等级"]; ok {
		t.Fatalf("匹配度三候选源列全缺时「匹配度等级」应被跳过, got colIndex=%v", colIndex)
	}
	if colIndex["人才画像评分"] != "score" {
		t.Fatalf("单源列「人才画像评分」应正常映射, got=%v", colIndex)
	}
}
