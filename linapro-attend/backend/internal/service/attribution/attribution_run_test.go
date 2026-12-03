// 本文件覆盖一轮归属的编排：飞书与每日记录写入用替身，队列连真实本地 Redis。
//
// 队列键由 pendingq 内部固定，本包不能替换为随机键（不为测试扩大 pendingq 的导出面），
// 所以这里用独立的 db 10（pendingq 自己的集成测试用 db 9 + 随机键，开发环境用 db 0），
// 测试前后各清空一次队列；Redis 连不上时 t.Skip 并写明原因。
package attribution

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"lina-core/pkg/bizerr"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/redisconn"
	"lina-plugin-linapro-attend/backend/internal/service/larksvc"
)

// 集成测试连接参数。
const (
	// testRedisAddress 是本地开发 Redis 地址。
	testRedisAddress = "127.0.0.1:6379"
	// testRedisDB 是本包集成测试专用的逻辑库。
	testRedisDB = 10
	// testApp 是测试用飞书应用。
	testApp = "cli_test"
)

// larkCall 记录一次 user_tasks 调用的参数。
type larkCall struct {
	appID    string
	userIDs  []string
	from, to int
}

// fakeLark 是 larksvc.Service 的替身，只实现 QueryUserTasks；其余方法未被 worker 使用。
type fakeLark struct {
	larksvc.Service
	mu      sync.Mutex
	calls   []larkCall
	respond func(call larkCall) (*larkattend.UserTaskQueryResult, error)
}

// QueryUserTasks 记录调用并按 respond 返回；respond 为空时为每人返回一条打卡结果。
func (f *fakeLark) QueryUserTasks(_ context.Context, appID string, userIDs []string, from, to int) (*larkattend.UserTaskQueryResult, error) {
	call := larkCall{appID: appID, userIDs: append([]string(nil), userIDs...), from: from, to: to}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	if f.respond != nil {
		return f.respond(call)
	}
	return tasksFor(call), nil
}

// callCount 返回累计调用次数。
func (f *fakeLark) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// tasksFor 为每个被查询的人返回一条归属到 to 当天的打卡结果。
func tasksFor(call larkCall) *larkattend.UserTaskQueryResult {
	result := &larkattend.UserTaskQueryResult{}
	for _, userID := range call.userIDs {
		result.Tasks = append(result.Tasks, larkattend.UserTask{
			UserID: userID,
			Day:    call.to,
			Tasks:  []larkattend.UserTaskResult{{CheckInRecordID: "in-" + userID}},
		})
	}
	return result
}

// fakeWriter 是 DailyWriter 的替身：记录收到的员工，按 fail 决定哪些人写入失败。
type fakeWriter struct {
	mu       sync.Mutex
	subjects []Subject
	fail     func(subject Subject) error
}

// RefreshAttribution 记录并返回与 subjects 等长的结果。
func (f *fakeWriter) RefreshAttribution(_ context.Context, subjects []Subject) []error {
	f.mu.Lock()
	f.subjects = append(f.subjects, subjects...)
	f.mu.Unlock()
	errs := make([]error, len(subjects))
	for i, subject := range subjects {
		if f.fail != nil {
			errs[i] = f.fail(subject)
		}
	}
	return errs
}

// newTestQueue 连接本地 Redis db 10 并清空队列；连不上时失败（Redis 是硬依赖）。
func newTestQueue(t *testing.T) *pendingq.Queue {
	t.Helper()
	queue := newQueueAt(t, testRedisAddress, testRedisDB)
	ctx := context.Background()
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, probeErr := queue.FetchDue(probeCtx, time.Now(), 1); probeErr != nil {
		t.Fatalf("本地 Redis（%s db=%d）不可用：%v", testRedisAddress, testRedisDB, probeErr)
	}
	drainQueue(t, queue)
	t.Cleanup(func() { drainQueue(t, queue) })
	return queue
}

// newQueueAt 用指定地址的 Redis 连接池构造队列，用例结束时关闭连接池（连接惰性建立，构造本身不连 Redis）。
func newQueueAt(t *testing.T, address string, db int) *pendingq.Queue {
	t.Helper()
	client, err := redisconn.New(redisconn.Config{Address: address, DB: db})
	if err != nil {
		t.Fatalf("构造 Redis 连接池失败：%v", err)
	}
	t.Cleanup(func() {
		if closeErr := client.Close(context.Background()); closeErr != nil {
			t.Logf("关闭 Redis 连接池失败：%v", closeErr)
		}
	})
	queue, err := pendingq.New(client, pendingq.Config{TTL: time.Hour})
	if err != nil {
		t.Fatalf("构造队列失败：%v", err)
	}
	return queue
}

// drainQueue 清空队列中的全部标记（不论是否到期）。
func drainQueue(t *testing.T, queue *pendingq.Queue) {
	t.Helper()
	entries := queuedEntries(t, queue)
	if _, err := queue.RemoveUnchanged(context.Background(), entries); err != nil {
		t.Fatalf("清空测试队列失败：%v", err)
	}
}

// queuedEntries 读出队列中的全部标记（不论是否到期）。
func queuedEntries(t *testing.T, queue *pendingq.Queue) []pendingq.Entry {
	t.Helper()
	entries, err := queue.FetchDue(context.Background(), time.Now().Add(24*365*time.Hour), 10000)
	if err != nil {
		t.Fatalf("读取测试队列失败：%v", err)
	}
	return entries
}

// enqueueMarkers 入队 n 个同应用、同考勤日的员工，返回标记（emp_id 从 1 起，user_id 为 u<emp_id>）。
func enqueueMarkers(t *testing.T, queue *pendingq.Queue, n int, workDate string) []pendingq.Marker {
	t.Helper()
	markers := make([]pendingq.Marker, 0, n)
	for i := 1; i <= n; i++ {
		marker := pendingq.Marker{AppID: testApp, EmpID: int64(i), LarkUserID: "u" + strconv.Itoa(i), WorkDate: workDate}
		if err := queue.Enqueue(context.Background(), marker); err != nil {
			t.Fatalf("入队失败：%v", err)
		}
		markers = append(markers, marker)
	}
	return markers
}

// newTestWorker 构造 worker，时钟固定在 clock 指向的时刻。
func newTestWorker(queue *pendingq.Queue, lark *fakeLark, writer *fakeWriter, clock *time.Time) *serviceImpl {
	worker := newService(lark, queue, writer, Config{})
	worker.now = func() time.Time { return *clock }
	return worker
}

// readyClock 返回刚入队的标记都已到期的时刻。
func readyClock() time.Time {
	return time.Now().Add(pendingq.ReadyDelay + time.Second)
}

// TestRunMergesBurstIntoOneBatch 校验 5 秒内 40 人入队，到期后合并为 1 批、只调用 1 次 user_tasks，
// 日期区间为「前一天 ~ 打卡日」，每人收到自己的结果，处理完队列清空。
func TestRunMergesBurstIntoOneBatch(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	workDate := clock.Format(pendingq.WorkDateLayout)
	enqueueMarkers(t, queue, 40, workDate)
	var (
		lark   = &fakeLark{}
		writer = &fakeWriter{}
	)

	result := newTestWorker(queue, lark, writer, &clock).Run(context.Background())

	if result.Fetched != 40 || result.Batches != 1 || result.Succeeded != 40 {
		t.Fatalf("期望读到 40、1 批、成功 40，实际 %+v", result)
	}
	if lark.callCount() != 1 || len(lark.calls[0].userIDs) != 40 {
		t.Fatalf("40 人应只调用 1 次 user_tasks，实际调用 %d 次", lark.callCount())
	}
	from, to, _ := queryDateRange(workDate)
	if call := lark.calls[0]; call.appID != testApp || call.from != from || call.to != to {
		t.Fatalf("调用参数不符合预期：%+v", call)
	}
	if len(writer.subjects) != 40 {
		t.Fatalf("应写入 40 人，实际 %d", len(writer.subjects))
	}
	for _, subject := range writer.subjects {
		if len(subject.Tasks) != 1 || subject.Tasks[0].UserID != subject.Marker.LarkUserID {
			t.Fatalf("员工 %d 收到的结果不属于本人：%+v", subject.Marker.EmpID, subject.Tasks)
		}
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("处理成功后队列应清空，剩余 %d 条", len(left))
	}
}

// TestRunKeepsMarkerRefreshedDuringProcessing 校验处理期间同一员工又打卡（分数被刷新）时，
// 该标记不被删除，留到下一轮；其余标记正常删除。
func TestRunKeepsMarkerRefreshedDuringProcessing(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	markers := enqueueMarkers(t, queue, 3, clock.Format(pendingq.WorkDateLayout))
	refreshed := markers[1]
	lark := &fakeLark{respond: func(call larkCall) (*larkattend.UserTaskQueryResult, error) {
		// 模拟 worker 读到标记后、处理完之前的新打卡：入队会把分数刷成新的「当前时间 + 5 秒」。
		time.Sleep(5 * time.Millisecond)
		if err := queue.Enqueue(context.Background(), refreshed); err != nil {
			t.Errorf("模拟新打卡入队失败：%v", err)
		}
		return tasksFor(call), nil
	}}

	result := newTestWorker(queue, lark, &fakeWriter{}, &clock).Run(context.Background())

	if result.Succeeded != 3 {
		t.Fatalf("三人都应归属成功，实际 %+v", result)
	}
	left := queuedEntries(t, queue)
	if len(left) != 1 || left[0].Member != refreshed.String() {
		t.Fatalf("只应保留被刷新的标记 %s，实际 %+v", refreshed.String(), left)
	}
}

// TestRunPostponesFailedBatchAndRetriesWhenDue 校验 user_tasks 失败时整批按固定时长推迟，
// 推迟期间读不到，到期后再次被取到并处理成功。
func TestRunPostponesFailedBatchAndRetriesWhenDue(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	enqueueMarkers(t, queue, 3, clock.Format(pendingq.WorkDateLayout))
	failing := true
	lark := &fakeLark{respond: func(call larkCall) (*larkattend.UserTaskQueryResult, error) {
		if failing {
			return nil, &larkattend.FeishuError{Action: "attendance.user_tasks.query", Code: 99991400, Msg: "限流"}
		}
		return tasksFor(call), nil
	}}
	worker := newTestWorker(queue, lark, &fakeWriter{}, &clock)

	first := worker.Run(context.Background())
	if first.Failed != 3 || first.Postponed != 3 || first.Dropped != 0 {
		t.Fatalf("首轮应失败并推迟 3 条，实际 %+v", first)
	}
	for _, entry := range queuedEntries(t, queue) {
		if want := float64(clock.Add(pendingq.DefaultRetryDelay).UnixMilli()); entry.Score != want {
			t.Fatalf("推迟后的分数应为 now+%s=%v，实际 %v", pendingq.DefaultRetryDelay, want, entry.Score)
		}
	}

	// 推迟期间（未到期）不应被取到，也不调用飞书。
	clock = clock.Add(pendingq.DefaultRetryDelay - time.Second)
	if idle := worker.Run(context.Background()); idle.Fetched != 0 || lark.callCount() != 1 {
		t.Fatalf("推迟未到期时不应取到标记，实际 %+v，调用 %d 次", idle, lark.callCount())
	}

	// 到期后再次取到并成功。
	failing = false
	clock = clock.Add(time.Second)
	second := worker.Run(context.Background())
	if second.Fetched != 3 || second.Succeeded != 3 {
		t.Fatalf("推迟到期后应再次取到并成功 3 条，实际 %+v", second)
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("重试成功后队列应清空，剩余 %d 条", len(left))
	}
}

// TestRunPostponesOnlyFailedWriterSubjects 校验批内只有每日记录写入失败的人被推迟，其余人照常删除。
func TestRunPostponesOnlyFailedWriterSubjects(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	markers := enqueueMarkers(t, queue, 3, clock.Format(pendingq.WorkDateLayout))
	writer := &fakeWriter{fail: func(subject Subject) error {
		if subject.Marker.EmpID == 2 {
			return bizerr.NewCode(larksvc.CodeAppNotConfigured)
		}
		return nil
	}}

	result := newTestWorker(queue, &fakeLark{}, writer, &clock).Run(context.Background())

	if result.Succeeded != 2 || result.Failed != 1 || result.Postponed != 1 {
		t.Fatalf("期望成功 2、失败并推迟 1，实际 %+v", result)
	}
	left := queuedEntries(t, queue)
	if len(left) != 1 || left[0].Member != markers[1].String() {
		t.Fatalf("只应保留写入失败的员工 2，实际 %+v", left)
	}
}

// TestRunDropsSubjectTheWriterRefused 校验预建判定「这个人当天不应有记录」时移出标记、不推迟。
//
// 对应 design D22：归属发现缺行时调用按人预建，预建说不该建（不在考勤组、无需打卡、排到默认班次 "9"）
// 就丢掉标记——继续推迟只会每分钟重复一次注定失败的调用。
func TestRunDropsSubjectTheWriterRefused(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	markers := enqueueMarkers(t, queue, 3, clock.Format(pendingq.WorkDateLayout))
	writer := &fakeWriter{fail: func(subject Subject) error {
		if subject.Marker.EmpID == 2 {
			return ErrSubjectDropped
		}
		return nil
	}}

	result := newTestWorker(queue, &fakeLark{}, writer, &clock).Run(context.Background())

	if result.Succeeded != 2 || result.Dropped != 1 || result.Postponed != 0 {
		t.Fatalf("期望成功 2、移出 1、不推迟，实际 %+v", result)
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("移出的标记应删除，剩余 %d 条（%+v）", len(left), markers)
	}
}

// TestRunDropsRejectedUsers 校验飞书判为无效 / 无权限的 user_id 直接移出、不交给写入，其余人正常处理。
func TestRunDropsRejectedUsers(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	enqueueMarkers(t, queue, 3, clock.Format(pendingq.WorkDateLayout))
	lark := &fakeLark{respond: func(call larkCall) (*larkattend.UserTaskQueryResult, error) {
		result := tasksFor(larkCall{userIDs: []string{"u3"}, to: call.to})
		result.InvalidUserIDs = []string{"u1"}
		result.UnauthorizedUserIDs = []string{"u2"}
		return result, nil
	}}
	writer := &fakeWriter{}

	result := newTestWorker(queue, lark, writer, &clock).Run(context.Background())

	if result.Dropped != 2 || result.Succeeded != 1 {
		t.Fatalf("期望移出 2、成功 1，实际 %+v", result)
	}
	if len(writer.subjects) != 1 || writer.subjects[0].Marker.LarkUserID != "u3" {
		t.Fatalf("只有 u3 应交给写入，实际 %+v", writer.subjects)
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("移出与成功的标记都应删除，剩余 %d 条", len(left))
	}
}

// TestRunAbandonsFailureBeyondRealtime 校验失败时考勤日已超出实时归属范围（只含考勤日当天），移出队列而不是推迟：
// 考勤日为昨天的标记今天失败即放弃，交给每日对账（2026-11-20 起由「考勤日与次日」缩短为 T+1）。
func TestRunAbandonsFailureBeyondRealtime(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	// 补卡流水或跨 0 点处理的标记，考勤日是昨天。
	enqueueMarkers(t, queue, 2, clock.AddDate(0, 0, -1).Format(pendingq.WorkDateLayout))
	lark := &fakeLark{respond: func(larkCall) (*larkattend.UserTaskQueryResult, error) {
		return nil, &larkattend.FeishuError{Action: "attendance.user_tasks.query", Msg: "timeout"}
	}}

	result := newTestWorker(queue, lark, &fakeWriter{}, &clock).Run(context.Background())

	if result.Failed != 2 || result.Dropped != 2 || result.Postponed != 0 {
		t.Fatalf("超出实时范围的失败应移出 2 条且不推迟，实际 %+v", result)
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("放弃的标记应移出队列，剩余 %d 条", len(left))
	}
}

// TestRunProcessesOldWorkDateWhenSucceeded 校验旧考勤日（补卡）的标记只要成功就照常处理，
// 实时范围只约束失败后的重试。考勤日取昨天，正好落在 T+1 放弃边界之外。
func TestRunProcessesOldWorkDateWhenSucceeded(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	enqueueMarkers(t, queue, 1, clock.AddDate(0, 0, -1).Format(pendingq.WorkDateLayout))

	result := newTestWorker(queue, &fakeLark{}, &fakeWriter{}, &clock).Run(context.Background())

	if result.Succeeded != 1 || result.Dropped != 0 {
		t.Fatalf("旧考勤日成功时应照常处理，实际 %+v", result)
	}
}

// TestRunDropsMalformedMarker 校验格式非法的标记移出并不调用飞书。
func TestRunDropsMalformedMarker(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	// user_id 里带冒号，member 会多出一段，无法反解。
	bad := pendingq.Marker{AppID: testApp, EmpID: 1, LarkUserID: "u:1", WorkDate: clock.Format(pendingq.WorkDateLayout)}
	if err := queue.Enqueue(context.Background(), bad); err != nil {
		t.Fatalf("入队失败：%v", err)
	}
	lark := &fakeLark{}

	result := newTestWorker(queue, lark, &fakeWriter{}, &clock).Run(context.Background())

	if result.Dropped != 1 || lark.callCount() != 0 {
		t.Fatalf("非法标记应移出且不调用飞书，实际 %+v，调用 %d 次", result, lark.callCount())
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("非法标记应移出队列，剩余 %d 条", len(left))
	}
}

// TestRunDropsBatchOfUnconfiguredApp 校验应用已不在配置中（整批永久错误）时整批移出、不推迟。
func TestRunDropsBatchOfUnconfiguredApp(t *testing.T) {
	queue := newTestQueue(t)
	clock := readyClock()
	enqueueMarkers(t, queue, 2, clock.Format(pendingq.WorkDateLayout))
	lark := &fakeLark{respond: func(larkCall) (*larkattend.UserTaskQueryResult, error) {
		return nil, bizerr.NewCode(larksvc.CodeAppNotConfigured)
	}}

	result := newTestWorker(queue, lark, &fakeWriter{}, &clock).Run(context.Background())

	if result.Dropped != 2 || result.Postponed != 0 {
		t.Fatalf("应用未配置应整批移出，实际 %+v", result)
	}
	if left := queuedEntries(t, queue); len(left) != 0 {
		t.Fatalf("整批移出后队列应清空，剩余 %d 条", len(left))
	}
}

// TestRunSkipsWhenRedisUnavailable 校验 Redis 连不上时静默跳过、不报错、不调用飞书。
func TestRunSkipsWhenRedisUnavailable(t *testing.T) {
	// 端口 1 上没有 Redis，连接会被拒绝：模拟运行中 Redis 故障。
	queue := newQueueAt(t, "127.0.0.1:1", 0)
	lark := &fakeLark{}
	clock := time.Now()
	worker := newTestWorker(queue, lark, &fakeWriter{}, &clock)

	for round := 0; round < 2; round++ {
		if result := worker.Run(context.Background()); !result.Skipped {
			t.Fatalf("第 %d 轮：Redis 不可用应跳过本轮，实际 %+v", round+1, result)
		}
	}
	if lark.callCount() != 0 {
		t.Fatalf("Redis 不可用时不应调用飞书，实际 %d 次", lark.callCount())
	}
	if !worker.redisDown.Load() {
		t.Fatal("应记录 Redis 处于不可用状态，避免每轮重复告警")
	}
}

// TestNewRejectsMissingDependencies 校验缺少依赖时构造返回错误而不是留下会 panic 的实例。
func TestNewRejectsMissingDependencies(t *testing.T) {
	// 构造只校验依赖是否齐全，不连 Redis（连接池惰性建立）。
	queue := newQueueAt(t, testRedisAddress, testRedisDB)
	if _, err := New(&fakeLark{}, queue, nil, Config{}); err == nil {
		t.Fatal("缺少每日记录写入时应返回错误")
	}
	if _, err := New(nil, queue, &fakeWriter{}, Config{}); err == nil {
		t.Fatal("缺少飞书客户端时应返回错误")
	}
	if _, err := New(&fakeLark{}, nil, &fakeWriter{}, Config{}); err == nil {
		t.Fatal("缺少待归属队列时应返回错误")
	}
	if worker, newErr := New(&fakeLark{}, queue, &fakeWriter{}, Config{}); newErr != nil || worker == nil {
		t.Fatalf("依赖齐全时应构造成功，err=%v", newErr)
	}
}
