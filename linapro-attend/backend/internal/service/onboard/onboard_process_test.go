// 本文件覆盖入职事件的后台处理（任务 8.4e）：同步成功后按同步结果预建、可重试失败按 1、5、15 分钟重试后成功、
// 重试用尽告警、不可重试错误不重试直接告警、预建失败告警，以及 Submit 立即返回、后台不随请求上下文取消。
//
// 员工同步、预建与告警都用替身，重试等待用记录型替身（不真的等），可单独运行且顺序无关。
package onboard

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// testEvent 是一条员工入职事件。
var testEvent = Event{
	EventID:    "evt-1",
	AppID:      "cli_a94972d0dc385bca",
	OpenID:     "ou_new",
	UserID:     "8a7b6c5d",
	EmployeeNo: "HG009999",
	Name:       "测试新人",
}

// syncedEmployee 返回一次成功的同步结果。
func syncedEmployee() *empcap.SyncedEmployee {
	return &empcap.SyncedEmployee{
		Employee:   &empcap.Employee{EmpID: 901, TenantID: 3, EmployeeNo: "HG009999", Name: "测试新人"},
		LarkUserID: "8a7b6c5d",
	}
}

// fakeSyncer 按预置顺序逐次返回同步结果，记录每次的入参。
type fakeSyncer struct {
	mu sync.Mutex
	// errs 是每次调用返回的错误，用完后返回成功。
	errs []error
	// inputs 是历次入参。
	inputs []empcap.SyncEmployeeInput
	// result 是成功时返回的结果；为 nil 时用 syncedEmployee()。
	result *empcap.SyncedEmployee
}

// sync 记录入参并返回下一个预置结果。
func (f *fakeSyncer) sync(_ context.Context, in empcap.SyncEmployeeInput) (*empcap.SyncedEmployee, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, in)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	if f.result != nil {
		return f.result, nil
	}
	return syncedEmployee(), nil
}

// fakePrebuilder 记录入职预建入参。
type fakePrebuilder struct {
	mu sync.Mutex
	// inputs 是历次入参。
	inputs []daytask.MemberInput
	// err 非空时预建失败。
	err error
}

// PrebuildMember 记录入参并返回新建结果。
func (f *fakePrebuilder) PrebuildMember(_ context.Context, in daytask.MemberInput) (daytask.MemberResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, in)
	if f.err != nil {
		return daytask.MemberResult{}, f.err
	}
	return daytask.MemberResult{Member: true, Outcome: daily.PrebuildCreated}, nil
}

// fakeAlert 记录告警。
type fakeAlert struct {
	kinds   []opsalert.Kind
	details []string
}

// Notify 记录一条告警。
func (f *fakeAlert) Notify(_ context.Context, kind opsalert.Kind, detail string) {
	f.kinds = append(f.kinds, kind)
	f.details = append(f.details, detail)
}

// testService 构造被测服务：等待只记录不真等，后台协程改为同步执行。
func testService(syncer *fakeSyncer, prebuild *fakePrebuilder) (*serviceImpl, *fakeAlert, *[]time.Duration) {
	var (
		alert  = &fakeAlert{}
		sleeps = &[]time.Duration{}
		svc    = newService(syncer.sync, prebuild, alert)
	)
	svc.sleep = func(_ context.Context, delay time.Duration) error {
		*sleeps = append(*sleeps, delay)
		return nil
	}
	svc.spawn = func(fn func()) { fn() }
	return svc, alert, sleeps
}

// TestSubmitPrebuildsAfterSync 校验同步成功后按同步结果预建：EmpID / 租户取员工行，user_id 取同步写入的值。
func TestSubmitPrebuildsAfterSync(t *testing.T) {
	var (
		syncer   = &fakeSyncer{}
		prebuild = &fakePrebuilder{}
	)
	svc, alert, sleeps := testService(syncer, prebuild)
	svc.Submit(context.Background(), testEvent)

	wantSync := empcap.SyncEmployeeInput{
		LarkAppID: "cli_a94972d0dc385bca", OpenID: "ou_new", UserID: "8a7b6c5d", EmployeeNo: "HG009999",
	}
	if len(syncer.inputs) != 1 || syncer.inputs[0] != wantSync {
		t.Fatalf("应同步一次且入参取自事件，实际 %+v", syncer.inputs)
	}
	wantPrebuild := daytask.MemberInput{
		AppID:      "cli_a94972d0dc385bca",
		LarkUserID: "8a7b6c5d",
		Employee:   daytask.Employee{EmpID: 901, TenantID: 3, EmployeeNo: "HG009999"},
	}
	if len(prebuild.inputs) != 1 || prebuild.inputs[0] != wantPrebuild {
		t.Fatalf("同步成功后应预建一次，期望 %+v，实际 %+v", wantPrebuild, prebuild.inputs)
	}
	if len(*sleeps) != 0 || len(alert.kinds) != 0 {
		t.Fatalf("一次成功不应等待或告警：等待 %v、告警 %+v", *sleeps, alert.kinds)
	}
}

// TestSubmitRetriesNotReadyThenSucceeds 校验可重试失败（含包装后的 NotReady 与其他错误）按 1、5 分钟重试后成功并预建。
func TestSubmitRetriesNotReadyThenSucceeds(t *testing.T) {
	var (
		syncer = &fakeSyncer{errs: []error{
			bizerr.WrapCode(gerror.New("Moka 接口超时"), empcap.CodeEmployeeSyncNotReady),
			errors.New("未分类的临时错误"),
		}}
		prebuild = &fakePrebuilder{}
	)
	svc, alert, sleeps := testService(syncer, prebuild)
	svc.Submit(context.Background(), testEvent)

	if len(syncer.inputs) != 3 {
		t.Fatalf("应同步 3 次（首次 + 2 次重试），实际 %d 次", len(syncer.inputs))
	}
	if want := []time.Duration{time.Minute, 5 * time.Minute}; !equalDurations(*sleeps, want) {
		t.Fatalf("重试等待应为 %v，实际 %v", want, *sleeps)
	}
	if len(prebuild.inputs) != 1 {
		t.Fatalf("重试成功后应预建一次，实际 %d 次", len(prebuild.inputs))
	}
	if len(alert.kinds) != 0 {
		t.Fatalf("重试成功不应告警，实际 %+v", alert.kinds)
	}
}

// TestSubmitAlertsWhenRetriesExhausted 校验 1、5、15 分钟三次重试都失败后告警，正文写清应用、姓名、工号与原因，不预建。
func TestSubmitAlertsWhenRetriesExhausted(t *testing.T) {
	var (
		syncer = &fakeSyncer{errs: []error{
			empcap.ErrSyncNotReady, empcap.ErrSyncNotReady, empcap.ErrSyncNotReady, empcap.ErrSyncNotReady,
		}}
		prebuild = &fakePrebuilder{}
	)
	svc, alert, sleeps := testService(syncer, prebuild)
	svc.Submit(context.Background(), testEvent)

	if len(syncer.inputs) != 4 {
		t.Fatalf("应同步 4 次（首次 + 3 次重试），实际 %d 次", len(syncer.inputs))
	}
	if want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}; !equalDurations(*sleeps, want) {
		t.Fatalf("重试等待应为 %v，实际 %v", want, *sleeps)
	}
	if len(prebuild.inputs) != 0 {
		t.Fatalf("同步失败不应预建，实际 %+v", prebuild.inputs)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindOnboardSyncFailed {
		t.Fatalf("应发一条入职同步失败告警，实际 %+v", alert.kinds)
	}
	for _, want := range []string{"cli_a94972d0dc385bca", "测试新人", "HG009999", "重试用尽"} {
		if !strings.Contains(alert.details[0], want) {
			t.Fatalf("告警正文应包含 %q，实际 %s", want, alert.details[0])
		}
	}
}

// TestSubmitDoesNotRetryUnavailable 校验三类不可重试错误只同步一次、不等待，直接告警。
func TestSubmitDoesNotRetryUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{name: "同步不可用", err: empcap.ErrSyncUnavailable},
		{name: "包装后的同步不可用", err: bizerr.WrapCode(gerror.New("事件缺少 open_id"), empcap.CodeEmployeeSyncUnavailable)},
		{name: "飞书查无此人", err: empcap.ErrLarkUserNotFound},
		{name: "员工服务未绑定", err: empcap.ErrServiceUnbound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				syncer   = &fakeSyncer{errs: []error{tc.err, tc.err}}
				prebuild = &fakePrebuilder{}
			)
			svc, alert, sleeps := testService(syncer, prebuild)
			svc.Submit(context.Background(), testEvent)

			if len(syncer.inputs) != 1 || len(*sleeps) != 0 {
				t.Fatalf("不可重试错误只应同步一次且不等待，实际同步 %d 次、等待 %v", len(syncer.inputs), *sleeps)
			}
			if len(prebuild.inputs) != 0 {
				t.Fatalf("同步失败不应预建，实际 %+v", prebuild.inputs)
			}
			if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindOnboardSyncFailed ||
				!strings.Contains(alert.details[0], "不可重试") {
				t.Fatalf("应发一条不可重试的入职同步失败告警，实际 %+v %v", alert.kinds, alert.details)
			}
		})
	}
}

// TestSubmitRetriesEmptyResult 校验同步返回空结果时按可重试处理，下一次成功后照常预建。
func TestSubmitRetriesEmptyResult(t *testing.T) {
	var (
		prebuild = &fakePrebuilder{}
		calls    int
	)
	svc, alert, sleeps := testService(&fakeSyncer{}, prebuild)
	svc.sync = func(context.Context, empcap.SyncEmployeeInput) (*empcap.SyncedEmployee, error) {
		calls++
		if calls == 1 {
			return &empcap.SyncedEmployee{}, nil
		}
		return syncedEmployee(), nil
	}
	svc.Submit(context.Background(), testEvent)

	if calls != 2 || len(*sleeps) != 1 || len(prebuild.inputs) != 1 || len(alert.kinds) != 0 {
		t.Fatalf("空结果应重试一次后预建：同步 %d 次、等待 %v、预建 %d 次、告警 %+v",
			calls, *sleeps, len(prebuild.inputs), alert.kinds)
	}
}

// TestSubmitAlertsWhenPrebuildFails 校验同步成功但预建写库失败时告警，不再重试同步。
func TestSubmitAlertsWhenPrebuildFails(t *testing.T) {
	var (
		syncer   = &fakeSyncer{}
		prebuild = &fakePrebuilder{err: errors.New("写入每日记录失败")}
	)
	svc, alert, sleeps := testService(syncer, prebuild)
	svc.Submit(context.Background(), testEvent)

	if len(syncer.inputs) != 1 || len(*sleeps) != 0 {
		t.Fatalf("预建失败不应重试同步：同步 %d 次、等待 %v", len(syncer.inputs), *sleeps)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindPrebuildSkipped {
		t.Fatalf("预建失败应发一条预建跳过告警，实际 %+v", alert.kinds)
	}
}

// TestSubmitReturnsImmediatelyAndOutlivesRequest 用真实协程校验 Submit 不等同步完成就返回，
// 且请求上下文取消后后台照常完成；每次同步都带不超过 1 分钟的时限。
func TestSubmitReturnsImmediatelyAndOutlivesRequest(t *testing.T) {
	var (
		release  = make(chan struct{})
		done     = make(chan struct{})
		prebuild = &fakePrebuilder{}
		syncErr  error
		svc      = newService(func(ctx context.Context, _ empcap.SyncEmployeeInput) (*empcap.SyncedEmployee, error) {
			<-release
			deadline, ok := ctx.Deadline()
			switch {
			case ctx.Err() != nil:
				syncErr = ctx.Err()
			case !ok || time.Until(deadline) > attemptTimeout:
				syncErr = errors.New("同步上下文应带不超过 1 分钟的时限")
			}
			return syncedEmployee(), nil
		}, prebuild, &fakeAlert{})
	)
	svc.spawn = func(fn func()) {
		go func() {
			defer close(done)
			fn()
		}()
	}
	reqCtx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		svc.Submit(reqCtx, testEvent)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("Submit 应在同步完成前立即返回")
	}
	// 回调已经返回，请求上下文随之取消；后台同步不应受影响。
	cancel()
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("后台处理未在预期时间内完成")
	}
	if syncErr != nil {
		t.Fatalf("后台同步的上下文不符合预期：%v", syncErr)
	}
	if len(prebuild.inputs) != 1 {
		t.Fatalf("请求取消后后台仍应完成预建，实际 %d 次", len(prebuild.inputs))
	}
}

// equalDurations 比较两组等待时长。
func equalDurations(got, want []time.Duration) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
