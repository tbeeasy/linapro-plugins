// report_sync_test.go 验证需求3「人才台账报表回写」按通过记录（applicationId + recommendedTime）合并后的关键行为：
//   - fetchReportApplications 两次拉取的查询参数（阶段 × 归档 × 回溯窗口、不带结束时间）、回溯窗口取自配置与去重；
//   - buildReportBasicRows 基础字段装配（学历中文原值、联系方式只写手机号、从业年限 0）与简历来源细分；
//   - collectAcceptRecords 按「申请 + 推荐时间」归并通过记录、组内取最早 handleTime、分批与失败返回 error；
//   - 推荐时间三种来源（接口毫秒、报表北京时间字符串、飞书数字列科学计数法回读）归一为同一组合键；
//   - buildReportExistingRows 组合键索引（推荐时间为空、0、「-」归为「申请 + 0」，同键取首条，脏值不进索引）；
//   - planReportSync 一人多条通过记录各占一行、无通过记录不写入、评分按组合键对应、存量行认领、
//     名单边界、通过日期只补空、招聘HR 人员列、评分持续更新、多报表后者覆盖、数字等价冻结、无报表 ID 仍写基础字段；
//   - mapReportColumns 按 report_field_mapping 桥接 Moka 源列标题与飞书目标列，缺组合键列时报错；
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

	// testHandleTime 是默认 accept 结果的处理时间（北京时间），即该条通过记录的通过时间。
	testHandleTime = "2026-09-20 21:51:43"
	// testHandleTime2 是同一天稍晚的处理时间，用于验证同一推荐时间下多次回复各占一行。
	testHandleTime2 = "2026-09-25 10:00:00"
	// testRecStr / testRecStr2 是两条推荐时间在 Moka 报表中的字符串形态（北京时间，秒级）。
	testRecStr  = "2026-09-18 10:00:00"
	testRecStr2 = "2026-09-25 09:00:00"
	// testRecCol 是人才台账报表推荐时间列的默认飞书列名。
	testRecCol = "recommendedTime"
	// testPassCol 是通过日期（组合键第三段）的默认飞书列名。
	testPassCol = "通过日期"
	// testReplyTitle 是 Moka 报表中第三段组合键的固定源列标题。
	testReplyTitle = "用人部门回复时间"
)

var (
	// testBeijing 是测试构造期望时间用的北京时区（与生产 beijingLocation 等价，独立声明避免测试依赖生产变量）。
	testBeijing = time.FixedZone("UTC+8", 8*3600)
	// testRecMs 是 testRecStr 对应的接口毫秒形态，带 123 毫秒尾数，验证组合键按秒截断后仍能与报表秒级字符串对齐。
	testRecMs = time.Date(2026, 9, 18, 10, 0, 0, 0, testBeijing).UnixMilli() + 123
	// testRecMs2 是 testRecStr2 对应的接口毫秒形态。
	testRecMs2 = time.Date(2026, 9, 25, 9, 0, 0, 0, testBeijing).UnixMilli()
	// testPassMs 是 testHandleTime 对应的毫秒值（通过日期）。
	testPassMs = time.Date(2026, 9, 20, 21, 51, 43, 0, testBeijing).UnixMilli()
	// testPassMs2 是 testHandleTime2 对应的毫秒值。
	testPassMs2 = time.Date(2026, 9, 25, 10, 0, 0, 0, testBeijing).UnixMilli()
)

// handleItem 是 get_handle_Result 替身响应中的一条处理结果。
type handleItem struct {
	app        int64  // applicationId
	result     string // handleResult
	handleTime string // handleTime（北京时间字符串）
	rec        int64  // recommendedTime（Unix 毫秒）
}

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
		config.ReportSourceApplicationTitle:     "applicationId",
		config.ReportSourceRecommendedTimeTitle: testRecCol,
		"最终总分":                                  "人才画像评分",
		"匹配度等级-初":                               "匹配度等级",
		"匹配度等级-中":                               "匹配度等级",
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
		config.ReportFieldKeyEmail:          "个人邮箱",
		config.ReportFieldKeySource:         "简历来源",
		config.ReportFieldKeyRecruitHR:      "招聘HR",
		config.ReportFieldKeyPassDate:       "通过日期",
	}
}

// reportSyncConfig 构造规划器测试用配置，已归档回溯窗口取默认 2 天。
func reportSyncConfig(reportIDs ...int64) *config.Config {
	return &config.Config{
		DeptScreeningStageID:   testDeptStageID,
		InterviewStageID:       testInterviewStageID,
		RecruitReportIDs:       reportIDs,
		ReportFieldMapping:     reportFieldMappingFixture(),
		ReportAPIFieldMapping:  reportAPIFieldMappingFixture(),
		ReportArchivedLookback: 2 * 24 * time.Hour,
	}
}

// reportColumnsFixture 返回测试用的人才台账报表列映射：Moka 报表源列标题与飞书目标列名故意不同。
func reportColumnsFixture() reportColumns {
	return resolveReportColumns(reportFieldMappingFixture())
}

// scoreReportResponse 构造一个成功报表响应：headers 使用 Moka 侧列标题（申请/推荐时间/用人部门回复时间/最终总分/匹配度等级-初），
// 每行为 {app, 推荐时间字符串, 用人部门回复时间字符串, score, match}。
func scoreReportResponse(t *testing.T, rows ...[5]string) string {
	t.Helper()
	headers := []map[string]string{
		{"dataIndex": "app", "title": "申请", "type": "text"},
		{"dataIndex": "rec", "title": "推荐时间", "type": "text"},
		{"dataIndex": "reply", "title": testReplyTitle, "type": "text"},
		{"dataIndex": "score", "title": "最终总分", "type": "number"},
		{"dataIndex": "match", "title": "匹配度等级-初", "type": "text"},
	}
	data := make([]map[string]string, 0, len(rows))
	for _, r := range rows {
		data = append(data, map[string]string{"app": r[0], "rec": r[1], "reply": r[2], "score": r[3], "match": r[4]})
	}
	b, err := json.Marshal(map[string]any{"code": 200, "msg": "success", "data": map[string]any{"headers": headers, "rows": data}})
	if err != nil {
		t.Fatalf("序列化报表替身响应失败: %v", err)
	}
	return string(b)
}

// handleResultResponse 构造 get_handle_Result 成功响应（code=0）。
func handleResultResponse(items ...handleItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf(`{"applicationId":%d,"handleResult":%q,"handleTime":%q,"stageId":105020,"recommendedTime":%d}`,
			it.app, it.result, it.handleTime, it.rec))
	}
	return `{"code":0,"msg":"成功","data":[` + strings.Join(parts, ",") + `]}`
}

// acceptFor 构造「每个申请各一条 accept、推荐时间均为 testRecMs、处理时间 testHandleTime」的响应。
func acceptFor(ids ...int64) string {
	items := make([]handleItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, handleItem{app: id, result: mokabackend.HandleResultAccept, handleTime: testHandleTime, rec: testRecMs})
	}
	return handleResultResponse(items...)
}

// acceptHandler 返回固定响应 acceptFor(ids...) 的 get_handle_Result 替身处理函数。
func acceptHandler(t *testing.T, ids ...int64) http.HandlerFunc {
	body := acceptFor(ids...)
	return func(w http.ResponseWriter, _ *http.Request) {
		writeBody(t, w, body)
	}
}

// testKey 返回申请 id、推荐时间与通过时间毫秒对应的三段组合键。
func testKey(id, recMs, passMs int64) string {
	return recommendKey(strconv.FormatInt(id, 10), recMs/1000, passMs/1000)
}

// sciMillis 返回毫秒值的科学计数法文本，模拟飞书数字列回读形态。
func sciMillis(ms int64) string {
	return strconv.FormatFloat(float64(ms), 'e', -1, 64)
}

// mustPlan 调用 planReportSync 并在返回 error 时终止测试。
func mustPlan(
	t *testing.T,
	cfg *config.Config,
	mokaClient *mokabackend.Client,
	apps []mokabackend.EhrApplication,
	existingRows map[string]existingRow,
	fieldTypes map[string]int,
	ownerMap map[string]string,
	resolveHR func(employeeNos []string) []string,
) (planResult, reportSyncStats) {
	t.Helper()
	res, stats, err := planReportSync(context.Background(), cfg, mokaClient, apps, existingRows, fieldTypes, ownerMap, resolveHR)
	if err != nil {
		t.Fatalf("planReportSync 不应报错: %v", err)
	}
	return res, stats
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

// testExistingFields 返回与 testApp 基础字段、推荐时间 testRecMs、通过时间 testHandleTime 完全一致的
// 现有行文本投影，用于构造冻结场景。
func testExistingFields(id int64, name string) lark.Row {
	return lark.Row{
		"applicationId": strconv.FormatInt(id, 10),
		testRecCol:      strconv.FormatInt(testRecMs, 10),
		testPassCol:     strconv.FormatInt(testPassMs, 10),
		"姓名":            name,
		"岗位名称":          "后端开发",
		"学历":            "本科",
		"从业年限":          "3",
		"联系方式":          "13800000000",
		"简历来源":          "Boss直聘",
	}
}

// beijingMillis 返回北京时间给定时刻的毫秒值，供断言 handleTime 解析结果。
func beijingMillis(t *testing.T, s string) int64 {
	t.Helper()
	tm, err := time.ParseInLocation("2006-01-02 15:04:05", s, testBeijing)
	if err != nil {
		t.Fatalf("解析期望时间 %q 失败: %v", s, err)
	}
	return tm.UnixMilli()
}

// TestFetchReportApplications_TwoQueriesAndDedup 验证 design D2 的两次拉取：
// 面试阶段未归档全量拉取（请求体不带 applicationAppliedAtStartTime，避免漏掉筛选阶段停留超窗才进面试的候选人）、
// 面试阶段已归档回溯 2 天（已不再拉取用人部门筛选阶段）；均不带结束时间；两次结果按 applicationId 去重，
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
	start2 := strconv.FormatInt(now.Add(-2*24*time.Hour).UnixMilli(), 10)
	want := []struct {
		stage    int64
		archived bool
		start    string
	}{
		{testInterviewStageID, false, ""},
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
		forbidden := []string{"applicationAppliedAtEndTime", "updateAtStartTime", "updateAtEndTime"}
		if !w.archived {
			forbidden = append(forbidden, "applicationAppliedAtStartTime")
		}
		for _, key := range forbidden {
			if _, ok := rawKeys[i][key]; ok {
				t.Fatalf("第 %d 次请求不应携带 %s: %v", i+1, key, rawKeys[i])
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

// TestFetchReportApplications_CustomLookback 验证已归档回溯窗口取自配置而非固定常量：
// 运营临时把已归档窗口调到 31 天补历史数据时，已归档调用起始时间按 31 天计算，未归档调用仍不带起始时间。
func TestFetchReportApplications_CustomLookback(t *testing.T) {
	var (
		mu     sync.Mutex
		starts = make(map[bool]string)
	)
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		ehrApplicationsPath: func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Archived bool   `json:"archived"`
				Start    string `json:"applicationAppliedAtStartTime"`
			}
			if err := json.Unmarshal(readBody(t, r), &req); err != nil {
				t.Errorf("解析 ehrApplications 请求体失败: %v", err)
			}
			mu.Lock()
			starts[req.Archived] = req.Start
			mu.Unlock()
			writeBody(t, w, `{"code":200,"data":[]}`)
		},
	})
	cfg := reportSyncConfig()
	cfg.ReportArchivedLookback = 31 * 24 * time.Hour
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if _, err := fetchReportApplications(context.Background(), cfg, mokaClient, now); err != nil {
		t.Fatalf("fetchReportApplications 不应报错: %v", err)
	}

	want := strconv.FormatInt(now.Add(-31*24*time.Hour).UnixMilli(), 10)
	if len(starts) != 2 || starts[true] != want || starts[false] != "" {
		t.Fatalf("已归档起始时间应为 31 天前、未归档不带起始时间: got=%v want archived=%s", starts, want)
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

// TestBuildReportBasicRows_Fields 验证基础字段装配：学历中文原值、联系方式只写手机号、
// 邮箱写入个人邮箱列（两者不再拼接）、从业年限 0 仍写 "0"、空文本字段不写入、applicationId 列恒定写入；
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
		"学历": "硕士", "从业年限": "0", "联系方式": "138", "个人邮箱": "a@x.com", "简历来源": "内推",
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
		t.Fatalf("按申请的基础行键: got=%q want=1", rows[0].key)
	}
	// 申请 2 只有邮箱：联系方式列不写入，邮箱进入个人邮箱列。
	if got := asString(rows[1].fields["个人邮箱"]); got != "b@x.com" {
		t.Fatalf("仅邮箱时个人邮箱: got=%q want=b@x.com", got)
	}
	if _, ok := rows[1].fields["联系方式"]; ok {
		t.Fatalf("仅邮箱时联系方式不应写入: %v", rows[1].fields)
	}
	// 申请 3 只有手机号：联系方式写手机号，个人邮箱列不写入。
	if got := asString(rows[2].fields["联系方式"]); got != "139" {
		t.Fatalf("仅电话时联系方式: got=%q want=139", got)
	}
	if _, ok := rows[2].fields["个人邮箱"]; ok {
		t.Fatalf("仅电话时个人邮箱不应写入: %v", rows[2].fields)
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
	apps := make([]mokabackend.EhrApplication, 0, 3)
	for _, raw := range []string{
		`{"basicInfo":{"applicationId":11,"sourceName":"Boss直聘","sourceType":1}}`,
		`{"basicInfo":{"applicationId":12,"sourceName":"Boss直聘","sourceType":2}}`,
		`{"basicInfo":{"applicationId":13,"sourceName":"Boss直聘","sourceType":3}}`,
	} {
		var app mokabackend.EhrApplication
		if err := json.Unmarshal([]byte(raw), &app); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		apps = append(apps, app)
	}

	rows := buildReportBasicRows(apps, resolveReportAPIColumns(reportAPIFieldMappingFixture()), "applicationId")
	want := map[string]string{"11": "Boss直聘-搜", "12": "Boss直聘-投", "13": "Boss直聘"}
	for _, row := range rows {
		if got := asString(row.fields["简历来源"]); got != want[row.key] {
			t.Fatalf("申请 %s 简历来源: got=%q want=%q", row.key, got, want[row.key])
		}
	}
}

// TestCollectAcceptRecords_GroupsByRecommendedTime 验证通过记录归并：
//   - 同一申请、同一推荐时间（秒级）的多条 accept，`handleTime` 不同时各成一条（FB-11 核心口径）；
//   - 同一申请不同推荐时间各成一条；
//   - reject 不取；recommendedTime 为 0 的 accept 通过时间非零，仍成一条；
//   - handleTime 无法解析的 accept 仍产出通过记录，通过时间按 0；
//   - 请求体同时携带 applicationIdList 与 stageIdList（两个阶段）。
func TestCollectAcceptRecords_GroupsByRecommendedTime(t *testing.T) {
	var gotBody []byte
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, r *http.Request) {
			gotBody = readBody(t, r)
			writeBody(t, w, handleResultResponse(
				handleItem{101, "accept", testHandleTime2, testRecMs},
				handleItem{101, "accept", testHandleTime, testRecMs - 100}, // 同一秒内的另一阶段通过，但通过时间不同
				handleItem{101, "accept", "2026-09-26 08:00:00", testRecMs2},
				handleItem{102, "reject", testHandleTime, testRecMs},
				handleItem{103, "accept", "2026-09-20 08:00:00", 0},
				handleItem{104, "accept", "2026/09/20", testRecMs},
			))
		},
	})

	got, err := collectAcceptRecords(context.Background(), mokaClient, []int64{101, 102, 103, 104}, []int64{testDeptStageID, testInterviewStageID})
	if err != nil {
		t.Fatalf("collectAcceptRecords 不应报错: %v", err)
	}

	if len(got) != 5 {
		t.Fatalf("应得到 101×3、103×1（推荐时间为 0）与 104×1（通过时间缺失）共 5 条通过记录, got %d (%v)", len(got), got)
	}
	zero, ok := got[testKey(103, 0, beijingMillis(t, "2026-09-20 08:00:00"))]
	if !ok || zero.recommendedMs != 0 || zero.passMs != beijingMillis(t, "2026-09-20 08:00:00") {
		t.Fatalf("推荐时间为 0 的 accept 应按「申请 + 0 + 通过时间」成一条并带通过日期: ok=%t got=%+v", ok, zero)
	}
	first := got[testKey(101, testRecMs-100, testPassMs)]
	if first.recommendedMs != testRecMs-100 {
		t.Fatalf("同秒推荐时间应保留最小毫秒原值: got=%d want=%d", first.recommendedMs, testRecMs-100)
	}
	if first.passMs != testPassMs {
		t.Fatalf("通过时间应取该条记录自身的 handleTime: got=%d want=%d", first.passMs, testPassMs)
	}
	if second := got[testKey(101, testRecMs-100, beijingMillis(t, testHandleTime2))]; second.passMs != beijingMillis(t, testHandleTime2) {
		t.Fatalf("同一推荐时间下不同 handleTime 应独立成条: got=%+v", second)
	}
	if third := got[testKey(101, testRecMs2, beijingMillis(t, "2026-09-26 08:00:00"))]; third.passMs != beijingMillis(t, "2026-09-26 08:00:00") {
		t.Fatalf("不同推荐时间应独立成组: got=%+v", third)
	}
	if bad, ok := got[testKey(104, testRecMs, 0)]; !ok || bad.passMs != 0 {
		t.Fatalf("handleTime 无法解析时仍应保留通过记录, 通过时间按 0: ok=%t got=%+v", ok, bad)
	}
	var req struct {
		ApplicationIDList []int64 `json:"applicationIdList"`
		StageIDList       []int64 `json:"stageIdList"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("解析 get_handle_Result 请求体失败: %v", err)
	}
	if len(req.ApplicationIDList) != 4 {
		t.Fatalf("applicationIdList: got=%v", req.ApplicationIDList)
	}
	if fmt.Sprint(req.StageIDList) != fmt.Sprint([]int64{testDeptStageID, testInterviewStageID}) {
		t.Fatalf("stageIdList 应为两个阶段: got=%v", req.StageIDList)
	}
}

// TestCollectAcceptRecords_BatchesOf50 验证按 50 个一批分批调用：120 个申请发起 3 次请求。
func TestCollectAcceptRecords_BatchesOf50(t *testing.T) {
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

	if _, err := collectAcceptRecords(context.Background(), mokaClient, ids, []int64{testDeptStageID}); err != nil {
		t.Fatalf("collectAcceptRecords 不应报错: %v", err)
	}

	if fmt.Sprint(sizes) != fmt.Sprint([]int{50, 50, 20}) {
		t.Fatalf("分批大小: got=%v want=[50 50 20]", sizes)
	}
}

// TestCollectAcceptRecords_ErrorReturns 验证 get_handle_Result 失败时返回 error（行键无法确定，本轮不写入）。
func TestCollectAcceptRecords_ErrorReturns(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})
	if got, err := collectAcceptRecords(context.Background(), mokaClient, []int64{101}, nil); err == nil || got != nil {
		t.Fatalf("失败应返回 error 且无结果, got=%v err=%v", got, err)
	}
}

// TestRecommendKey_NormalizesSources 验证推荐时间与通过时间的各来源归一为同一三段组合键：
// 接口毫秒/日期字符串（带毫秒尾数）、报表北京时间字符串、飞书数字列/日期列科学计数法回读；
// 任一时间缺失或为 0、空、「-」时该段归为 0（组合键仍非空）；只有格式不符的值解析失败。
func TestRecommendKey_NormalizesSources(t *testing.T) {
	fromAPI := recommendKey("425436988", testRecMs/1000, testPassMs/1000)
	reportSec, ok := parseReportTimeSec(testRecStr)
	if !ok {
		t.Fatalf("报表推荐时间 %q 应可解析", testRecStr)
	}
	replySec, ok := parseReportTimeSec(testHandleTime)
	if !ok {
		t.Fatalf("报表用人部门回复时间 %q 应可解析", testHandleTime)
	}
	fromReport := recommendKey("425436988", reportSec, replySec)
	larkSec, ok := recommendSecFromCell(sciMillis(testRecMs))
	if !ok {
		t.Fatalf("飞书科学计数法回读应可解析")
	}
	larkReplySec, ok := recommendSecFromCell(sciMillis(testPassMs))
	if !ok {
		t.Fatalf("飞书通过日期科学计数法回读应可解析")
	}
	fromLark := recommendKey("4.25436988e+08", larkSec, larkReplySec)
	if fromAPI == "" || fromAPI != fromReport || fromAPI != fromLark {
		t.Fatalf("各来源应归一为同一组合键: api=%q report=%q lark=%q", keyLabels([]string{fromAPI})[0], keyLabels([]string{fromReport})[0], keyLabels([]string{fromLark})[0])
	}

	zeroKey := recommendKey("425436988", 0, 0)
	if zeroKey == "" || zeroKey != recommendKey("4.25436988e+08", -1, -1) {
		t.Fatalf("时间非正时应归为非空组合键, got %q", keyLabels([]string{zeroKey})[0])
	}
	if partial := recommendKey("425436988", testRecMs/1000, 0); partial == zeroKey || partial == fromAPI {
		t.Fatalf("只有一段缺失的组合键应与其它两段可区分, got %q", keyLabels([]string{partial})[0])
	}
	for _, s := range []string{"", " ", noRecommendedTimeMark, "0"} {
		if sec, ok := recommendSecFromCell(s); !ok || sec != 0 {
			t.Fatalf("飞书单元格 %q 应归一为该分量缺失, got sec=%d ok=%t", s, sec, ok)
		}
	}
	for _, s := range []string{"", noRecommendedTimeMark} {
		if sec, ok := parseReportTimeSec(s); !ok || sec != 0 {
			t.Fatalf("报表时间单元格 %q 应归一为该分量缺失, got sec=%d ok=%t", s, sec, ok)
		}
	}
	if _, ok := recommendSecFromCell("abc"); ok {
		t.Fatalf("飞书非数字脏值应解析失败")
	}
	if _, ok := parseReportTimeSec("2026/09/18"); ok {
		t.Fatalf("格式不符的报表时间应解析失败")
	}
	if k := recommendKey("", reportSec, replySec); k != "" {
		t.Fatalf("applicationId 为空时组合键应为空, got %q", k)
	}
}

// TestBuildReportExistingRows_Index 验证现有行索引：推荐时间与通过日期都按组合键归一（兼容科学计数法）；
// 任一时间列为空、「0」时该段归为 0，同键多行按 recordID 取首条；时间列为非数字脏值或 applicationId 为空的行不进索引。
func TestBuildReportExistingRows_Index(t *testing.T) {
	records := map[string]lark.ExistingRecord{
		"recA": {Fields: lark.Row{"applicationId": "4.25436988e+08", testRecCol: sciMillis(testRecMs), testPassCol: sciMillis(testPassMs)}},
		"recC": {Fields: lark.Row{"applicationId": "425436988", testRecCol: ""}},
		"recB": {Fields: lark.Row{"applicationId": "425436988"}},
		"recE": {Fields: lark.Row{"applicationId": "2", testRecCol: "0", testPassCol: "-"}},
		"recF": {Fields: lark.Row{"applicationId": "3", testRecCol: "abc", testPassCol: "0"}},
		"recG": {Fields: lark.Row{"applicationId": "3", testRecCol: "0", testPassCol: "abc"}},
		"recD": {Fields: lark.Row{testRecCol: sciMillis(testRecMs), testPassCol: sciMillis(testPassMs)}},
	}

	keyed := buildReportExistingRows(context.Background(), records, "applicationId", testRecCol, testPassCol)

	want := map[string]string{
		testKey(425436988, testRecMs, testPassMs): "recA",
		testKey(425436988, 0, 0):                  "recB",
		testKey(2, 0, 0):                          "recE",
	}
	if len(keyed) != len(want) {
		t.Fatalf("索引应含 %d 项, got %d (%v)", len(want), len(keyed), keyed)
	}
	for key, id := range want {
		if got := keyed[key].recordID; got != id {
			t.Fatalf("组合键 %s 应对应 %s, got %q", keyLabels([]string{key})[0], id, got)
		}
	}
}

// TestPlanReportSync_MultipleAcceptRowsEach 是 FB-11 的核心回归：同一申请同一推荐时间有两次回复（handleTime 不同）
// 时按「申请 + 推荐时间 + 通过时间」各建一行，推荐时间不同的记录再各占一行；基础字段各行重复写入。
func TestPlanReportSync_MultipleAcceptRowsEach(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1101, "accept", testHandleTime2, testRecMs},
				handleItem{1101, "accept", testHandleTime, testRecMs},
				handleItem{1101, "accept", "2026-09-26 08:00:00", testRecMs2},
			))
		},
	})

	res, stats := mustPlan(t, reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(1101, "甲")}, nil, map[string]int{}, nil, nil)

	if stats.applications != 1 || stats.listed != 3 || len(res.creates) != 3 {
		t.Fatalf("同一推荐时间两次回复 + 另一推荐时间应建三行: stats=%+v creates=%d", stats, len(res.creates))
	}
	want := []struct {
		rec  int64
		pass string
	}{
		{testRecMs, testHandleTime},
		{testRecMs, testHandleTime2},
		{testRecMs2, "2026-09-26 08:00:00"},
	}
	for i, w := range want {
		f := res.creates[i].Fields
		if asString(f[testRecCol]) != strconv.FormatInt(w.rec, 10) {
			t.Fatalf("第 %d 行 recommendedTime: got=%q want=%d", i+1, asString(f[testRecCol]), w.rec)
		}
		if asString(f[testPassCol]) != strconv.FormatInt(beijingMillis(t, w.pass), 10) {
			t.Fatalf("第 %d 行通过日期应为 %s, got %q", i+1, w.pass, asString(f[testPassCol]))
		}
		if asString(f["姓名"]) != "甲" || asString(f["applicationId"]) != "1101" {
			t.Fatalf("第 %d 行基础字段应重复写入: %v", i+1, f)
		}
	}
}

// TestPlanReportSync_NoAcceptNotWritten 验证没有任何 accept 处理结果（只有 reject）的申请不写入；
// accept 但推荐时间为 0 的申请照常按「申请 + 0」建行，且不写 recommendedTime 列。
func TestPlanReportSync_NoAcceptNotWritten(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1301, "reject", testHandleTime, testRecMs},
				handleItem{1302, "accept", testHandleTime, 0},
				handleItem{1303, "accept", testHandleTime, testRecMs},
			))
		},
	})
	apps := []mokabackend.EhrApplication{testApp(1301, "甲"), testApp(1302, "乙"), testApp(1303, "丙")}

	res, stats := mustPlan(t, reportSyncConfig(), mokaClient, apps, nil, map[string]int{}, nil, nil)

	if stats.noAccept != 1 || len(res.creates) != 2 {
		t.Fatalf("只有 reject 的 1301 不写入, 1302/1303 各建一行: stats=%+v creates=%v", stats, res.creates)
	}
	byApp := map[string]lark.WriteRow{}
	for _, c := range res.creates {
		byApp[asString(c.Fields["applicationId"])] = c.Fields
	}
	if _, ok := byApp["1301"]; ok {
		t.Fatalf("只有 reject 的 1301 不应建行: %v", byApp)
	}
	zeroRow, ok := byApp["1302"]
	if !ok {
		t.Fatalf("推荐时间为 0 的 1302 应建行: %v", byApp)
	}
	if _, has := zeroRow[testRecCol]; has {
		t.Fatalf("推荐时间为 0 时不应写 recommendedTime 列: %v", zeroRow)
	}
	if asString(byApp["1303"][testRecCol]) != strconv.FormatInt(testRecMs, 10) {
		t.Fatalf("1303 应写 recommendedTime 原值: %v", byApp["1303"])
	}
}

// TestPlanReportSync_HandleResultErrorReturns 验证 get_handle_Result 失败时规划返回 error、不产出任何写入。
func TestPlanReportSync_HandleResultErrorReturns(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	})

	res, _, err := planReportSync(context.Background(), reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(411, "甲")}, nil, map[string]int{}, nil, nil)

	if err == nil {
		t.Fatalf("GetHandleResult 失败时应返回 error")
	}
	if len(res.creates) != 0 || len(res.updates) != 0 {
		t.Fatalf("失败时不应产出写入: %+v", res)
	}
}

// TestPlanReportSync_ListBoundaries 验证名单边界：
//   - 接口有、报表无（301）→ 新建，含基础字段与 recommendedTime、无评分列；
//   - 接口有、报表有（302）→ 新建，基础字段 + 评分列合并为同一行；
//   - 报表独有（399）→ 不产生新建或更新，计入报表独有数。
func TestPlanReportSync_ListBoundaries(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t,
				[5]string{"302", testRecStr, testHandleTime, "88", "A"},
				[5]string{"399", testRecStr, testHandleTime, "70", "C"},
			))
		},
		handleResultPath: acceptHandler(t, 301, 302),
	})
	apps := []mokabackend.EhrApplication{testApp(301, "甲"), testApp(302, "乙")}

	res, stats := mustPlan(t, reportSyncConfig(1001), mokaClient, apps, nil, map[string]int{}, nil, nil)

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
	if asString(only["姓名"]) != "甲" || asString(only[testRecCol]) != strconv.FormatInt(testRecMs, 10) {
		t.Fatalf("301 应写基础字段与 recommendedTime 原值: %v", only)
	}
	if _, ok := only["人才画像评分"]; ok {
		t.Fatalf("301 不在报表中, 评分列应留空: %v", only)
	}
	both := byApp["302"]
	if asString(both["姓名"]) != "乙" || asString(both["人才画像评分"]) != "88" || asString(both["匹配度等级"]) != "A" {
		t.Fatalf("302 应合并基础字段与评分列: %v", both)
	}
}

// TestPlanReportSync_ScoreMatchesOnlyItsRecommendedTime 验证评分按组合键对应：同一申请两条通过行，
// 报表只提供第二个推荐时间的评分时，只有该行写入评分，另一行评分列不写。
func TestPlanReportSync_ScoreMatchesOnlyItsRecommendedTime(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t, [5]string{"1201", testRecStr2, testHandleTime, "90", "B"}))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1201, "accept", testHandleTime, testRecMs},
				handleItem{1201, "accept", testHandleTime, testRecMs2},
			))
		},
	})

	res, _ := mustPlan(t, reportSyncConfig(1001), mokaClient, []mokabackend.EhrApplication{testApp(1201, "甲")}, nil, map[string]int{}, nil, nil)

	if len(res.creates) != 2 {
		t.Fatalf("期望 2 条新建, got %d", len(res.creates))
	}
	if _, ok := res.creates[0].Fields["人才画像评分"]; ok {
		t.Fatalf("第一个推荐时间不在报表中, 不应写评分: %v", res.creates[0].Fields)
	}
	if got := asString(res.creates[1].Fields["人才画像评分"]); got != "90" {
		t.Fatalf("第二个推荐时间应写评分 90, got %q", got)
	}
}

// TestPlanReportSync_ReportOnlyUpdatesExistingRow 验证「报表有、名单没有」的细分语义：
//   - 表内已有该组合键（451）→ 产出仅含评分列的更新，不刷新基础字段、不改推荐时间、不新建；
//   - 表内也没有（452）→ 丢弃并计入 reportOnly，不新建。
func TestPlanReportSync_ReportOnlyUpdatesExistingRow(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t,
				[5]string{"451", testRecStr, testHandleTime, "77", "B"},
				[5]string{"452", testRecStr, testHandleTime, "66", "D"},
			))
		},
		handleResultPath: acceptHandler(t, 450),
	})
	// 451 是上一轮写入的旧行（含旧姓名等基础字段），本轮已掉出名单。
	old := lark.Row{
		"applicationId": "451",
		testRecCol:      sciMillis(testRecMs),
		testPassCol:     strconv.FormatInt(testPassMs, 10),
		"姓名":            "旧姓名",
		"岗位名称":          "旧岗位",
		"人才画像评分":        "60",
		"匹配度等级":         "A",
	}
	existingRows := map[string]existingRow{testKey(451, testRecMs, testPassMs): {recordID: "rec451", fields: old}}
	apps := []mokabackend.EhrApplication{testApp(450, "甲")}

	res, stats := mustPlan(t, reportSyncConfig(1001), mokaClient, apps, existingRows, map[string]int{}, nil, nil)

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
	for _, col := range []string{"姓名", "岗位名称", testRecCol} {
		if _, ok := upd[col]; ok {
			t.Fatalf("451 不在名单内, 不应写 %q, got %v", col, upd)
		}
	}
}

// TestPlanReportSync_LegacyRowClaimedByEarliest 验证存量空键行认领（名单路径）：表内 1401 旧行无 recommendedTime，
// 本轮该申请两条通过记录都无组合键匹配 → 推荐时间最早的一条更新旧行并补写 recommendedTime，另一条新建。
func TestPlanReportSync_LegacyRowClaimedByEarliest(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1401, "accept", testHandleTime, testRecMs2},
				handleItem{1401, "accept", testHandleTime, testRecMs},
			))
		},
	})
	legacyFields := testExistingFields(1401, "甲")
	delete(legacyFields, testRecCol)
	existingRows := map[string]existingRow{testKey(1401, 0, testPassMs): {recordID: "recOld", fields: legacyFields}}
	fieldTypes := map[string]int{testRecCol: larkbitablesdk.TypeNumber, "通过日期": larkbitablesdk.TypeDateTime}

	res, _ := mustPlan(t, reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(1401, "甲")}, existingRows, fieldTypes, nil, nil)

	if len(res.updates) != 1 || res.updates[0].RecordID != "recOld" {
		t.Fatalf("旧行应被认领更新, got %v", res.updates)
	}
	upd := res.updates[0].Fields
	if asString(upd[testRecCol]) != strconv.FormatInt(testRecMs, 10) {
		t.Fatalf("认领应补写最早推荐时间 %d, got %v", testRecMs, upd)
	}
	if _, ok := upd["姓名"]; ok {
		t.Fatalf("基础字段未变化, 不应出现在更新中: %v", upd)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields[testRecCol]) != strconv.FormatInt(testRecMs2, 10) {
		t.Fatalf("较晚的通过记录应新建, got %v", res.creates)
	}
}

// TestPlanReportSync_PassDateColumnUnconfigured 验证 report_api_field_mapping 未配置通过日期列时的降级：
// 表内行读到的通过时间恒为 0，本轮通过记录仍按推荐时间认领它们、不重复新建（通过日期列不写入）。
func TestPlanReportSync_PassDateColumnUnconfigured(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(handleItem{1701, "accept", testHandleTime, testRecMs}))
		},
	})
	apiMapping := reportAPIFieldMappingFixture()
	delete(apiMapping, config.ReportFieldKeyPassDate)
	cfg := reportSyncConfig()
	cfg.ReportAPIFieldMapping = apiMapping
	existingRows := map[string]existingRow{
		testKey(1701, testRecMs, 0): {recordID: "rec1701", fields: testExistingFields(1701, "甲")},
	}

	res, _ := mustPlan(t, cfg, mokaClient, []mokabackend.EhrApplication{testApp(1701, "甲")}, existingRows, map[string]int{}, nil, nil)

	if len(res.creates) != 0 {
		t.Fatalf("通过日期列未配置时不应重复新建行, got %v", res.creates)
	}
	if res.frozen != 1 {
		t.Fatalf("命中现有行且无差异应冻结, got frozen=%d updates=%v", res.frozen, res.updates)
	}
}

// TestPlanReportSync_PartialRowClaimedByMatchingPass 验证缺分量的存量行按已知分量认领（FB-11）：
// 表内 1403 旧行推荐时间为空、通过日期为 testHandleTime2，本轮该申请两条通过记录的通过时间分别为
// testHandleTime 与 testHandleTime2 → 只有通过时间一致的那条认领旧行（补写推荐时间），另一条新建，
// 不按「推荐时间最早」把旧行错配给另一条记录。
func TestPlanReportSync_PartialRowClaimedByMatchingPass(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1403, "accept", testHandleTime, testRecMs},
				handleItem{1403, "accept", testHandleTime2, testRecMs2},
			))
		},
	})
	legacyFields := testExistingFields(1403, "甲")
	delete(legacyFields, testRecCol)
	legacyFields[testPassCol] = strconv.FormatInt(testPassMs2, 10)
	existingRows := map[string]existingRow{testKey(1403, 0, testPassMs2): {recordID: "recPartial", fields: legacyFields}}
	fieldTypes := map[string]int{testRecCol: larkbitablesdk.TypeNumber, testPassCol: larkbitablesdk.TypeDateTime}

	res, _ := mustPlan(t, reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(1403, "甲")}, existingRows, fieldTypes, nil, nil)

	if len(res.updates) != 1 || res.updates[0].RecordID != "recPartial" {
		t.Fatalf("通过时间一致的记录应认领旧行, got %v", res.updates)
	}
	upd := res.updates[0].Fields
	if asString(upd[testRecCol]) != strconv.FormatInt(testRecMs2, 10) {
		t.Fatalf("认领应补写该条记录的推荐时间 %d, got %v", testRecMs2, upd)
	}
	if _, ok := upd[testPassCol]; ok {
		t.Fatalf("通过日期已有值, 不应出现在更新中: %v", upd)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields[testRecCol]) != strconv.FormatInt(testRecMs, 10) {
		t.Fatalf("另一条记录应新建, got %v", res.creates)
	}
}

// TestPlanReportSync_LegacyRowClaimedByScoreOnly 验证存量空键行认领（仅评分路径）：1501 已掉出名单，表内有推荐时间为空的旧行，
// 报表给出两个非零推荐时间的评分 → 最早一条认领该旧行，只更新评分并补写秒级推荐时间；
// 较晚一条无现有行可匹配，丢弃计入报表独有，不新建。
func TestPlanReportSync_LegacyRowClaimedByScoreOnly(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t,
				[5]string{"1501", testRecStr2, testHandleTime, "88", "C"},
				[5]string{"1501", testRecStr, testHandleTime, "77", "B"},
			))
		},
		handleResultPath: acceptHandler(t, 1500),
	})
	existingRows := map[string]existingRow{
		testKey(1501, 0, 0): {recordID: "recOld1", fields: lark.Row{"applicationId": "1501", "姓名": "旧", "人才画像评分": "60"}},
	}

	res, stats := mustPlan(t, reportSyncConfig(1001), mokaClient, []mokabackend.EhrApplication{testApp(1500, "甲")}, existingRows, map[string]int{}, nil, nil)

	if len(res.creates) != 1 || asString(res.creates[0].Fields["applicationId"]) != "1500" {
		t.Fatalf("只应为名单内的 1500 新建, got %v", res.creates)
	}
	if len(res.updates) != 1 || res.updates[0].RecordID != "recOld1" {
		t.Fatalf("应认领首条旧行 recOld1, got %v", res.updates)
	}
	upd := res.updates[0].Fields
	wantRec := strconv.FormatInt(testRecMs/1000*1000, 10)
	if asString(upd["人才画像评分"]) != "77" || asString(upd["匹配度等级"]) != "B" || asString(upd[testRecCol]) != wantRec {
		t.Fatalf("认领行应写最早推荐时间的评分并补写 recommendedTime=%s, got %v", wantRec, upd)
	}
	if _, ok := upd["姓名"]; ok {
		t.Fatalf("仅评分认领不应刷新基础字段: %v", upd)
	}
	if stats.scoreOnly != 1 || stats.reportOnly != 1 {
		t.Fatalf("统计: got=%+v want scoreOnly=1 reportOnly=1", stats)
	}
}

// TestPlanReportSync_ZeroRecommendedTimeMatchesByApplication 验证推荐时间为 0、空或「-」的通过记录按「申请 + 0」定位：
//   - 名单内 1601 的 accept 推荐时间为 0 → 新建一行，不写 recommendedTime 列，报表推荐时间为「-」的评分写入该行；
//   - 1602 已掉出名单，表内行 recommendedTime 为空 → 报表推荐时间为空的评分只更新该行评分列；
//   - 1603 报表推荐时间格式无法解析 → 跳过，不计入命中或报表独有。
func TestPlanReportSync_ZeroRecommendedTimeMatchesByApplication(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t,
				[5]string{"1601", noRecommendedTimeMark, testHandleTime, "88", "A"},
				[5]string{"1602", "", "", "77", "B"},
				[5]string{"1603", "2026/09/18", testHandleTime, "66", "C"},
			))
		},
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(handleItem{1601, "accept", testHandleTime, 0}))
		},
	})
	old := lark.Row{"applicationId": "1602", "姓名": "旧姓名", "人才画像评分": "60", "匹配度等级": "A"}
	existingRows := map[string]existingRow{testKey(1602, 0, 0): {recordID: "rec1602", fields: old}}

	res, stats := mustPlan(t, reportSyncConfig(1001), mokaClient, []mokabackend.EhrApplication{testApp(1601, "甲")}, existingRows, map[string]int{}, nil, nil)

	if len(res.creates) != 1 {
		t.Fatalf("应只为 1601 新建一行, got %v", res.creates)
	}
	created := res.creates[0].Fields
	if asString(created["applicationId"]) != "1601" || asString(created["人才画像评分"]) != "88" || asString(created["匹配度等级"]) != "A" {
		t.Fatalf("1601 应写入报表「-」行的评分: %v", created)
	}
	if _, ok := created[testRecCol]; ok {
		t.Fatalf("推荐时间为 0 时不应写 recommendedTime 列: %v", created)
	}
	if asString(created["通过日期"]) != strconv.FormatInt(beijingMillis(t, testHandleTime), 10) {
		t.Fatalf("1601 应写通过日期: %v", created)
	}
	if len(res.updates) != 1 || res.updates[0].RecordID != "rec1602" {
		t.Fatalf("应按 applicationId 命中 rec1602 更新评分, got %v", res.updates)
	}
	upd := res.updates[0].Fields
	if len(upd) != 2 || asString(upd["人才画像评分"]) != "77" || asString(upd["匹配度等级"]) != "B" {
		t.Fatalf("rec1602 只应更新两列评分, got %v", upd)
	}
	if stats.reportHit != 2 || stats.scoreOnly != 1 || stats.reportOnly != 0 {
		t.Fatalf("统计: got=%+v want reportHit=2 scoreOnly=1 reportOnly=0", stats)
	}
}

// TestPlanReportSync_ZeroRowNotClaimedWhenZeroRecordExists 验证本轮该申请有推荐时间为 0 的通过记录时，
// 表内推荐时间为空的行按「申请 + 0」直接命中、不被其它推荐时间认领：1402 有 0 与 testRecMs 两条通过记录，
// 0 那条命中表内行并冻结，testRecMs 那条新建。
func TestPlanReportSync_ZeroRowNotClaimedWhenZeroRecordExists(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{1402, "accept", testHandleTime, 0},
				handleItem{1402, "accept", testHandleTime, testRecMs},
			))
		},
	})
	zeroFields := testExistingFields(1402, "甲")
	delete(zeroFields, testRecCol)
	existingRows := map[string]existingRow{testKey(1402, 0, testPassMs): {recordID: "recZero", fields: zeroFields}}

	res, _ := mustPlan(t, reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(1402, "甲")}, existingRows, map[string]int{}, nil, nil)

	if res.frozen != 1 || len(res.updates) != 0 {
		t.Fatalf("推荐时间为 0 的记录应命中表内空键行并冻结, 不应被认领改写: frozen=%d updates=%v", res.frozen, res.updates)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields[testRecCol]) != strconv.FormatInt(testRecMs, 10) {
		t.Fatalf("非零推荐时间的记录应新建, got %v", res.creates)
	}
}

// TestPlanReportSync_PassDateOnlyFillsEmpty 验证通过日期作为组合键第三段后的写入语义：
//   - 现有行该列已有值且与本轮 handleTime 一致（401）→ 精确命中，其余列相等时冻结；
//   - 现有行该列为空（402）→ 该行缺分量，被本轮通过记录认领，更新只含通过日期毫秒；
//   - 新建行（403）→ 写入通过日期毫秒。
func TestPlanReportSync_PassDateOnlyFillsEmpty(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, handleResultResponse(
				handleItem{401, "accept", testHandleTime, testRecMs},
				handleItem{402, "accept", "2026-09-21 09:30:00", testRecMs},
				handleItem{403, "accept", "2026-09-22 18:00:00", testRecMs},
			))
		},
	})
	frozen := testExistingFields(401, "甲")
	frozen[testRecCol] = sciMillis(testRecMs)
	empty := testExistingFields(402, "乙")
	delete(empty, testPassCol)
	existingRows := map[string]existingRow{
		testKey(401, testRecMs, testPassMs): {recordID: "rec401", fields: frozen},
		testKey(402, testRecMs, 0):          {recordID: "rec402", fields: empty},
	}
	fieldTypes := map[string]int{testPassCol: larkbitablesdk.TypeDateTime, testRecCol: larkbitablesdk.TypeNumber}
	apps := []mokabackend.EhrApplication{testApp(401, "甲"), testApp(402, "乙"), testApp(403, "丙")}

	res, _ := mustPlan(t, reportSyncConfig(), mokaClient, apps, existingRows, fieldTypes, nil, nil)

	if res.frozen != 1 {
		t.Fatalf("401 通过日期与本轮一致且其余列相等, 应冻结: frozen=%d updates=%v", res.frozen, res.updates)
	}
	if len(res.updates) != 1 || res.updates[0].RecordID != "rec402" {
		t.Fatalf("应仅更新 rec402, got %v", res.updates)
	}
	wantPass := strconv.FormatInt(beijingMillis(t, "2026-09-21 09:30:00"), 10)
	if len(res.updates[0].Fields) != 1 || asString(res.updates[0].Fields[testPassCol]) != wantPass {
		t.Fatalf("rec402 更新应只含通过日期=%s, got %v", wantPass, res.updates[0].Fields)
	}
	if len(res.creates) != 1 || asString(res.creates[0].Fields[testPassCol]) != strconv.FormatInt(beijingMillis(t, "2026-09-22 18:00:00"), 10) {
		t.Fatalf("新建行 403 应写入通过日期, got %v", res.creates)
	}
}

// TestPlanReportSync_RecruitHRPersons 验证招聘HR 人员列：
//   - 工号解析命中 → 经 Persons 旁路写入 open_id，不进 Fields；
//   - 工号解析不到 / 名单中该申请无归属人工号 → 不写人员列，其余列照写；
//   - 现有行人员集合等价 → 冻结；
//   - 解析按唯一工号进行，不随行数增长。
func TestPlanReportSync_RecruitHRPersons(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		handleResultPath: acceptHandler(t, 501, 502, 503, 504),
	})
	var resolveCalls int
	resolveHR := func(employeeNos []string) []string {
		resolveCalls++
		return fakeOwnerResolver(employeeNos)
	}
	ownerMap := map[string]string{"501": "GZ001", "502": "GZ404", "503": "GZ001"}
	existingRows := map[string]existingRow{
		testKey(503, testRecMs, testPassMs): {recordID: "rec503", fields: testExistingFields(503, "丙"), personIDs: map[string][]string{"招聘HR": {"ou_101"}}},
	}
	apps := []mokabackend.EhrApplication{testApp(501, "甲"), testApp(502, "乙"), testApp(503, "丙"), testApp(504, "丁")}

	res, _ := mustPlan(t, reportSyncConfig(), mokaClient, apps, existingRows, map[string]int{}, ownerMap, resolveHR)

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
			writeBody(t, w, scoreReportResponse(t, [5]string{"601", testRecStr, testHandleTime, current, "A"}))
		},
		handleResultPath: acceptHandler(t, 601),
	})
	apps := []mokabackend.EhrApplication{testApp(601, "甲")}
	existingWith := func(current string) map[string]existingRow {
		fields := testExistingFields(601, "甲")
		fields["人才画像评分"] = current
		fields["匹配度等级"] = "A"
		return map[string]existingRow{testKey(601, testRecMs, testPassMs): {recordID: "rec601", fields: fields}}
	}
	plan := func(current string) planResult {
		res, _ := mustPlan(t, reportSyncConfig(1001), mokaClient, apps, existingWith(current), map[string]int{}, nil, nil)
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
// 现有回读评分 "80"、报表值 "80.0"，推荐时间回读为科学计数法，两列均声明为 TypeNumber。
func TestPlanReportSync_NumberEquivalentFreezes(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, scoreReportResponse(t, [5]string{"611", testRecStr, testHandleTime, "80.0", "A"}))
		},
		handleResultPath: acceptHandler(t, 611),
	})
	fields := testExistingFields(611, "甲")
	fields[testRecCol] = sciMillis(testRecMs)
	fields["人才画像评分"] = "80"
	fields["匹配度等级"] = "A"
	existingRows := map[string]existingRow{testKey(611, testRecMs, testPassMs): {recordID: "rec611", fields: fields}}
	fieldTypes := map[string]int{"人才画像评分": larkbitablesdk.TypeNumber, testRecCol: larkbitablesdk.TypeNumber}

	res, _ := mustPlan(t, reportSyncConfig(1001), mokaClient, []mokabackend.EhrApplication{testApp(611, "甲")}, existingRows, fieldTypes, nil, nil)

	if len(res.creates) != 0 || len(res.updates) != 0 || res.frozen != 1 {
		t.Fatalf("数字 float64 等价应冻结, got creates=%d updates=%v frozen=%d", len(res.creates), res.updates, res.frozen)
	}
}

// TestPlanReportSync_MultiReportLaterWins 验证同一组合键在多个报表命中时按配置顺序后者覆盖前者，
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
				writeBody(t, w, scoreReportResponse(t, [5]string{"701", testRecStr, testHandleTime, "80", "初级"}))
			case 1002:
				http.Error(w, "boom", http.StatusInternalServerError)
			case 1003:
				writeBody(t, w, scoreReportResponse(t, [5]string{"701", testRecStr, testHandleTime, "85", "高级"}))
			}
		},
		handleResultPath: acceptHandler(t, 701),
	})

	res, stats := mustPlan(t, reportSyncConfig(1001, 1002, 1003), mokaClient, []mokabackend.EhrApplication{testApp(701, "甲")}, nil, map[string]int{}, nil, nil)

	if len(res.creates) != 1 || stats.reportHit != 1 {
		t.Fatalf("同一组合键应只新建一行, got creates=%d stats=%+v", len(res.creates), stats)
	}
	if got := asString(res.creates[0].Fields["匹配度等级"]); got != "高级" {
		t.Fatalf("匹配度等级应被后出现的报表覆盖: got=%q want=高级", got)
	}
	if got := asString(res.creates[0].Fields["人才画像评分"]); got != "85" {
		t.Fatalf("人才画像评分应被后出现的报表覆盖: got=%q want=85", got)
	}
}

// TestPlanReportSync_NoReportIDsStillWritesBase 验证 recruit_report_ids 为空时跳过报表拉取，
// 基础字段仍按通过记录回写。
func TestPlanReportSync_NoReportIDsStillWritesBase(t *testing.T) {
	mokaClient := newMokaDouble(t, map[string]http.HandlerFunc{
		reportDataPath: func(w http.ResponseWriter, _ *http.Request) {
			t.Errorf("报表 ID 为空时不应调用 getReportData")
			http.Error(w, "unexpected", http.StatusInternalServerError)
		},
		handleResultPath: acceptHandler(t, 801),
	})

	res, stats := mustPlan(t, reportSyncConfig(), mokaClient, []mokabackend.EhrApplication{testApp(801, "甲")}, nil, map[string]int{}, nil, nil)

	if len(res.creates) != 1 || asString(res.creates[0].Fields["姓名"]) != "甲" {
		t.Fatalf("应按通过记录新建基础字段行, got %v", res.creates)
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
// Moka 侧列标题（申请/推荐时间/用人部门回复时间/最终总分/匹配度等级-初），与飞书目标列名不同。
// 验证 mapReportColumns 定位三个组合键列的 dataIndex，并按 report_field_mapping 的 key（Moka 标题）
// 定位评分列 dataIndex、以 value（飞书列名）作为 colIndex 的键；「用人部门回复时间」不进评分列。
func TestMapReportColumns_BridgesMokaTitleToLarkColumn(t *testing.T) {
	headers := []mokabackend.ReportHeader{
		{DataIndex: "app", Title: "申请"},
		{DataIndex: "rec", Title: "推荐时间"},
		{DataIndex: "reply", Title: testReplyTitle},
		{DataIndex: "score", Title: "最终总分"},
		{DataIndex: "match", Title: "匹配度等级-初"},
	}

	keys, colIndex, err := mapReportColumns(context.Background(), headers, reportColumnsFixture())
	if err != nil {
		t.Fatalf("mapReportColumns 不应报错: %v", err)
	}
	if keys.app != "app" || keys.rec != "rec" || keys.reply != "reply" {
		t.Fatalf("组合键列 dataIndex: got=%+v want={app rec reply}", keys)
	}
	if got := colIndex[testReplyTitle]; got != "" {
		t.Fatalf("%q 应作为键列处理、不进入评分列: %v", testReplyTitle, colIndex)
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

// TestMapReportColumns_MissingKeyColumnErrors 验证报表缺少任一组合键列时返回 error（供逐表跳过）。
func TestMapReportColumns_MissingKeyColumnErrors(t *testing.T) {
	cases := map[string][]mokabackend.ReportHeader{
		"缺申请":       {{DataIndex: "rec", Title: "推荐时间"}, {DataIndex: "reply", Title: testReplyTitle}, {DataIndex: "score", Title: "最终总分"}},
		"缺推荐时间":     {{DataIndex: "app", Title: "申请"}, {DataIndex: "reply", Title: testReplyTitle}, {DataIndex: "score", Title: "最终总分"}},
		"缺用人部门回复时间": {{DataIndex: "app", Title: "申请"}, {DataIndex: "rec", Title: "推荐时间"}, {DataIndex: "score", Title: "最终总分"}},
	}
	for name, headers := range cases {
		if _, _, err := mapReportColumns(context.Background(), headers, reportColumnsFixture()); err == nil {
			t.Fatalf("%s 时应返回 error", name)
		}
	}
}

// TestMapReportColumns_MissingSourceColumnSkipped 验证某个评分列的 Moka 源标题在报表中缺失时
// 仅跳过该列（记录 warn），其余列正常映射，不阻断整轮。
func TestMapReportColumns_MissingSourceColumnSkipped(t *testing.T) {
	headers := []mokabackend.ReportHeader{
		{DataIndex: "app", Title: "申请"},
		{DataIndex: "rec", Title: "推荐时间"},
		{DataIndex: "reply", Title: testReplyTitle},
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
	if cols.recLarkCol != testRecCol {
		t.Fatalf("未配置「推荐时间」时应回退默认列 %q, got %q", testRecCol, cols.recLarkCol)
	}

	cases := []struct{ title, dataIndex string }{
		{"匹配度等级-初", "m1"},
		{"匹配度等级-中", "m2"},
		{"匹配度等级-高", "m3"},
	}
	for _, c := range cases {
		headers := []mokabackend.ReportHeader{
			{DataIndex: "app", Title: "申请"},
			{DataIndex: "rec", Title: "推荐时间"},
			{DataIndex: "reply", Title: testReplyTitle},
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
		{DataIndex: "rec", Title: "推荐时间"},
		{DataIndex: "reply", Title: testReplyTitle},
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
