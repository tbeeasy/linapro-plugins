// 本文件覆盖事件回调的解析与来源校验：URL 校验、token 不匹配、未知应用、打卡流水缺 record_id、
// 员工入职事件的用户字段与补卡时间。
//
// 打卡事件直接打真实 payload 形状（见 docs/design/linapro-attend-verification-plan.md S4.5）；员工入职事件用
// testdata/contact_user_created_v3.json：外层按飞书事件 2.0 结构，event.object 的字段名与 contact/v3/users 接口
// 实测返回的用户对象一致（open_id / user_id / employee_no / name）。不连数据库、不调飞书接口，可单独运行且顺序无关。
package flowingest

import (
	"os"
	"testing"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
)

// testApps 返回一份两应用配置，供校验用例使用。
func testApps() map[string]larkcfg.App {
	return map[string]larkcfg.App{
		"cli_a94972d0dc385bca": {
			AppID:             "cli_a94972d0dc385bca",
			SecretKey:         "secret-a",
			VerificationToken: "token-a",
			Name:              "霍尔果斯",
		},
		"cli_aaa833f7727b1cfc": {
			AppID:             "cli_aaa833f7727b1cfc",
			SecretKey:         "secret-b",
			VerificationToken: "token-b",
			Name:              "星嘉",
		},
	}
}

// TestParseCallbackURLVerification 校验 URL 校验请求被识别为只回写 challenge。
func TestParseCallbackURLVerification(t *testing.T) {
	callback, err := parseCallback([]byte(`{"type":"url_verification","challenge":"abc","token":"token-a"}`))
	if err != nil {
		t.Fatalf("解析 URL 校验请求失败：%v", err)
	}
	if !callback.urlVerification {
		t.Fatal("期望识别为 URL 校验请求")
	}
	if callback.challenge != "abc" {
		t.Fatalf("challenge 期望 abc，实际 %q", callback.challenge)
	}
}

// TestParseCallbackRejectsInvalidBody 覆盖空请求体与非法 JSON 两种非法输入。
func TestParseCallbackRejectsInvalidBody(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "空请求体", body: ""},
		{name: "非法 JSON", body: `{`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCallback([]byte(tc.body))
			if err == nil {
				t.Fatal("期望解析失败")
			}
			if !bizerr.Is(err, CodeInvalidCallback) {
				t.Fatalf("期望 %v，实际 %v", CodeInvalidCallback, err)
			}
		})
	}
}

// TestFlowEventRequiresRecordID 校验打卡流水事件缺 record_id 或缺 event 时解析失败。
//
// record_id 检查放在验签之后、只对打卡流水生效：员工入职事件没有 record_id，不能在外层就拒掉。
func TestFlowEventRequiresRecordID(t *testing.T) {
	for _, body := range []string{
		`{"schema":"2.0","header":{"event_type":"attendance.user_flow.created_v1"},"event":{}}`,
		`{"schema":"2.0","header":{"event_type":"attendance.user_flow.created_v1"}}`,
	} {
		callback, err := parseCallback([]byte(body))
		if err != nil {
			t.Fatalf("外层结构合法时不应在解析阶段失败：%v", err)
		}
		if _, err = callback.flowEvent(); !bizerr.Is(err, CodeInvalidCallback) {
			t.Fatalf("请求体 %s 期望 %v，实际 %v", body, CodeInvalidCallback, err)
		}
	}
}

// TestUserCreatedParsesFixture 用员工入职事件 fixture 校验头部与用户字段的解析。
func TestUserCreatedParsesFixture(t *testing.T) {
	callback, err := parseCallback(userCreatedFixture(t))
	if err != nil {
		t.Fatalf("解析员工入职事件失败：%v", err)
	}
	if callback.urlVerification {
		t.Fatal("员工入职事件不应识别为 URL 校验")
	}
	if callback.header.EventType != eventTypeUserCreated || callback.header.AppID != "cli_a94972d0dc385bca" ||
		callback.header.Token != "token-a" {
		t.Fatalf("事件头部解析不正确：%+v", callback.header)
	}
	user, err := callback.userCreated()
	if err != nil {
		t.Fatalf("解析员工入职事件体失败：%v", err)
	}
	want := larkUser{
		OpenID:     "ou_7dab8a3d3cdcc9da365777c7ad535d62",
		UserID:     "8a7b6c5d",
		EmployeeNo: "HG009999",
		Name:       "测试新人",
	}
	if *user != want {
		t.Fatalf("用户字段解析不正确，期望 %+v，实际 %+v", want, *user)
	}
}

// userCreatedFixture 读取员工入职事件 fixture。
func userCreatedFixture(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/contact_user_created_v3.json")
	if err != nil {
		t.Fatalf("读取员工入职事件 fixture 失败：%v", err)
	}
	return body
}

// TestVerifyRejectsCallbacks 覆盖 token 不匹配、未知 app_id 与未配置 token 三种拒绝原因。
func TestVerifyRejectsCallbacks(t *testing.T) {
	apps := testApps()
	// 已配置应用但漏配 Verification Token：按失败关闭处理，不允许「没配 token 就放行」。
	apps["cli_empty_token"] = larkcfg.App{AppID: "cli_empty_token", SecretKey: "secret", VerificationToken: ""}

	cases := []struct {
		name     string
		header   eventHeader
		wantCode *bizerr.Code
	}{
		{
			name:     "token 不匹配",
			header:   eventHeader{AppID: "cli_a94972d0dc385bca", Token: "wrong-token"},
			wantCode: CodeTokenMismatch,
		},
		{
			name:     "未知 app_id",
			header:   eventHeader{AppID: "cli_unknown", Token: "token-a"},
			wantCode: CodeUnknownApp,
		},
		{
			name:     "已配置应用但 token 为空",
			header:   eventHeader{AppID: "cli_empty_token", Token: "any"},
			wantCode: CodeTokenMismatch,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (&parsedCallback{header: tc.header}).verify(apps)
			if err == nil {
				t.Fatal("期望校验失败")
			}
			if !bizerr.Is(err, tc.wantCode) {
				t.Fatalf("期望 %v，实际 %v", tc.wantCode, err)
			}
		})
	}
}

// TestVerifyAcceptsMatchingApp 确认正确的 app_id 与 token 能取到应用配置。
func TestVerifyAcceptsMatchingApp(t *testing.T) {
	app, err := (&parsedCallback{header: eventHeader{
		AppID: "cli_aaa833f7727b1cfc",
		Token: "token-b",
	}}).verify(testApps())
	if err != nil {
		t.Fatalf("期望校验通过，实际 %v", err)
	}
	if app.AppID != "cli_aaa833f7727b1cfc" || app.Name != "星嘉" {
		t.Fatalf("取到的应用不正确：%+v", app)
	}
}

// TestToRecordKeepsReplacementCheckTime 确认补卡流水（type=2）保留被补的打卡时间。
func TestToRecordKeepsReplacementCheckTime(t *testing.T) {
	event := &flowEvent{
		RecordID:   "7709339880119176460",
		EmployeeID: "6916a8a8",
		CheckTime:  "1763427600", // 2025-11-18 09:00:00 +08:00
		Type:       2,
		IsField:    true,
		IsWifi:     false,
		PhotoUrls:  []string{"https://example.com/a.jpg", "https://example.com/b.jpg"},
	}
	record, err := event.toRecord("cli_a94972d0dc385bca")
	if err != nil {
		t.Fatalf("转换流水失败：%v", err)
	}
	if record.FlowType != 2 {
		t.Fatalf("流水类型期望 2，实际 %d", record.FlowType)
	}
	if got := record.CheckTime.Unix(); got != 1763427600 {
		t.Fatalf("check_time 期望保留被补时间 1763427600，实际 %d", got)
	}
	if !record.IsField || record.IsWifi {
		t.Fatalf("外勤/Wi-Fi 标记不正确：is_field=%t is_wifi=%t", record.IsField, record.IsWifi)
	}
	if len(record.PhotoUrls) != 2 {
		t.Fatalf("照片地址期望 2 条，实际 %d 条", len(record.PhotoUrls))
	}
}

// TestToRecordRejectsBadCheckTime 覆盖非数字与空 check_time。
func TestToRecordRejectsBadCheckTime(t *testing.T) {
	for _, raw := range []string{"", "not-a-timestamp"} {
		event := &flowEvent{RecordID: "rec-1", CheckTime: raw}
		if _, err := event.toRecord("cli_a94972d0dc385bca"); !bizerr.Is(err, CodeInvalidCallback) {
			t.Fatalf("check_time=%q 期望 %v，实际 %v", raw, CodeInvalidCallback, err)
		}
	}
}
