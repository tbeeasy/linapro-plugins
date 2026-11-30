// 本文件测试 application.go 的应聘记录接口：ehrApplications 请求组装与容错解析
// （含 jobInfo 岗位信息投影）、推进阶段、面试信息与处理结果查询（含 stageIdList 透传）。
// 全部使用 httptest 替身，不依赖真实网络。

package moka

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// TestEhrApplications_Success 验证只传阶段时请求体仅含 stageIds，并解析 basicInfo 身份与阶段字段。
func TestEhrApplications_Success(t *testing.T) {
	// 文档中 ehrApplications 响应的最小形态。
	const resp = `{"code":200,"msg":"success","data":[{"basicInfo":{"applicationId":425436988,"candidateId":425830771,"name":"张三","stage":{"id":410012144,"name":"待入职","type":102}}}]}`
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(_ string, b []byte) { gotBody = b })

	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{StageIDs: []int64{105019}})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	if string(gotBody) != `{"stageIds":[105019]}` {
		t.Fatalf("request body: got %q", string(gotBody))
	}
	if len(apps) != 1 {
		t.Fatalf("expected 1 application, got %d", len(apps))
	}
	bi := apps[0].BasicInfo
	if bi.ApplicationID != 425436988 || bi.CandidateID != 425830771 || bi.Name != "张三" {
		t.Fatalf("basicInfo mismatch: %+v", bi)
	}
	if bi.Stage.ID != 410012144 || bi.Stage.Type != 102 {
		t.Fatalf("stage mismatch: %+v", bi.Stage)
	}
}

// TestEhrApplications_EmptyResult 验证阶段无候选人时返回空切片而非 error。
func TestEhrApplications_EmptyResult(t *testing.T) {
	const resp = `{"code":200,"msg":"success","data":[]}`
	c := newTestServer(t, http.StatusOK, resp, nil)
	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{StageIDs: []int64{999}})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	if len(apps) != 0 {
		t.Fatalf("expected empty slice, got %d", len(apps))
	}
}

// TestEhrApplications_ArchivedAndTimeRange 验证 archived 与更新时间范围过滤参数
// 透传到请求体，且 interviewInfo / archiveReasons 容错解析生效。
func TestEhrApplications_ArchivedAndTimeRange(t *testing.T) {
	const resp = `{"code":200,"msg":"success","data":[{"basicInfo":{"applicationId":123,"name":"张三","archived":true,"archiveReasons":{"name":"候选人放弃"}},"interviewInfo":[{"round":1,"roundName":"初试","interviewType":"视频面试","status":"已取消","startTime":1706522400000,"intervieweeVideoUrl":""}]}]}`
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(_ string, b []byte) { gotBody = b })

	archived := true
	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{
		StageIDs:          []int64{105021},
		Archived:          &archived,
		UpdateAtStartTime: "2026-08-26T00:00:00.000+08:00",
		UpdateAtEndTime:   "2026-08-27T10:00:00.000+08:00",
	})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	body := string(gotBody)
	for _, want := range []string{`"stageIds":[105021]`, `"archived":true`, `"updateAtStartTime":"2026-08-26T00:00:00.000+08:00"`, `"updateAtEndTime":"2026-08-27T10:00:00.000+08:00"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("request body missing %q, got %q", want, body)
		}
	}
	if len(apps) != 1 {
		t.Fatalf("expected 1 application, got %d", len(apps))
	}
	if got := apps[0].BasicInfo.ArchiveReasonName(); got != "候选人放弃" {
		t.Fatalf("archiveReasons object form: got %q want 候选人放弃", got)
	}
	rounds := apps[0].Rounds()
	if len(rounds) != 1 {
		t.Fatalf("expected 1 interview round, got %d", len(rounds))
	}
	if rounds[0].InterviewType != InterviewTypeVideo || rounds[0].Status != InterviewStatusCancelled {
		t.Fatalf("round parse mismatch: %+v", rounds[0])
	}
	if rounds[0].StartTime.String() != "1706522400000" {
		t.Fatalf("startTime: got %q", rounds[0].StartTime.String())
	}
}

// TestEhrApplications_ArchiveReasonsAsString 验证 archiveReasons 为纯字符串形态时的容错解析。
func TestEhrApplications_ArchiveReasonsAsString(t *testing.T) {
	const resp = `{"code":200,"msg":"success","data":[{"basicInfo":{"applicationId":1,"name":"李四","archiveReasons":"简历不匹配"},"interviewInfo":null}]}`
	c := newTestServer(t, http.StatusOK, resp, nil)
	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{StageIDs: []int64{1}})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	if got := apps[0].BasicInfo.ArchiveReasonName(); got != "简历不匹配" {
		t.Fatalf("archiveReasons string form: got %q want 简历不匹配", got)
	}
	if len(apps[0].Rounds()) != 0 {
		t.Fatalf("null interviewInfo should yield 0 rounds, got %d", len(apps[0].Rounds()))
	}
}

// TestEhrApplications_JobInfo 验证 jobInfo.title 与 jobRanksInfo[].name/type/level 的投影，
// level 为数字（生产实测）时以字符串保留。
func TestEhrApplications_JobInfo(t *testing.T) {
	const resp = `{"code":200,"msg":"success","data":[{"basicInfo":{"applicationId":411274410,"name":"张三"},"jobInfo":{"title":"消息1108","commitment":"全职","jobRanksInfo":[{"name":"初级","type":"类别1","level":1}]}}]}`
	c := newTestServer(t, http.StatusOK, resp, nil)

	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{StageIDs: []int64{105021}})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("expected 1 application, got %d", len(apps))
	}
	job := apps[0].JobInfo
	if job.Title != "消息1108" {
		t.Fatalf("jobInfo.title: got %q", job.Title)
	}
	if len(job.JobRanksInfo) != 1 {
		t.Fatalf("jobRanksInfo 长度: got %d want 1", len(job.JobRanksInfo))
	}
	rank := job.JobRanksInfo[0]
	if rank.Name != "初级" || rank.Type != "类别1" || rank.Level.String() != "1" {
		t.Fatalf("jobRanksInfo[0] 解析不符: %+v", rank)
	}
	if apps[0].BasicInfo.ApplicationID != 411274410 {
		t.Fatalf("basicInfo 应照常解析, got %+v", apps[0].BasicInfo)
	}
}

// TestEhrApplications_SourceType 验证 basicInfo.sourceType 的投影：文档为整数、实测也可能
// 是字符串，两种形态都保留原始取值；缺失或为 null 时为空串，不报错。
func TestEhrApplications_SourceType(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want string
	}{
		"数字形态":   {raw: `{"basicInfo":{"applicationId":1,"sourceName":"Boss直聘","sourceType":1}}`, want: "1"},
		"字符串形态":  {raw: `{"basicInfo":{"applicationId":1,"sourceName":"Boss直聘","sourceType":"2"}}`, want: "2"},
		"字段缺失":   {raw: `{"basicInfo":{"applicationId":1,"sourceName":"Boss直聘"}}`, want: ""},
		"为 null": {raw: `{"basicInfo":{"applicationId":1,"sourceName":"Boss直聘","sourceType":null}}`, want: ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var app EhrApplication
			if err := json.Unmarshal([]byte(c.raw), &app); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got := app.BasicInfo.SourceType.String(); got != c.want {
				t.Fatalf("sourceType: got %q want %q", got, c.want)
			}
			if app.BasicInfo.SourceName != "Boss直聘" {
				t.Fatalf("sourceName 应照常解析, got %q", app.BasicInfo.SourceName)
			}
		})
	}
}

// TestJobInfo_LevelAsString 验证 jobRanksInfo[].level 为字符串（文档形态）时同样可解析。
func TestJobInfo_LevelAsString(t *testing.T) {
	var app EhrApplication
	raw := `{"jobInfo":{"title":"后端工程师","jobRanksInfo":[{"name":"高级","type":"技术","level":"3"}]}}`
	if err := json.Unmarshal([]byte(raw), &app); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(app.JobInfo.JobRanksInfo) != 1 {
		t.Fatalf("jobRanksInfo 长度: got %d want 1", len(app.JobInfo.JobRanksInfo))
	}
	if got := app.JobInfo.JobRanksInfo[0].Level.String(); got != "3" {
		t.Fatalf("level 字符串形态: got %q want 3", got)
	}
}

// TestJobInfo_MissingOrNull 验证 jobInfo 缺失、为 null 或 jobRanksInfo 为 null/空数组时
// 不报错且 JobInfo 为零值语义，basicInfo 与 interviewInfo 照常解析。
func TestJobInfo_MissingOrNull(t *testing.T) {
	cases := map[string]string{
		"jobInfo 缺失":          `{"basicInfo":{"applicationId":1},"interviewInfo":{"round":1}}`,
		"jobInfo 为 null":      `{"basicInfo":{"applicationId":1},"jobInfo":null,"interviewInfo":{"round":1}}`,
		"jobRanksInfo 为 null": `{"basicInfo":{"applicationId":1},"jobInfo":{"jobRanksInfo":null},"interviewInfo":{"round":1}}`,
		"jobRanksInfo 为空数组":   `{"basicInfo":{"applicationId":1},"jobInfo":{"jobRanksInfo":[]},"interviewInfo":{"round":1}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			var app EhrApplication
			if err := json.Unmarshal([]byte(raw), &app); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if app.JobInfo.Title != "" || len(app.JobInfo.JobRanksInfo) != 0 {
				t.Fatalf("JobInfo 应为零值, got %+v", app.JobInfo)
			}
			if names := app.JobInfo.RankNames(); names != nil {
				t.Fatalf("无级别时 RankNames 应返回 nil, got %v", names)
			}
			if app.BasicInfo.ApplicationID != 1 || len(app.Rounds()) != 1 {
				t.Fatalf("basicInfo/interviewInfo 应照常解析, got %+v", app)
			}
		})
	}
}

// TestJobInfo_RankNames 验证级别名称按出现顺序去重并丢弃空名称。
func TestJobInfo_RankNames(t *testing.T) {
	job := JobInfo{JobRanksInfo: []JobRank{
		{Name: "初级"},
		{Name: " "},
		{Name: "中级"},
		{Name: "初级"},
		{Name: ""},
	}}
	want := []string{"初级", "中级"}
	if got := job.RankNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("RankNames: got %v want %v", got, want)
	}

	dupOnly := JobInfo{JobRanksInfo: []JobRank{{Name: "初级"}, {Name: ""}, {Name: "初级"}}}
	if got := dupOnly.RankNames(); !reflect.DeepEqual(got, []string{"初级"}) {
		t.Fatalf("同名级别夹空名称: got %v want [初级]", got)
	}

	allEmpty := JobInfo{JobRanksInfo: []JobRank{{Name: ""}, {Name: "  "}}}
	if got := allEmpty.RankNames(); got != nil {
		t.Fatalf("全为空名称时应返回 nil, got %v", got)
	}
}

// TestEhrApplications_GroupInterviewID 验证 interviewInfo 条目投影 groupInterviewId：
// 同轮次名的两条面试各自携带不同的 GroupInterviewID；缺失或 null 时为零值且不报错。
func TestEhrApplications_GroupInterviewID(t *testing.T) {
	const resp = `{"code":200,"msg":"success","data":[{"basicInfo":{"applicationId":841789506},"interviewInfo":[
		{"groupInterviewId":46298861,"roundName":"部门一面（中）"},
		{"groupInterviewId":46298862,"roundName":"部门一面（中）"},
		{"roundName":"复试"},
		{"groupInterviewId":null,"roundName":"终试"}
	]}]}`
	c := newTestServer(t, http.StatusOK, resp, nil)

	apps, err := c.EhrApplications(context.Background(), EhrApplicationsQuery{StageIDs: []int64{105021}})
	if err != nil {
		t.Fatalf("EhrApplications: %v", err)
	}
	var got []int64
	for _, r := range apps[0].Rounds() {
		got = append(got, r.GroupInterviewID)
	}
	if want := []int64{46298861, 46298862, 0, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("GroupInterviewID: got %v want %v", got, want)
	}
}

// TestGetInterviewInformation_SuccessCodeZero 验证 interview-information 接口
// 请求体透传 applicationIds+email，并从 entities 提取视频面试链接（code=0 为成功）。
func TestGetInterviewInformation_SuccessCodeZero(t *testing.T) {
	const resp = `{"code":0,"codeType":0,"success":true,"msg":"成功","data":[{"applicationId":123,"entities":[{"id":456,"round":16,"roundName":"初试","startTime":1706522400000,"intervieweeVideoUrl":"https://video.example.com/abc"}]}]}`
	var gotPath string
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(p string, b []byte) { gotPath = p; gotBody = b })

	infos, err := c.GetInterviewInformation(context.Background(), []int64{123}, "admin@example.com")
	if err != nil {
		t.Fatalf("GetInterviewInformation: %v", err)
	}
	if gotPath != "/api-platform/v1/interview/interview-information" {
		t.Fatalf("path: got %q", gotPath)
	}
	body := string(gotBody)
	if !strings.Contains(body, `"applicationIds":[123]`) || !strings.Contains(body, `"email":"admin@example.com"`) {
		t.Fatalf("request body mismatch: %q", body)
	}
	if len(infos) != 1 || len(infos[0].Entities) != 1 {
		t.Fatalf("expected 1 info with 1 entity, got %+v", infos)
	}
	if infos[0].Entities[0].IntervieweeVideoURL != "https://video.example.com/abc" {
		t.Fatalf("video url: got %q", infos[0].Entities[0].IntervieweeVideoURL)
	}
}

// TestGetInterviewInformation_EmptyIDsNoRequest 验证 applicationIds 为空时不发请求直接返回。
func TestGetInterviewInformation_EmptyIDsNoRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))

	infos, err := c.GetInterviewInformation(context.Background(), nil, "admin@example.com")
	if err != nil {
		t.Fatalf("GetInterviewInformation: %v", err)
	}
	if called {
		t.Fatal("expected no HTTP request for empty applicationIds")
	}
	if len(infos) != 0 {
		t.Fatalf("expected empty result, got %d", len(infos))
	}
}

// TestGetHandleResult_SuccessCodeZero 验证不传 stageIDs 时请求体只含 applicationIdList、
// 不含 stageIdList 键，并从 data 解析出 accept 处理结果与推荐时间（code=0 为成功）。
// handleTime 覆盖生产实测的字符串日期形态（文档另标为时间戳数字），确认不再导致整体解析失败。
func TestGetHandleResult_SuccessCodeZero(t *testing.T) {
	const resp = `{"code":0,"msg":"成功","data":[{"name":"张三","applicationId":820732412,"candidateId":111,"email":"hr@example.com","handleResult":"accept","handleTime":"2026-09-20 21:51:43","stageId":105019,"stageType":100,"recommendedTime":1787205886000},{"name":"张三","applicationId":820732412,"handleResult":"reject","handleTime":1787000000000,"recommendedTime":1787100000000}]}`
	var gotPath string
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(p string, b []byte) { gotPath = p; gotBody = b })

	results, err := c.GetHandleResult(context.Background(), []int64{820732412}, nil)
	if err != nil {
		t.Fatalf("GetHandleResult: %v", err)
	}
	if gotPath != "/api-platform/candidate/v1/get_handle_Result" {
		t.Fatalf("path: got %q", gotPath)
	}
	if string(gotBody) != `{"applicationIdList":[820732412]}` {
		t.Fatalf("request body: got %q", string(gotBody))
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].HandleResult != HandleResultAccept || results[0].RecommendedTime != 1787205886000 {
		t.Fatalf("accept result mismatch: %+v", results[0])
	}
	if results[0].ApplicationID != 820732412 || results[0].StageID != 105019 {
		t.Fatalf("applicationId/stageId: got %+v", results[0])
	}
	// handleTime 字符串形态原样保留，数字形态亦兼容。
	if got := results[0].HandleTime.String(); got != "2026-09-20 21:51:43" {
		t.Fatalf("handleTime 字符串形态: got %q", got)
	}
	if got := results[1].HandleTime.String(); got != "1787000000000" {
		t.Fatalf("handleTime 数字形态: got %q", got)
	}
}

// TestGetHandleResult_WithStageIDs 验证传入 stageIDs 时请求体同时携带
// applicationIdList 与 stageIdList，且 stageIdList 按传入顺序透传。
func TestGetHandleResult_WithStageIDs(t *testing.T) {
	const resp = `{"code":0,"msg":"成功","data":[]}`
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(_ string, b []byte) { gotBody = b })

	if _, err := c.GetHandleResult(context.Background(), []int64{411274410}, []int64{105020, 105021}); err != nil {
		t.Fatalf("GetHandleResult: %v", err)
	}
	if string(gotBody) != `{"applicationIdList":[411274410],"stageIdList":[105020,105021]}` {
		t.Fatalf("request body: got %q", string(gotBody))
	}
}

// TestGetHandleResult_EmptyStageIDsOmitsKey 验证 stageIDs 为空切片（非 nil）时同样不携带 stageIdList 键。
func TestGetHandleResult_EmptyStageIDsOmitsKey(t *testing.T) {
	const resp = `{"code":0,"msg":"成功","data":[]}`
	var gotBody []byte
	c := newTestServer(t, http.StatusOK, resp, func(_ string, b []byte) { gotBody = b })

	if _, err := c.GetHandleResult(context.Background(), []int64{1}, []int64{}); err != nil {
		t.Fatalf("GetHandleResult: %v", err)
	}
	if strings.Contains(string(gotBody), "stageIdList") {
		t.Fatalf("空 stageIDs 不应携带 stageIdList, got %q", string(gotBody))
	}
}

// TestGetHandleResult_BusinessError 验证非 0 业务 code 返回 error。
func TestGetHandleResult_BusinessError(t *testing.T) {
	const resp = `{"code":400001,"msg":"application not found","data":null}`
	c := newTestServer(t, http.StatusOK, resp, nil)
	if _, err := c.GetHandleResult(context.Background(), []int64{1}, nil); err == nil {
		t.Fatal("expected error on non-zero business code")
	}
}

// TestGetHandleResult_EmptyIDsNoRequest 验证 applicationIDs 为空时即使传了 stageIDs 也不发请求直接返回。
func TestGetHandleResult_EmptyIDsNoRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))

	results, err := c.GetHandleResult(context.Background(), []int64{}, []int64{105020})
	if err != nil {
		t.Fatalf("GetHandleResult: %v", err)
	}
	if called {
		t.Fatal("expected no HTTP request for empty applicationIDs")
	}
	if len(results) != 0 {
		t.Fatalf("expected empty result, got %d", len(results))
	}
}

// TestMoveApplicationStage_Success 验证推进阶段以无请求体的 PUT 调用，参数编码在查询串中。
func TestMoveApplicationStage_Success(t *testing.T) {
	var gotPath, gotQuery, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotMethod = r.Method
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, NewBasicAuth(BasicCredential{APIKey: "k"}))

	if err := c.MoveApplicationStage(context.Background(), 96, 4); err != nil {
		t.Fatalf("MoveApplicationStage: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Fatalf("method: got %q want PUT", gotMethod)
	}
	if gotPath != "/api-platform/v1/applications/move_application_stage" {
		t.Fatalf("path: got %q", gotPath)
	}
	if gotQuery != "applicationId=96&stageId=4" {
		t.Fatalf("query: got %q", gotQuery)
	}
}
