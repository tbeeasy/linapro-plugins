// 本文件覆盖回调处理编排：幂等落库、员工回填、来源拒绝、事件类型分发（打卡流水 / 员工入职 / 其他）、
// 身份解析降级、Redis 降级与超时。
//
// 落库、队列与入职处理都用窄接口替身注入，不连数据库、不连 Redis，可单独运行且顺序无关。
package flowingest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/onboard"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// fakeStore 是 flowStore 的内存替身：按 record_id 去重，保留首次写入的行，只回填 emp_id=0 的行。
type fakeStore struct {
	mu sync.Mutex
	// rows 是已落库的流水，键为 record_id。
	rows map[string]*flowRecord
	// saves 统计落库尝试次数（含被幂等挡掉的重复事件）。
	saves int
	// blockOnCtx 为 true 时阻塞到 ctx 结束，用来验证超时行为。
	blockOnCtx bool
	// err 非空时直接返回该错误。
	err error
}

// Save 实现 flowStore 的幂等写入与员工回填语义。
func (s *fakeStore) Save(ctx context.Context, flow *flowRecord) (saveResult, error) {
	s.mu.Lock()
	if s.blockOnCtx {
		s.mu.Unlock()
		<-ctx.Done()
		return saveResult{}, ctx.Err()
	}
	s.saves++
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return saveResult{}, err
	}
	defer s.mu.Unlock()
	if s.rows == nil {
		s.rows = make(map[string]*flowRecord, 1)
	}
	existing, ok := s.rows[flow.RecordID]
	if !ok {
		copied := *flow
		s.rows[flow.RecordID] = &copied
		return saveResult{Inserted: true}, nil
	}
	if existing.EmpID == 0 && flow.EmpID > 0 {
		existing.EmpID, existing.TenantID = flow.EmpID, flow.TenantID
		return saveResult{Backfilled: true}, nil
	}
	return saveResult{}, nil
}

// row 返回已落库的流水；不存在时返回 nil。
func (s *fakeStore) row(recordID string) *flowRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rows[recordID]
}

// fakeQueue 是 PendingQueue 的替身，记录入队标记。
type fakeQueue struct {
	mu sync.Mutex
	// markers 是收到的待归属标记。
	markers []pendingq.Marker
	// err 非空时入队失败，模拟 Redis 不可用。
	err error
}

// Enqueue 记录标记或返回注入的错误。
func (q *fakeQueue) Enqueue(_ context.Context, marker pendingq.Marker) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	q.markers = append(q.markers, marker)
	return nil
}

// fakeOnboard 是 OnboardSubmitter 的替身，记录收到的入职事件。
type fakeOnboard struct {
	mu sync.Mutex
	// events 是收到的入职事件。
	events []onboard.Event
}

// Submit 记录一次入职事件。
func (o *fakeOnboard) Submit(_ context.Context, ev onboard.Event) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, ev)
}

// flowBody 构造一条 schema 2.0 的打卡事件回调请求体。
func flowBody(recordID, checkTime string, flowType int, comment string) string {
	return fmt.Sprintf(`{
		"schema": "2.0",
		"header": {
			"event_id": "evt-%s",
			"token": "token-a",
			"create_time": "1763427600000",
			"event_type": "attendance.user_flow.created_v1",
			"tenant_key": "tenant-key",
			"app_id": "cli_a94972d0dc385bca"
		},
		"event": {
			"record_id": %q,
			"employee_id": "6916a8a8",
			"employee_no": "GZ000029",
			"check_time": %q,
			"type": %d,
			"is_field": false,
			"is_wifi": true,
			"ssid": "office",
			"bssid": "aa:bb:cc:dd:ee:ff",
			"location_name": "广东省广州市天河区",
			"latitude": 0,
			"longitude": 0,
			"photo_urls": [],
			"comment": %q,
			"risk_result": ""
		}
	}`, recordID, recordID, checkTime, flowType, comment)
}

// staticResolver 返回固定员工，err 非空时返回错误。
func staticResolver(emp *empcap.Employee, err error) EmpResolver {
	return func(_ context.Context, _, _ string) (*empcap.Employee, error) {
		return emp, err
	}
}

// newTestService 构造带替身的接入服务；入职处理用一个不关心的替身。
func newTestService(store *fakeStore, queue PendingQueue, resolveEmp EmpResolver) Service {
	return newOnboardTestService(store, queue, resolveEmp, &fakeOnboard{})
}

// newOnboardTestService 构造接入服务并注入给定的入职处理替身。
func newOnboardTestService(store *fakeStore, queue PendingQueue, resolveEmp EmpResolver, ob *fakeOnboard) Service {
	return newService([]larkcfg.App{testApps()["cli_a94972d0dc385bca"]}, queue, resolveEmp, store, ob)
}

// TestHandleDuplicateEventIsIdempotent 校验同一 record_id 重推三次只落一行，且不改写已有行。
func TestHandleDuplicateEventIsIdempotent(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{}
	svc := newTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))

	first, err := svc.Handle(context.Background(), []byte(flowBody("rec-1", "1763427600", 0, "第一次")))
	if err != nil {
		t.Fatalf("首次处理失败：%v", err)
	}
	if first.Duplicated {
		t.Fatal("首次落库不应标记为重复")
	}
	for i := range 2 {
		// 重推时会带上不同的备注，用来证明已有行不会被改写。
		again, err := svc.Handle(context.Background(), []byte(flowBody("rec-1", "1763427600", 0, "重推")))
		if err != nil {
			t.Fatalf("第 %d 次重推处理失败：%v", i+2, err)
		}
		if !again.Duplicated {
			t.Fatalf("第 %d 次重推应标记为重复", i+2)
		}
	}
	if store.saves != 3 {
		t.Fatalf("落库尝试次数期望 3，实际 %d", store.saves)
	}
	if len(store.rows) != 1 {
		t.Fatalf("流水表期望只有 1 行，实际 %d 行", len(store.rows))
	}
	if row := store.row("rec-1"); row == nil || row.Comment != "第一次" {
		t.Fatalf("已有行被改写：%+v", row)
	}
}

// TestHandleRejectsBadToken 校验 token 不匹配时既不落库也不入队。
func TestHandleRejectsBadToken(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{}
	svc := newTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))

	body := `{"schema":"2.0","header":{"token":"wrong","event_type":"attendance.user_flow.created_v1",` +
		`"app_id":"cli_a94972d0dc385bca"},"event":{"record_id":"rec-2","check_time":"1763427600"}}`
	_, err := svc.Handle(context.Background(), []byte(body))
	if !bizerr.Is(err, CodeTokenMismatch) {
		t.Fatalf("期望 %v，实际 %v", CodeTokenMismatch, err)
	}
	if store.saves != 0 || len(queue.markers) != 0 {
		t.Fatalf("校验失败不应产生副作用：落库 %d 次、入队 %d 条", store.saves, len(queue.markers))
	}
}

// TestHandleRejectsUnknownApp 校验未知 app_id 被拒绝并告警。
func TestHandleRejectsUnknownApp(t *testing.T) {
	store := &fakeStore{}
	svc := newTestService(store, &fakeQueue{}, staticResolver(nil, nil))

	body := `{"schema":"2.0","header":{"token":"token-a","event_type":"attendance.user_flow.created_v1",` +
		`"app_id":"cli_unknown"},"event":{"record_id":"rec-3","check_time":"1763427600"}}`
	_, err := svc.Handle(context.Background(), []byte(body))
	if !bizerr.Is(err, CodeUnknownApp) {
		t.Fatalf("期望 %v，实际 %v", CodeUnknownApp, err)
	}
	if store.saves != 0 {
		t.Fatalf("未知应用不应落库，实际落库 %d 次", store.saves)
	}
}

// TestHandleIgnoresOtherEventTypes 校验未处理的事件类型正常忽略：不落库、不入队、不交给入职处理，也不报错。
func TestHandleIgnoresOtherEventTypes(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{}
	ob := &fakeOnboard{}
	svc := newOnboardTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil), ob)

	body := `{"schema":"2.0","header":{"token":"token-a","event_type":"attendance.user_task.created_v1",` +
		`"app_id":"cli_a94972d0dc385bca"},"event":{"record_id":"rec-4","check_time":"1763427600"}}`
	outcome, err := svc.Handle(context.Background(), []byte(body))
	if err != nil {
		t.Fatalf("非订阅事件应正常忽略，实际返回错误：%v", err)
	}
	if !outcome.Ignored {
		t.Fatal("期望标记为已忽略")
	}
	if store.saves != 0 || len(queue.markers) != 0 || len(ob.events) != 0 {
		t.Fatalf("忽略的事件不应产生副作用：落库 %d 次、入队 %d 条、入职 %d 条",
			store.saves, len(queue.markers), len(ob.events))
	}
}

// TestHandleDispatchesUserCreated 用员工入职事件 fixture 校验分发：交给入职处理、立即返回成功，
// 不落流水、不入队（同步与预建都在入职处理的后台协程里）。
func TestHandleDispatchesUserCreated(t *testing.T) {
	var (
		store = &fakeStore{}
		queue = &fakeQueue{}
		ob    = &fakeOnboard{}
		svc   = newOnboardTestService(store, queue, staticResolver(nil, nil), ob)
	)
	outcome, err := svc.Handle(context.Background(), userCreatedFixture(t))
	if err != nil {
		t.Fatalf("员工入职事件不应返回错误：%v", err)
	}
	if !outcome.Onboarding || outcome.Ignored {
		t.Fatalf("期望标记为已交给入职处理，实际 %+v", outcome)
	}
	want := onboard.Event{
		EventID:    "5e3702a84e847582be8db7fb73283c02",
		AppID:      "cli_a94972d0dc385bca",
		OpenID:     "ou_7dab8a3d3cdcc9da365777c7ad535d62",
		UserID:     "8a7b6c5d",
		EmployeeNo: "HG009999",
		Name:       "测试新人",
	}
	if len(ob.events) != 1 || ob.events[0] != want {
		t.Fatalf("入职处理收到的事件不符，期望 %+v，实际 %+v", want, ob.events)
	}
	if store.saves != 0 || len(queue.markers) != 0 {
		t.Fatalf("员工入职事件不应落流水或入队：落库 %d 次、入队 %d 条", store.saves, len(queue.markers))
	}
}

// TestHandleUserCreatedRejectsBadToken 校验员工入职事件同样走验签：token 不匹配时返回错误、不交给入职处理。
func TestHandleUserCreatedRejectsBadToken(t *testing.T) {
	ob := &fakeOnboard{}
	svc := newOnboardTestService(&fakeStore{}, &fakeQueue{}, staticResolver(nil, nil), ob)

	body := strings.Replace(string(userCreatedFixture(t)), `"token": "token-a"`, `"token": "wrong"`, 1)
	_, err := svc.Handle(context.Background(), []byte(body))
	if !bizerr.Is(err, CodeTokenMismatch) {
		t.Fatalf("期望 %v，实际 %v", CodeTokenMismatch, err)
	}
	if len(ob.events) != 0 {
		t.Fatalf("验签失败不应交给入职处理，实际 %+v", ob.events)
	}
}

// TestHandleUserCreatedRejectsBadEvent 校验员工入职事件体字段类型不对时返回解析错误、不交给入职处理。
func TestHandleUserCreatedRejectsBadEvent(t *testing.T) {
	ob := &fakeOnboard{}
	svc := newOnboardTestService(&fakeStore{}, &fakeQueue{}, staticResolver(nil, nil), ob)

	body := `{"schema":"2.0","header":{"token":"token-a","event_type":"contact.user.created_v3",` +
		`"app_id":"cli_a94972d0dc385bca"},"event":{"object":"not-an-object"}}`
	_, err := svc.Handle(context.Background(), []byte(body))
	if !bizerr.Is(err, CodeInvalidCallback) {
		t.Fatalf("期望 %v，实际 %v", CodeInvalidCallback, err)
	}
	if len(ob.events) != 0 {
		t.Fatalf("事件体非法不应交给入职处理，实际 %+v", ob.events)
	}
}

// TestHandleStoresUnresolvedEmployee 校验身份解析不到时仍落库、emp_id 落 0 且不入队，
// 并按原因区分回调结果：查不到此人返回失败等飞书重推，目录不可用返回成功（design D3）。
func TestHandleStoresUnresolvedEmployee(t *testing.T) {
	cases := []struct {
		name      string
		resolver  EmpResolver
		wantRetry bool
	}{
		{name: "身份未注册", resolver: staticResolver(nil, bizerr.NewCode(empcap.CodeEmployeeNotFound)), wantRetry: true},
		{name: "解析结果为空", resolver: staticResolver(nil, nil), wantRetry: true},
		{name: "员工服务未绑定", resolver: staticResolver(nil, bizerr.NewCode(empcap.CodeServiceUnbound))},
		{name: "查询报错", resolver: staticResolver(nil, errors.New("数据库连接被拒绝"))},
		{name: "员工目录未就绪", resolver: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			queue := &fakeQueue{}
			svc := newTestService(store, queue, tc.resolver)

			outcome, err := svc.Handle(context.Background(),
				[]byte(flowBody("rec-5", "1763427600", 0, "")))
			if tc.wantRetry {
				if !bizerr.Is(err, CodeEmployeeUnresolved) {
					t.Fatalf("查不到此人应返回 %v 让飞书重推，实际 %v", CodeEmployeeUnresolved, err)
				}
			} else {
				if err != nil {
					t.Fatalf("员工目录不可用不应让飞书重推，实际返回错误：%v", err)
				}
				if outcome.EmpID != 0 {
					t.Fatalf("emp_id 期望 0，实际 %d", outcome.EmpID)
				}
			}
			row := store.row("rec-5")
			if row == nil {
				t.Fatal("身份解析失败时流水仍然必须落库")
			}
			if row.EmpID != 0 || row.TenantID != 0 {
				t.Fatalf("落库的 emp_id/tenant_id 期望 0/0，实际 %d/%d", row.EmpID, row.TenantID)
			}
			if row.LarkUserID != "6916a8a8" {
				t.Fatalf("应保留飞书 user_id 供回填，实际 %q", row.LarkUserID)
			}
			if len(queue.markers) != 0 {
				t.Fatalf("身份未解析不应入队，实际入队 %d 条", len(queue.markers))
			}
		})
	}
}

// TestHandleBackfillsEmployeeOnRetry 校验新人场景：首次推送查不到人返回失败，员工同步后的重推
// 回填 emp_id / tenant_id 并入队；回填后再重推不改动已有员工（design D3）。
func TestHandleBackfillsEmployeeOnRetry(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{}
	var resolved *empcap.Employee
	resolver := func(_ context.Context, _, _ string) (*empcap.Employee, error) {
		if resolved == nil {
			return nil, bizerr.NewCode(empcap.CodeEmployeeNotFound)
		}
		return resolved, nil
	}
	svc := newTestService(store, queue, resolver)
	body := []byte(flowBody("rec-9", "1763427600", 0, ""))

	if _, err := svc.Handle(context.Background(), body); !bizerr.Is(err, CodeEmployeeUnresolved) {
		t.Fatalf("首次推送应返回 %v，实际 %v", CodeEmployeeUnresolved, err)
	}
	if row := store.row("rec-9"); row == nil || row.EmpID != 0 {
		t.Fatalf("首次推送应落库且 emp_id=0：%+v", row)
	}

	// 员工同步把新人录入后，飞书重推同一事件。
	resolved = &empcap.Employee{EmpID: 42, TenantID: 1}
	outcome, err := svc.Handle(context.Background(), body)
	if err != nil {
		t.Fatalf("员工同步后的重推应成功，实际 %v", err)
	}
	if !outcome.Duplicated || !outcome.Backfilled {
		t.Fatalf("重推应标记为重复且已回填：%+v", outcome)
	}
	if row := store.row("rec-9"); row.EmpID != 42 || row.TenantID != 1 {
		t.Fatalf("回填后 emp_id/tenant_id 期望 42/1，实际 %d/%d", row.EmpID, row.TenantID)
	}
	if len(queue.markers) != 1 || queue.markers[0].EmpID != 42 {
		t.Fatalf("回填后应入队 1 条该员工的标记，实际 %+v", queue.markers)
	}

	// 解析结果变了（例如身份被改绑），已有员工的行也不能被覆盖。
	resolved = &empcap.Employee{EmpID: 99, TenantID: 2}
	again, err := svc.Handle(context.Background(), body)
	if err != nil {
		t.Fatalf("再次重推应成功，实际 %v", err)
	}
	if again.Backfilled {
		t.Fatal("已有员工的行不应再次回填")
	}
	if row := store.row("rec-9"); row.EmpID != 42 || row.TenantID != 1 {
		t.Fatalf("已有员工被覆盖：%d/%d", row.EmpID, row.TenantID)
	}
}

// TestHandleSucceedsWhenQueueFails 校验 Redis 不可用时只降级、不影响回调成功（design D15）。
func TestHandleSucceedsWhenQueueFails(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{err: errors.New("redis 连接被拒绝")}
	svc := newTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))

	outcome, err := svc.Handle(context.Background(), []byte(flowBody("rec-6", "1763427600", 0, "")))
	if err != nil {
		t.Fatalf("Redis 失败不应影响回调成功，实际返回错误：%v", err)
	}
	if outcome.RecordID != "rec-6" || outcome.EmpID != 42 {
		t.Fatalf("处理结果不正确：%+v", outcome)
	}
	if store.row("rec-6") == nil {
		t.Fatal("Redis 失败时流水仍必须落库")
	}
}

// TestHandleEnqueuesPendingMarker 校验落库成功后投出正确的待归属标记。
func TestHandleEnqueuesPendingMarker(t *testing.T) {
	store := &fakeStore{}
	queue := &fakeQueue{}
	svc := newTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))

	if _, err := svc.Handle(context.Background(), []byte(flowBody("rec-7", "1763427600", 0, ""))); err != nil {
		t.Fatalf("处理失败：%v", err)
	}
	if len(queue.markers) != 1 {
		t.Fatalf("期望入队 1 条标记，实际 %d 条", len(queue.markers))
	}
	marker := queue.markers[0]
	if marker.AppID != "cli_a94972d0dc385bca" || marker.TenantID != 1 || marker.EmpID != 42 || marker.LarkUserID != "6916a8a8" {
		t.Fatalf("标记内容不正确：%+v", marker)
	}
	// 1763427600 = 2025-11-18 09:00:00 +08:00，本地时区下考勤日应为当天。
	if want := time.Unix(1763427600, 0).Format("2006-01-02"); marker.WorkDate != want {
		t.Fatalf("考勤日期望 %s，实际 %s", want, marker.WorkDate)
	}
}

// TestHandleReplacementFlowUsesCheckTimeDate 校验飞书原生补卡（type=2）按 check_time 定位考勤日（任务 6.5，design D8）：
// 补卡审批通过时（事件到达是现在）补的是 7 天前的卡，落库的打卡时间与待归属标记的考勤日都必须是 7 天前，
// 不能按事件到达时间记成今天，否则归属 worker 会去查错的那一天的 user_tasks。
func TestHandleReplacementFlowUsesCheckTimeDate(t *testing.T) {
	var (
		store     = &fakeStore{}
		queue     = &fakeQueue{}
		svc       = newTestService(store, queue, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))
		checkedAt = time.Now().AddDate(0, 0, -7).Truncate(time.Second)
	)
	body := flowBody("rec-remedy", strconv.FormatInt(checkedAt.Unix(), 10), 2, "补卡")
	if _, err := svc.Handle(context.Background(), []byte(body)); err != nil {
		t.Fatalf("处理补卡流水失败：%v", err)
	}
	row := store.row("rec-remedy")
	if row == nil || row.FlowType != 2 || !row.CheckTime.Equal(checkedAt) {
		t.Fatalf("补卡流水应原样落库 type=2、打卡时间为被补的时间，实际 %+v", row)
	}
	if len(queue.markers) != 1 {
		t.Fatalf("补卡流水应入队 1 条标记，实际 %d 条", len(queue.markers))
	}
	if want := checkedAt.Format("2006-01-02"); queue.markers[0].WorkDate != want {
		t.Fatalf("补卡标记的考勤日应为被补的那天 %s（7 天前），实际 %s", want, queue.markers[0].WorkDate)
	}
}

// TestHandleTimeoutReturnsTimeoutCode 校验落库超时返回超时错误码，让飞书重推。
func TestHandleTimeoutReturnsTimeoutCode(t *testing.T) {
	store := &fakeStore{blockOnCtx: true}
	svc := newTestService(store, &fakeQueue{}, staticResolver(&empcap.Employee{EmpID: 42, TenantID: 1}, nil))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := svc.Handle(ctx, []byte(flowBody("rec-8", "1763427600", 0, "")))
	if !bizerr.Is(err, CodeCallbackTimeout) {
		t.Fatalf("期望 %v，实际 %v", CodeCallbackTimeout, err)
	}
}

// TestHandleSurfacesURLVerification 校验 URL 校验请求只带 challenge 返回给调用方，不写数据、不触发入职处理。
func TestHandleSurfacesURLVerification(t *testing.T) {
	store := &fakeStore{}
	ob := &fakeOnboard{}
	svc := newOnboardTestService(store, &fakeQueue{}, staticResolver(nil, nil), ob)

	outcome, err := svc.Handle(context.Background(),
		[]byte(`{"type":"url_verification","challenge":"abc"}`))
	if err != nil {
		t.Fatalf("URL 校验不应失败：%v", err)
	}
	if !outcome.URLVerification || outcome.Challenge != "abc" {
		t.Fatalf("URL 校验结果不正确：%+v", outcome)
	}
	if store.saves != 0 || len(ob.events) != 0 {
		t.Fatalf("URL 校验不应写任何数据，实际落库 %d 次、入职 %d 条", store.saves, len(ob.events))
	}
}
