// interview_sync_test.go 验证需求2「面试状态同步」的关键行为：
//   - 组合键工具（compositeKey/roundKey/normalizeID）按 applicationId+groupInterviewId 建索引，
//     并兼容 Bitable 数字列回读的科学计数法；任一段为空时不可定位。
//   - syncUnarchived 路径一：未归档候选人逐条面试 upsert，已应约视频面试补视频链接，
//     已取消判未应约且不写未应约原因（存量值保持不动）；同轮次多面试官各自成行；缺 groupInterviewId 的面试跳过；
//     招聘HR 取 basicInfo.owner 工号经 Persons 旁路写入；工作室/项目组/具体部门按面试前最近一次推荐写入，
//     匹配不到不清空、命中行已有值只补空（FB-9/FB-10）。
//   - syncArchived 路径二：已归档候选人仅更新是否应约，无匹配行时跳过。
//   - beijingYesterdayRange 生成北京时间「昨日0点~当前」范围。
//
// 测试自包含且顺序无关：每个测试自行构造 Moka HTTP 替身与配置，不依赖共享状态。

package job

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"lina-plugin-linapro-recruit-pipeline/backend/config"
	lark "linapro-lark-sdk/larkbitable"

	larkbitablesdk "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"

	mokabackend "linapro-moka-recruit/moka"
)

// defaultTestColumns 返回测试用的面试状态表列名集合。
func defaultTestColumns() interviewColumns {
	return interviewColumns{
		applicationID:    "申请ID",
		groupInterviewID: "groupInterviewId",
		interviewRound:   "面试轮次",
		candidateName:    "姓名",
		interviewType:    "面试方式",
		interviewTime:    "面试时间",
		interviewer:      "面试官",
		recruitHR:        "招聘HR",
		videoURL:         "视频面试链接",
		attendResult:     "是否应约",
	}
}

// testKeyCols 返回测试用的组合键列（applicationId + groupInterviewId）。
func testKeyCols(cols interviewColumns) []string {
	return []string{cols.applicationID, cols.groupInterviewID}
}

// testOpenIDResolver 是「多工号 → open_id 集合」解析替身（empcap 复数版的替身）：
// 每个工号映射到 ou_<工号>，未传工号返回空集合。面试官与招聘HR 共用。
func testOpenIDResolver(employeeNos []string) []string {
	ids := make([]string, 0, len(employeeNos))
	for _, no := range employeeNos {
		if no != "" {
			ids = append(ids, "ou_"+no)
		}
	}
	return ids
}

// TestNormalizeID 验证 applicationId 值归一化：整数字符串、科学计数法、空值。
func TestNormalizeID(t *testing.T) {
	cases := map[string]string{
		"425436988":      "425436988",
		"4.25436988e+08": "425436988",
		"  123  ":        "123",
		"":               "",
		"abc":            "abc",
	}
	for in, want := range cases {
		if got := normalizeID(in); got != want {
			t.Errorf("normalizeID(%q)=%q want %q", in, got, want)
		}
	}
}

// TestCompositeKey 验证组合键两段都做数值归一化；任一段为空时返回空串（不可定位）。
func TestCompositeKey(t *testing.T) {
	if k1, k2 := compositeKey("425436988", "46298861"), compositeKey("4.25436988e+08", " 4.6298861e+07 "); k1 != k2 {
		t.Fatalf("组合键应一致: %q vs %q", k1, k2)
	}
	if compositeKey("425436988", "46298861") == compositeKey("425436988", "46298862") {
		t.Fatal("不同 groupInterviewId 的组合键不应相同")
	}
	if k := compositeKey("425436988", ""); k != "" {
		t.Fatalf("groupInterviewId 为空应返回空串, got %q", k)
	}
	if k := compositeKey("", "46298861"); k != "" {
		t.Fatalf("applicationId 为空应返回空串, got %q", k)
	}
}

// TestRoundKey 验证面试条目组合键：与表内回读值同口径；groupInterviewId 缺失时返回空串。
func TestRoundKey(t *testing.T) {
	if got, want := roundKey(123, mokabackend.InterviewRound{GroupInterviewID: 1001}), compositeKey("123", "1001"); got != want {
		t.Fatalf("roundKey: got %q want %q", got, want)
	}
	if got := roundKey(123, mokabackend.InterviewRound{RoundName: "初试"}); got != "" {
		t.Fatalf("缺 groupInterviewId 应返回空串, got %q", got)
	}
}

// TestBuildExistingRows_CompositeKey 验证按 applicationId+groupInterviewId 组合键投影现有记录：
// 科学计数法归一化、同轮次不同 groupInterviewId 各自成键、任一键列为空的行被跳过。
func TestBuildExistingRows_CompositeKey(t *testing.T) {
	existing := map[string]lark.ExistingRecord{
		"rec1": {Fields: lark.Row{"申请ID": "425436988", "groupInterviewId": "1001", "面试轮次": "一面"}},
		"rec2": {Fields: lark.Row{"申请ID": "4.25436988e+08", "groupInterviewId": "1002", "面试轮次": "一面"}},
		"rec3": {Fields: lark.Row{"申请ID": "425436988", "groupInterviewId": "", "面试轮次": "复试"}}, // 应跳过
	}
	cols := defaultTestColumns()
	rows := buildExistingRows(existing, func(f lark.Row) string {
		return compositeKey(f[cols.applicationID], f[cols.groupInterviewID])
	})
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[compositeKey("425436988", "1001")].recordID != "rec1" {
		t.Errorf("1001 行索引错误: %v", rows)
	}
	if rows[compositeKey("425436988", "1002")].recordID != "rec2" {
		t.Errorf("1002 行索引错误(科学计数法归一化失败): %v", rows)
	}
}

// TestBeijingYesterdayRange 验证时间范围以北京时间昨日0点为下界、当前时刻为上界，
// 并序列化为 UTC 的 Zulu 格式（末尾字面量 Z），这是 Moka 服务端唯一接受的写法。
func TestBeijingYesterdayRange(t *testing.T) {
	now := time.Date(2026, 8, 27, 10, 30, 0, 0, time.UTC)
	startTime := yesterdayStartInBeijing(now)
	start, end := formatMokaTimeRange(startTime, now)
	// 北京时间昨日 0 点 2026-08-26T00:00+08:00 == UTC 2026-08-25T16:00:00Z。
	if start != "2026-08-25T16:00:00.000Z" {
		t.Fatalf("start: got %q want 2026-08-25T16:00:00.000Z", start)
	}
	// end 为 now（UTC 10:30），直接以 Z 结尾。
	if end != "2026-08-27T10:30:00.000Z" {
		t.Fatalf("end: got %q want 2026-08-27T10:30:00.000Z", end)
	}
}

// mokaEhrServer 构造一个 Moka HTTP 替身，按 archived 请求参数返回不同的 ehrApplications 响应，
// 并对 interview-information 返回给定的视频链接响应。captureVideo 捕获视频接口请求体。
func mokaEhrServer(t *testing.T, unarchivedResp, archivedResp, videoResp string, captureVideo *string) *mokabackend.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api-platform/v2/data/ehrApplications":
			if strings.Contains(string(body), `"archived":true`) {
				_, _ = w.Write([]byte(archivedResp))
			} else {
				_, _ = w.Write([]byte(unarchivedResp))
			}
		case "/api-platform/v1/interview/interview-information":
			if captureVideo != nil {
				*captureVideo = string(body)
			}
			_, _ = w.Write([]byte(videoResp))
		default:
			t.Errorf("unexpected moka path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return mokabackend.NewClient(srv.URL, mokabackend.NewBasicAuth(mokabackend.BasicCredential{APIKey: "k"}))
}

// TestSyncUnarchived_CreatesAndUpdatesWithVideoAndAttend 验证路径一：
//   - 已命中组合键的面试走 update；未命中的走 create（补齐 applicationId+groupInterviewId 键列与面试轮次列）。
//   - 已应约视频面试且 interviewInfo 内链接为空时，调 interview-information 补视频链接。
//   - 已取消面试写未应约，且不写未应约原因列（即便候选人带归档原因）。
//   - 招聘HR 取 basicInfo.owner.employeeId（为空回退 number），同一申请的全部面试行写同一 open_id。
func TestSyncUnarchived_CreatesAndUpdatesWithVideoAndAttend(t *testing.T) {
	// 候选人 A(123，owner 工号 HR01)：初试=已应约视频面试(链接空,需补)；复试=已取消(未应约)。
	// 候选人 B(456，owner 只有 number=HR02)：初试=已应约现场面试(不调视频接口)。
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":123,"name":"张三","archived":false,"archiveReasons":"候选人时间冲突","owner":{"name":"HR甲","employeeId":"HR01","number":"HR01"}},
		 "interviewInfo":[
			{"groupInterviewId":1001,"round":1,"roundName":"初试","interviewType":"视频面试","status":"未结束","startTime":1706522400000,"intervieweeVideoUrl":"","interviewerFeedbacks":[{"interviewer":{"name":"面试官甲","employeeId":"GZ000060"}}]},
			{"groupInterviewId":1002,"round":2,"roundName":"复试","interviewType":"现场面试","status":"已取消","startTime":1706608800000,"intervieweeVideoUrl":"","interviewerFeedbacks":[{"interviewer":{"name":"面试官乙","employeeId":"GZ000061"}}]}
		 ]},
		{"basicInfo":{"applicationId":456,"name":"李四","archived":false,"owner":{"name":"HR乙","employeeId":"","number":"HR02"}},
		 "interviewInfo":[
			{"groupInterviewId":2001,"round":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":"","interviewerFeedbacks":[{"interviewer":{"name":"面试官丙","employeeId":"GZ000070"}},{"interviewer":{"name":"面试官丁","employeeId":"GZ000071"}}]}
		 ]}
	]}`
	const videoResp = `{"code":0,"success":true,"msg":"成功","data":[
		{"applicationId":123,"entities":[{"id":9,"round":1,"roundName":"初试","startTime":1706522400000,"intervieweeVideoUrl":"https://v.example.com/a"}]}
	]}`
	var gotVideoBody string
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, videoResp, &gotVideoBody)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	// 现有行：A 的初试（1001）已存在（业务列为空，故走 update），其余未命中（走 create）。
	existingRows := map[string]existingRow{
		compositeKey("123", "1001"): {recordID: "recA1", fields: lark.Row{"申请ID": "123", "groupInterviewId": "1001"}},
	}

	creates, updates, _, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), map[string]int{}, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}

	// 视频接口只应查 applicationId 123（B 是现场面试，A 复试未应约）。
	if !strings.Contains(gotVideoBody, `"applicationIds":[123]`) {
		t.Fatalf("interview-information 请求体应只含 123: %q", gotVideoBody)
	}
	if !strings.Contains(gotVideoBody, `"email":"admin@example.com"`) {
		t.Fatalf("interview-information 请求体应含 operatorEmail: %q", gotVideoBody)
	}

	// update：A 的初试。补齐了视频链接、已应约、面试轮次。
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	u := updates[0]
	if u.RecordID != "recA1" {
		t.Fatalf("update recordID: got %q want recA1", u.RecordID)
	}
	if u.Fields["是否应约"] != attendResultYes {
		t.Errorf("A初试应为已应约: %q", u.Fields["是否应约"])
	}
	if u.Fields["视频面试链接"] != "https://v.example.com/a" {
		t.Errorf("A初试视频链接应补齐: %q", u.Fields["视频面试链接"])
	}
	if u.Fields["面试方式"] != "视频面试" {
		t.Errorf("A初试面试方式: %q", u.Fields["面试方式"])
	}
	if u.Fields["面试轮次"] != "初试" {
		t.Errorf("A初试面试轮次应作为业务列写入: %q", u.Fields["面试轮次"])
	}
	if u.Fields["姓名"] != "张三" {
		t.Errorf("A初试候选人姓名应回写: %q", u.Fields["姓名"])
	}
	// 键列在更新时被跳过。
	if _, ok := u.Fields["groupInterviewId"]; ok {
		t.Errorf("键列不应出现在更新中: %v", u.Fields)
	}
	// 面试官、招聘HR 是人员列：不进 Fields，而是经 Persons 旁路携带已解析的 open_id 集合。
	if _, ok := u.Fields["面试官"]; ok {
		t.Errorf("面试官人员列不应进入 Fields: %v", u.Fields)
	}
	if _, ok := u.Fields["招聘HR"]; ok {
		t.Errorf("招聘HR 人员列不应进入 Fields: %v", u.Fields)
	}
	wantA1 := map[string][]string{"面试官": {"ou_GZ000060"}, "招聘HR": {"ou_HR01"}}
	if !reflect.DeepEqual(u.Persons, wantA1) {
		t.Errorf("A初试人员列旁路: got %v want %v", u.Persons, wantA1)
	}

	// create：A 复试（未应约，带归档原因）、B 初试（已应约现场）。共 2 条。
	if len(creates) != 2 {
		t.Fatalf("expected 2 creates, got %d", len(creates))
	}
	byGroup := map[string]lark.CreateOp{}
	for _, c := range creates {
		byGroup[asString(c.Fields["申请ID"])+"/"+asString(c.Fields["groupInterviewId"])] = c
	}
	aFushi, ok := byGroup["123/1002"]
	if !ok {
		t.Fatalf("缺少 A 复试(1002) create 行: %+v", creates)
	}
	if aFushi.Fields["面试轮次"] != "复试" {
		t.Errorf("A复试面试轮次: %q", aFushi.Fields["面试轮次"])
	}
	if aFushi.Fields["是否应约"] != attendResultNo {
		t.Errorf("A复试应为未应约: %q", aFushi.Fields["是否应约"])
	}
	if _, ok := aFushi.Fields["未应约原因"]; ok {
		t.Errorf("A复试不应再写未应约原因列: %v", aFushi.Fields)
	}
	if ids := aFushi.Persons["招聘HR"]; !reflect.DeepEqual(ids, []string{"ou_HR01"}) {
		t.Errorf("同一申请的每条面试行都应写同一招聘HR: %v", aFushi.Persons)
	}
	bChushi, ok := byGroup["456/2001"]
	if !ok {
		t.Fatalf("缺少 B 初试(2001) create 行: %+v", creates)
	}
	if bChushi.Fields["是否应约"] != attendResultYes {
		t.Errorf("B初试应为已应约: %q", bChushi.Fields["是否应约"])
	}
	if bChushi.Fields["姓名"] != "李四" {
		t.Errorf("B初试候选人姓名应回写: %q", bChushi.Fields["姓名"])
	}
	// 多面试官：两个工号解析出的 open_id 集合经 Persons 旁路写入同一多人字段；
	// owner.employeeId 为空时招聘HR 回退 owner.number。
	wantB := map[string][]string{"面试官": {"ou_GZ000070", "ou_GZ000071"}, "招聘HR": {"ou_HR02"}}
	if !reflect.DeepEqual(bChushi.Persons, wantB) {
		t.Errorf("B初试人员列旁路: got %v want %v", bChushi.Persons, wantB)
	}
}

// TestSyncUnarchived_SameRoundMultipleInterviewers 复现原问题：同一申请两名面试官各面一场「一面」，
// 轮次名相同、groupInterviewId 不同。旧口径（applicationId+轮次）只会留一行、互相覆盖；
// 新口径应各自成行、各写各的面试官。另有一条缺 groupInterviewId 的面试应被跳过。
func TestSyncUnarchived_SameRoundMultipleInterviewers(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":841789506,"name":"王五","archived":false},
		 "interviewInfo":[
			{"groupInterviewId":46298861,"round":1,"roundName":"部门一面（中）","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"interviewerFeedbacks":[{"interviewer":{"name":"甲","employeeId":"GZ01"}}]},
			{"groupInterviewId":46298862,"round":1,"roundName":"部门一面（中）","interviewType":"现场面试","status":"已结束","startTime":1706526000000,"interviewerFeedbacks":[{"interviewer":{"name":"乙","employeeId":"GZ02"}}]},
			{"round":2,"roundName":"复试","interviewType":"现场面试","status":"未结束","startTime":1706608800000}
		 ]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	// 表内已有第一场（46298861）且与本轮一致，第二场尚未写入。
	existingRows := map[string]existingRow{
		compositeKey("841789506", "46298861"): {
			recordID: "recG1",
			fields: lark.Row{
				"申请ID": "841789506", "groupInterviewId": "46298861", "面试轮次": "部门一面（中）",
				"面试方式": "现场面试", "面试时间": "1706522400000", "是否应约": attendResultYes,
				"姓名": "王五", "视频面试链接": "", "未应约原因": "",
			},
			personIDs: map[string][]string{"面试官": {"ou_GZ01"}},
		},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	creates, updates, frozen, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	// 第一场冻结、不被第二场覆盖；第二场新建；复试缺 groupInterviewId 跳过。
	if len(updates) != 0 || frozen != 1 {
		t.Fatalf("第一场应冻结且不被第二场覆盖, got updates=%+v frozen=%d", updates, frozen)
	}
	if len(creates) != 1 {
		t.Fatalf("应只新建第二场 1 行（缺 groupInterviewId 的复试跳过）, got %d: %+v", len(creates), creates)
	}
	c := creates[0]
	if c.Fields["groupInterviewId"] != "46298862" || c.Fields["面试轮次"] != "部门一面（中）" {
		t.Errorf("第二场新建行键列/轮次错误: %v", c.Fields)
	}
	if ids := c.Persons["面试官"]; !reflect.DeepEqual(ids, []string{"ou_GZ02"}) {
		t.Errorf("第二场应写自己的面试官: %v", c.Persons)
	}
}

// TestSyncUnarchived_VideoURLByInterviewID 验证视频链接按面试ID 对应：同轮次两场视频面试的
// entities[].id 分别等于各自 groupInterviewId 时各取各的链接；第三场面试ID 对应不上时
// 回退按 applicationId+轮次名 取链接。
func TestSyncUnarchived_VideoURLByInterviewID(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":900,"name":"赵六","archived":false},
		 "interviewInfo":[
			{"groupInterviewId":5001,"round":1,"roundName":"一面","interviewType":"视频面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":""},
			{"groupInterviewId":5002,"round":1,"roundName":"一面","interviewType":"视频面试","status":"已结束","startTime":1706526000000,"intervieweeVideoUrl":""},
			{"groupInterviewId":5003,"round":2,"roundName":"复试","interviewType":"视频面试","status":"已结束","startTime":1706608800000,"intervieweeVideoUrl":""}
		 ]}
	]}`
	const videoResp = `{"code":0,"success":true,"msg":"成功","data":[
		{"applicationId":900,"entities":[
			{"id":5001,"round":1,"roundName":"一面","intervieweeVideoUrl":"https://v.example.com/5001"},
			{"id":5002,"round":1,"roundName":"一面","intervieweeVideoUrl":"https://v.example.com/5002"},
			{"id":7777,"round":2,"roundName":"复试","intervieweeVideoUrl":"https://v.example.com/fushi"}
		]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, videoResp, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	creates, _, _, err := syncUnarchived(context.Background(), cfg, mc, map[string]existingRow{}, cols, testKeyCols(cols), map[string]int{}, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	got := map[string]any{}
	for _, c := range creates {
		got[asString(c.Fields["groupInterviewId"])] = c.Fields["视频面试链接"]
	}
	want := map[string]any{
		"5001": "https://v.example.com/5001",
		"5002": "https://v.example.com/5002",
		"5003": "https://v.example.com/fushi", // 面试ID 对应不上，回退轮次名
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("视频链接: got %v want %v", got, want)
	}
}

// TestSyncUnarchived_NonVideoDoesNotCallVideoAPI 验证已应约但非视频面试时不调用视频接口。
func TestSyncUnarchived_NonVideoDoesNotCallVideoAPI(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":789,"name":"王五","archived":false},
		 "interviewInfo":[{"groupInterviewId":3001,"round":1,"roundName":"初试","interviewType":"电话面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":""}]}
	]}`
	videoCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api-platform/v1/interview/interview-information" {
			videoCalled = true
		}
		if r.URL.Path == "/api-platform/v2/data/ehrApplications" {
			_, _ = w.Write([]byte(unarchived))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	mc := mokabackend.NewClient(srv.URL, mokabackend.NewBasicAuth(mokabackend.BasicCredential{APIKey: "k"}))

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	creates, _, _, err := syncUnarchived(context.Background(), cfg, mc, map[string]existingRow{}, cols, testKeyCols(cols), map[string]int{}, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if videoCalled {
		t.Fatal("电话面试不应调用 interview-information")
	}
	if len(creates) != 1 || creates[0].Fields["视频面试链接"] != "" {
		t.Fatalf("电话面试视频链接应为空: %+v", creates)
	}
}

// TestSyncArchived_OnlyUpdatesAttend 验证路径二：已归档候选人仅更新是否应约（带归档原因也不写
// 未应约原因列），命中组合键才更新，无匹配行跳过，且不产生新建行、不写招聘HR。
func TestSyncArchived_OnlyUpdatesAttend(t *testing.T) {
	const archived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":123,"name":"张三","archived":true,"archiveReasons":{"name":"候选人放弃"},"owner":{"employeeId":"HR01"}},
		 "interviewInfo":[
			{"groupInterviewId":1001,"round":1,"roundName":"初试","interviewType":"视频面试","status":"已取消","startTime":1706522400000,"intervieweeVideoUrl":""},
			{"groupInterviewId":1003,"round":2,"roundName":"终试","interviewType":"现场面试","status":"已结束","startTime":1706608800000,"intervieweeVideoUrl":""}
		 ]}
	]}`
	mc := mokaEhrServer(t, `{"code":200,"msg":"success","data":[]}`, archived, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021}
	cols := defaultTestColumns()
	// 只有初试（1001）有匹配行；终试（1003）无匹配行应跳过、不新建。
	existingRows := map[string]existingRow{
		compositeKey("123", "1001"): {recordID: "recArch1", fields: lark.Row{"申请ID": "123", "groupInterviewId": "1001", "面试轮次": "初试"}},
	}

	updates, _, err := syncArchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), map[string]int{})
	if err != nil {
		t.Fatalf("syncArchived: %v", err)
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update (只有初试匹配), got %d", len(updates))
	}
	u := updates[0]
	if u.RecordID != "recArch1" {
		t.Fatalf("recordID: got %q want recArch1", u.RecordID)
	}
	if u.Fields["是否应约"] != attendResultNo {
		t.Errorf("初试已取消应为未应约: %q", u.Fields["是否应约"])
	}
	if want := (lark.WriteRow{"是否应约": attendResultNo}); !reflect.DeepEqual(u.Fields, want) {
		t.Errorf("路径二应只更新是否应约一列: got %v want %v", u.Fields, want)
	}
	if len(u.Persons) != 0 {
		t.Errorf("路径二不应写人员列: %v", u.Persons)
	}
}

// TestSyncUnarchived_NoChangeFreezes 验证路径一命中现有行且全部待写列（含日期、姓名、轮次、是否应约、
// 视频链接、招聘HR）经比对均相等时冻结，不产出更新。
func TestSyncUnarchived_NoChangeFreezes(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":456,"name":"李四","archived":false,"owner":{"employeeId":"HR02"}},
		 "interviewInfo":[{"groupInterviewId":2001,"round":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":""}]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	// 现有行与本轮 desired 完全一致：面试时间以科学计数法回读（飞书数字型日期），
	// groupInterviewId 以科学计数法回读（飞书数字列）。
	existingRows := map[string]existingRow{
		compositeKey("456", "2.001e+03"): {
			recordID: "recB1",
			fields: lark.Row{
				"申请ID": "456", "groupInterviewId": "2.001e+03", "面试轮次": "初试", "面试方式": "现场面试",
				"面试时间": "1.7065224e+12", "是否应约": attendResultYes, "姓名": "李四",
				"视频面试链接": "", "未应约原因": "",
			},
			personIDs: map[string][]string{"招聘HR": {"ou_HR02"}},
		},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	creates, updates, frozen, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(creates) != 0 || len(updates) != 0 || frozen != 1 {
		t.Fatalf("全列相等（含日期科学计数法等价）应冻结, got creates=%d updates=%d frozen=%d", len(creates), len(updates), frozen)
	}
}

// TestSyncUnarchived_RecruitHRChangeUpdates 验证招聘HR 变更（归属人换人）时只产出招聘HR 人员列更新。
func TestSyncUnarchived_RecruitHRChangeUpdates(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":456,"name":"李四","archived":false,"owner":{"employeeId":"HR03"}},
		 "interviewInfo":[{"groupInterviewId":2001,"round":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":""}]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	existingRows := map[string]existingRow{
		compositeKey("456", "2001"): {
			recordID: "recB1",
			fields: lark.Row{
				"申请ID": "456", "groupInterviewId": "2001", "面试轮次": "初试", "面试方式": "现场面试",
				"面试时间": "1706522400000", "是否应约": attendResultYes, "姓名": "李四",
				"视频面试链接": "", "未应约原因": "",
			},
			personIDs: map[string][]string{"招聘HR": {"ou_HR02"}},
		},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	_, updates, _, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(updates) != 1 {
		t.Fatalf("招聘HR 变更应产出 1 条更新, got %d", len(updates))
	}
	if len(updates[0].Fields) != 0 {
		t.Errorf("文本列无变化, Fields 应为空: %v", updates[0].Fields)
	}
	if want := map[string][]string{"招聘HR": {"ou_HR03"}}; !reflect.DeepEqual(updates[0].Persons, want) {
		t.Errorf("应只更新招聘HR 人员列: got %v want %v", updates[0].Persons, want)
	}
}

// TestSyncUnarchived_KeepsStoredUnattendReason 验证未应约原因列停写后：现有行该列残留旧值、
// 本轮已应约且其余列一致时冻结，不再产出清空该列的更新（改前会把该列写成空串）。
func TestSyncUnarchived_KeepsStoredUnattendReason(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":456,"name":"李四","archived":false},
		 "interviewInfo":[{"groupInterviewId":2001,"round":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":""}]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	// 现有行除未应约原因残留旧值外其余均与本轮一致。
	existingRows := map[string]existingRow{
		compositeKey("456", "2001"): {recordID: "recB1", fields: lark.Row{
			"申请ID": "456", "groupInterviewId": "2001", "面试轮次": "初试", "面试方式": "现场面试",
			"面试时间": "1706522400000", "是否应约": attendResultYes, "姓名": "李四",
			"视频面试链接": "", "未应约原因": "候选人放弃",
		}},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	creates, updates, frozen, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(creates) != 0 || len(updates) != 0 || frozen != 1 {
		t.Fatalf("未应约原因存量值不应触发更新, got creates=%d updates=%+v frozen=%d", len(creates), updates, frozen)
	}
}

// TestSyncUnarchived_InterviewerSetEquivalentFreezes 验证面试官人员列 open_id 集合等价
// （顺序无关、去重）时冻结，不产出人员列更新。
func TestSyncUnarchived_InterviewerSetEquivalentFreezes(t *testing.T) {
	const unarchived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":456,"name":"李四","archived":false},
		 "interviewInfo":[{"groupInterviewId":2001,"round":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":1706522400000,"intervieweeVideoUrl":"","interviewerFeedbacks":[{"interviewer":{"name":"甲","employeeId":"GZ70"}},{"interviewer":{"name":"乙","employeeId":"GZ71"}}]}]}
	]}`
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021, MokaOperatorEmail: "admin@example.com"}
	cols := defaultTestColumns()
	// 现有行业务列全一致，人员列回读 open_id 集合与本轮期望等价（顺序相反）。
	existingRows := map[string]existingRow{
		compositeKey("456", "2001"): {
			recordID: "recB1",
			fields: lark.Row{
				"申请ID": "456", "groupInterviewId": "2001", "面试轮次": "初试", "面试方式": "现场面试",
				"面试时间": "1706522400000", "是否应约": attendResultYes, "姓名": "李四",
				"视频面试链接": "", "未应约原因": "",
			},
			personIDs: map[string][]string{"面试官": {"ou_GZ71", "ou_GZ70"}},
		},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	creates, updates, frozen, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, nil)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(creates) != 0 || len(updates) != 0 || frozen != 1 {
		t.Fatalf("面试官 open_id 集合等价应冻结, got creates=%d updates=%d frozen=%d", len(creates), len(updates), frozen)
	}
}

// TestSyncArchived_FreezesWhenNoChange 验证路径二命中行是否应约无变化时冻结、不产出更新；
// 现有行未应约原因列的存量值不参与比对。
func TestSyncArchived_FreezesWhenNoChange(t *testing.T) {
	const archived = `{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":123,"name":"张三","archived":true,"archiveReasons":{"name":"候选人放弃"}},
		 "interviewInfo":[{"groupInterviewId":1001,"round":1,"roundName":"初试","interviewType":"视频面试","status":"已取消","startTime":1706522400000,"intervieweeVideoUrl":""}]}
	]}`
	mc := mokaEhrServer(t, `{"code":200,"msg":"success","data":[]}`, archived, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021}
	cols := defaultTestColumns()
	// 现有行是否应约已与本轮一致（未应约原因存的是与归档原因不同的旧值）→ 冻结。
	existingRows := map[string]existingRow{
		compositeKey("123", "1001"): {recordID: "recArch1", fields: lark.Row{
			"申请ID": "123", "groupInterviewId": "1001", "是否应约": attendResultNo, "未应约原因": "旧原因",
		}},
	}

	updates, frozen, err := syncArchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), map[string]int{})
	if err != nil {
		t.Fatalf("syncArchived: %v", err)
	}
	if len(updates) != 0 || frozen != 1 {
		t.Fatalf("是否应约无变化应冻结, got updates=%d frozen=%d", len(updates), frozen)
	}
}

// TestRunInterviewSync_MissingKeyColumns 验证 field_mapping 缺少组合键列时报错：
// 默认映射被显式置空 group_interview_id 时同样拦截。
func TestRunInterviewSync_MissingKeyColumns(t *testing.T) {
	cases := map[string]map[string]string{
		"缺全部键列":                {"name": "候选人"},
		"缺 group_interview_id": {config.FieldKeyApplicationID: "applicationId", config.FieldKeyInterviewRound: "面试轮次"},
	}
	for name, mapping := range cases {
		cfg := &config.Config{InterviewStageID: 105021, FieldMapping: mapping}
		err := RunInterviewSync(context.Background(), cfg, nil)
		if err == nil {
			t.Fatalf("%s: 缺少组合键列应返回 error", name)
		}
		if !strings.Contains(err.Error(), "group_interview_id") {
			t.Fatalf("%s: error 应提示缺少组合键列: %v", name, err)
		}
	}
}

// TestResolveEmployeeNos 验证工号解析的降级：无工号或解析器缺失时返回 nil，不调用解析器。
func TestResolveEmployeeNos(t *testing.T) {
	if got := resolveEmployeeNos([]string{"GZ01"}, testOpenIDResolver); !reflect.DeepEqual(got, []string{"ou_GZ01"}) {
		t.Fatalf("应解析为 open_id: %v", got)
	}
	if got := resolveEmployeeNos(nil, testOpenIDResolver); got != nil {
		t.Errorf("无工号应返回 nil: %v", got)
	}
	if got := resolveEmployeeNos([]string{"GZ01"}, nil); got != nil {
		t.Errorf("解析器缺失应返回 nil: %v", got)
	}
}

// TestBuildRowPersons 验证一行人员列旁路的组装：面试官、招聘HR 各自写入；列未配置或
// open_id 为空的列跳过（不阻断其余列）；全部跳过时返回 nil。
func TestBuildRowPersons(t *testing.T) {
	cols := defaultTestColumns()
	got := buildRowPersons(cols, []string{"o1", "o2"}, []string{"h1"})
	if want := map[string][]string{"面试官": {"o1", "o2"}, "招聘HR": {"h1"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("两列都应写入: got %v want %v", got, want)
	}

	// 招聘HR 解析不到时只写面试官。
	if got := buildRowPersons(cols, []string{"o1"}, nil); !reflect.DeepEqual(got, map[string][]string{"面试官": {"o1"}}) {
		t.Errorf("招聘HR 为空应只写面试官: %v", got)
	}
	// 招聘HR 列未配置时不写该列。
	noHR := cols
	noHR.recruitHR = ""
	if got := buildRowPersons(noHR, nil, []string{"h1"}); got != nil {
		t.Errorf("招聘HR 列未配置且无面试官应返回 nil: %v", got)
	}
	// 全部为空返回 nil。
	if got := buildRowPersons(cols, nil, nil); got != nil {
		t.Errorf("全部为空应返回 nil: %v", got)
	}
}

// TestSyncUnarchived_WritesOrgColumns 验证路径一写入组织归属（FB-9）：一个申请两次推荐（9/1、10/1）、四场面试：
//   - 9/10、9/20 新建行写 9/1 的三列，10/20 新建行写 10/1 的三列（10/1 具体部门为空则不写该列）；
//   - 8/20 面试早于全部推荐，命中现有行（工作室存量值「旧值」）时更新不含工作室列，存量值不被清空。
func TestSyncUnarchived_WritesOrgColumns(t *testing.T) {
	unarchived := fmt.Sprintf(`{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":123,"name":"张三","archived":false},
		 "interviewInfo":[
			{"groupInterviewId":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":%d},
			{"groupInterviewId":2,"roundName":"复试","interviewType":"现场面试","status":"已结束","startTime":%d},
			{"groupInterviewId":3,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":%d},
			{"groupInterviewId":4,"roundName":"预约","interviewType":"现场面试","status":"已结束","startTime":%d}
		 ]}
	]}`, bjMs(9, 10), bjMs(9, 20), bjMs(10, 20), bjMs(8, 20))
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021}
	cols := defaultTestColumns()
	cols.studio, cols.projectGroup, cols.department = "工作室", "项目组", "具体部门"
	orgIdx := orgIndex{"123": {
		{recommendedMs: bjMs(9, 1), values: map[string]string{"工作室": "室A", "项目组": "组A", "具体部门": "部A"}},
		{recommendedMs: bjMs(10, 1), values: map[string]string{"工作室": "室B", "项目组": "组B"}},
	}}
	existingRows := map[string]existingRow{
		compositeKey("123", "4"): {recordID: "rec4", fields: lark.Row{"申请ID": "123", "groupInterviewId": "4", "工作室": "旧值"}},
	}

	creates, updates, _, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), map[string]int{}, testOpenIDResolver, orgIdx)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(creates) != 3 {
		t.Fatalf("expected 3 creates, got %d", len(creates))
	}
	want := map[string][3]string{
		"1": {"室A", "组A", "部A"},
		"2": {"室A", "组A", "部A"},
		"3": {"室B", "组B", ""},
	}
	for _, c := range creates {
		gid := asString(c.Fields["groupInterviewId"])
		w, ok := want[gid]
		if !ok {
			t.Fatalf("unexpected create groupInterviewId=%q", gid)
		}
		for i, col := range orgTestCols {
			v, has := c.Fields[col]
			if w[i] == "" {
				if has {
					t.Errorf("面试 %s 的 %s 应不写入, got %v", gid, col, v)
				}
				continue
			}
			if asString(v) != w[i] {
				t.Errorf("面试 %s 的 %s: got %v want %s", gid, col, v, w[i])
			}
		}
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(updates))
	}
	for _, col := range orgTestCols {
		if _, has := updates[0].Fields[col]; has {
			t.Fatalf("早于全部推荐的面试不应写 %s（存量值保持不变）: %v", col, updates[0].Fields)
		}
	}
}

// TestSyncUnarchived_OrgColumnsOnlyFillBlanks 验证组织归属只补空（FB-10）：
//   - 命中行「工作室」已有人工值、「项目组」「具体部门」为空 → 更新只含后两列，工作室保持人工值；
//   - 三列均已有值（与报表不同）且其余列一致 → 该行冻结，不覆盖人工值。
//
// 改前（按差异更新）两行都会把工作室改写为报表值，本测试失败。
func TestSyncUnarchived_OrgColumnsOnlyFillBlanks(t *testing.T) {
	ms1, ms2 := bjMs(12, 10), bjMs(12, 11)
	unarchived := fmt.Sprintf(`{"code":200,"msg":"success","data":[
		{"basicInfo":{"applicationId":123,"name":"张三","archived":false},
		 "interviewInfo":[
			{"groupInterviewId":1,"roundName":"初试","interviewType":"现场面试","status":"已结束","startTime":%d},
			{"groupInterviewId":2,"roundName":"复试","interviewType":"现场面试","status":"已结束","startTime":%d}
		 ]}
	]}`, ms1, ms2)
	mc := mokaEhrServer(t, unarchived, `{"code":200,"msg":"success","data":[]}`, `{"code":0,"data":[]}`, nil)

	cfg := &config.Config{InterviewStageID: 105021}
	cols := defaultTestColumns()
	cols.studio, cols.projectGroup, cols.department = "工作室", "项目组", "具体部门"
	orgIdx := orgIndex{"123": {
		{recommendedMs: bjMs(12, 9), values: map[string]string{"工作室": "室C", "项目组": "组C", "具体部门": "部C"}},
	}}
	base := func(gid, round string, ms int64) lark.Row {
		return lark.Row{
			"申请ID": "123", "groupInterviewId": gid, "姓名": "张三", "面试轮次": round,
			"面试方式": "现场面试", "面试时间": strconv.FormatInt(ms, 10), "是否应约": "已应约",
		}
	}
	row1 := base("1", "初试", ms1)
	row1["工作室"] = "人工室"
	row2 := base("2", "复试", ms2)
	row2["工作室"], row2["项目组"], row2["具体部门"] = "人工室", "人工组", "人工部"
	existingRows := map[string]existingRow{
		compositeKey("123", "1"): {recordID: "rec1", fields: row1},
		compositeKey("123", "2"): {recordID: "rec2", fields: row2},
	}
	fieldTypes := map[string]int{"面试时间": larkbitablesdk.TypeDateTime}

	creates, updates, frozen, err := syncUnarchived(context.Background(), cfg, mc, existingRows, cols, testKeyCols(cols), fieldTypes, testOpenIDResolver, orgIdx)
	if err != nil {
		t.Fatalf("syncUnarchived: %v", err)
	}
	if len(creates) != 0 || len(updates) != 1 || frozen != 1 {
		t.Fatalf("expected 0 create / 1 update / 1 frozen, got %d / %d / %d: %+v", len(creates), len(updates), frozen, updates)
	}
	upd := updates[0]
	if upd.RecordID != "rec1" {
		t.Fatalf("应只更新 rec1, got %s", upd.RecordID)
	}
	if _, has := upd.Fields["工作室"]; has {
		t.Fatalf("已有人工值的工作室不应被覆盖: %v", upd.Fields)
	}
	if asString(upd.Fields["项目组"]) != "组C" || asString(upd.Fields["具体部门"]) != "部C" || len(upd.Fields) != 2 {
		t.Fatalf("应只补写项目组、具体部门: %v", upd.Fields)
	}
}
