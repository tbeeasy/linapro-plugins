// 本文件覆盖定时任务注册：注册了哪些任务、表达式是否正确、触发时委托给对应服务、未装配服务时不注册。
package cron

import (
	"context"
	"testing"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/pluginhost"

	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/daytask"
)

// recordedJob 是一次 AddWithMetadata 的记录。
type recordedJob struct {
	pattern string
	name    string
	handler pluginhost.JobHandler
}

// recordingRegistrar 是 pluginhost.JobsRegistrar 的替身，记录注册的任务。
type recordingRegistrar struct {
	jobs map[string]recordedJob
}

// Add 记录一个无元数据任务。
func (r *recordingRegistrar) Add(ctx context.Context, pattern, name string, handler pluginhost.JobHandler) error {
	return r.AddWithMetadata(ctx, pattern, name, name, "", handler)
}

// AddWithMetadata 记录一个任务。
func (r *recordingRegistrar) AddWithMetadata(_ context.Context, pattern, name, title, _ string, handler pluginhost.JobHandler) error {
	r.jobs[name] = recordedJob{pattern: pattern, name: title, handler: handler}
	return nil
}

// IsPrimaryNode 与宿主托管任务注册器一致，恒为 true；本组件不读取它。
func (r *recordingRegistrar) IsPrimaryNode() bool { return true }

// Services 本组件不使用宿主服务。
func (r *recordingRegistrar) Services() capability.Services { return nil }

// fakeDayTask 记录预建、排班刷新与每日对账的调用次数。
type fakeDayTask struct {
	prebuilds  int
	refreshes  int
	reconciles int
	err        error
}

// Prebuild 记录一轮预建。
func (f *fakeDayTask) Prebuild(context.Context) (*daytask.PrebuildResult, error) {
	f.prebuilds++
	return &daytask.PrebuildResult{}, f.err
}

// RefreshShifts 记录一轮排班刷新。
func (f *fakeDayTask) RefreshShifts(context.Context) (*daytask.RefreshResult, error) {
	f.refreshes++
	return &daytask.RefreshResult{}, f.err
}

// Reconcile 记录一轮每日对账。
func (f *fakeDayTask) Reconcile(context.Context) (*daytask.ReconcileResult, error) {
	f.reconciles++
	return &daytask.ReconcileResult{}, f.err
}

// Repull 是管理端手动触发的入口，不属于定时任务，本测试不涉及。
func (f *fakeDayTask) Repull(context.Context, daytask.RepullInput) (*daytask.RepullResult, error) {
	return &daytask.RepullResult{}, nil
}

// PrebuildMember 是入职事件入口，定时任务不调用。
func (f *fakeDayTask) PrebuildMember(context.Context, daytask.MemberInput) (daytask.MemberResult, error) {
	return daytask.MemberResult{}, nil
}

// fakeAttribution 记录归属轮次。
type fakeAttribution struct{ runs int }

// Run 记录一轮归属。
func (f *fakeAttribution) Run(context.Context) attribution.RoundResult {
	f.runs++
	return attribution.RoundResult{}
}

// fakeDaily 记录窗口关闭结算轮次；其余方法不会被本组件调用。
type fakeDaily struct {
	daily.Service
	sweeps int
}

// SettleUndecided 记录一轮窗口关闭结算。
func (f *fakeDaily) SettleUndecided(context.Context) (*daily.SettleResult, error) {
	f.sweeps++
	return &daily.SettleResult{}, nil
}

// TestRegisterAllJobsWithPatterns 校验装配齐全时注册五个任务，表达式分别为每天 00:05、每分钟第 0 秒、
// 每小时 0 分 / 30 分、每小时 15 / 45 分与每天 04:10，触发时委托给对应服务。
func TestRegisterAllJobsWithPatterns(t *testing.T) {
	var (
		dayTasks  = &fakeDayTask{}
		worker    = &fakeAttribution{}
		dailySvc  = &fakeDaily{}
		registrar = &recordingRegistrar{jobs: map[string]recordedJob{}}
	)
	if err := New(dayTasks, worker, dailySvc).Register(context.Background(), registrar); err != nil {
		t.Fatalf("注册失败：%v", err)
	}
	if job, ok := registrar.jobs[prebuildJobName]; !ok || job.pattern != "0 5 0 * * *" {
		t.Fatalf("预建任务未按每天 00:05 注册：%+v", registrar.jobs)
	}
	if job, ok := registrar.jobs[attributionJobName]; !ok || job.pattern != "0 * * * * *" {
		t.Fatalf("归属任务未按每分钟注册：%+v", registrar.jobs)
	}
	if job, ok := registrar.jobs[settleJobName]; !ok || job.pattern != "0 0,30 * * * *" {
		t.Fatalf("窗口关闭结算任务未按每小时 0 分 / 30 分注册：%+v", registrar.jobs)
	}
	if job, ok := registrar.jobs[refreshJobName]; !ok || job.pattern != "0 15,45 * * * *" {
		t.Fatalf("排班刷新任务未按每小时 15 / 45 分注册：%+v", registrar.jobs)
	}
	if job, ok := registrar.jobs[reconcileJobName]; !ok || job.pattern != "0 10 4 * * *" {
		t.Fatalf("每日对账任务未按每天 04:10 注册：%+v", registrar.jobs)
	}
	// 每日考勤组与班次同步由预建的第一步承担，不再单独注册（design D16）。
	if len(registrar.jobs) != 5 {
		t.Fatalf("应只注册五个任务，实际 %d 个：%+v", len(registrar.jobs), registrar.jobs)
	}
	// 任务名是对外契约（管理端任务面板与运维脚本按名字找任务），改名后这里必须跟着变。
	for name := range map[string]struct{}{
		"linapro-attend-prebuild":         {},
		"linapro-attend-attribution":      {},
		"linapro-attend-settle-window":    {},
		"linapro-attend-schedule-refresh": {},
		"linapro-attend-reconcile":        {},
	} {
		if _, ok := registrar.jobs[name]; !ok {
			t.Fatalf("任务的规范名应为 %s：%+v", name, registrar.jobs)
		}
	}
	ctx := context.Background()
	if err := registrar.jobs[prebuildJobName].handler(ctx); err != nil || dayTasks.prebuilds != 1 {
		t.Fatalf("触发预建应执行一轮，err=%v runs=%d", err, dayTasks.prebuilds)
	}
	if err := registrar.jobs[refreshJobName].handler(ctx); err != nil || dayTasks.refreshes != 1 {
		t.Fatalf("触发排班刷新应执行一轮，err=%v runs=%d", err, dayTasks.refreshes)
	}
	if err := registrar.jobs[reconcileJobName].handler(ctx); err != nil || dayTasks.reconciles != 1 {
		t.Fatalf("触发每日对账应执行一轮，err=%v runs=%d", err, dayTasks.reconciles)
	}
	if err := registrar.jobs[attributionJobName].handler(ctx); err != nil || worker.runs != 1 {
		t.Fatalf("触发归属应执行一轮，err=%v runs=%d", err, worker.runs)
	}
	if err := registrar.jobs[settleJobName].handler(ctx); err != nil || dailySvc.sweeps != 1 {
		t.Fatalf("触发窗口关闭结算应执行一轮，err=%v sweeps=%d", err, dailySvc.sweeps)
	}
}

// TestRegisterSkipsUnwiredServices 校验未装配时只注册已装配的任务、其余跳过且不报错。
func TestRegisterSkipsUnwiredServices(t *testing.T) {
	registrar := &recordingRegistrar{jobs: map[string]recordedJob{}}
	if err := New(nil, nil, nil).Register(context.Background(), registrar); err != nil {
		t.Fatalf("注册失败：%v", err)
	}
	if len(registrar.jobs) != 0 {
		t.Fatalf("未装配任何服务时不应注册任务，实际 %+v", registrar.jobs)
	}
}

// TestRegisterRefreshReturnsNilOnFailure 校验排班刷新失败不把这一轮记为失败（任务内部只记日志）。
func TestRegisterRefreshReturnsNilOnFailure(t *testing.T) {
	var (
		dayTasks  = &fakeDayTask{err: context.DeadlineExceeded}
		registrar = &recordingRegistrar{jobs: map[string]recordedJob{}}
	)
	if err := New(dayTasks, nil, nil).Register(context.Background(), registrar); err != nil {
		t.Fatalf("注册失败：%v", err)
	}
	if err := registrar.jobs[refreshJobName].handler(context.Background()); err != nil {
		t.Fatalf("排班刷新失败时处理函数应返回 nil，实际 %v", err)
	}
}

// TestRegisterReconcileReturnsErrorOnFailure 校验每日对账有应用没对完时把这一轮记为失败（宿主任务日志留原因）。
func TestRegisterReconcileReturnsErrorOnFailure(t *testing.T) {
	var (
		dayTasks  = &fakeDayTask{err: context.DeadlineExceeded}
		registrar = &recordingRegistrar{jobs: map[string]recordedJob{}}
	)
	if err := New(dayTasks, nil, nil).Register(context.Background(), registrar); err != nil {
		t.Fatalf("注册失败：%v", err)
	}
	if err := registrar.jobs[reconcileJobName].handler(context.Background()); err == nil {
		t.Fatal("每日对账失败时处理函数应返回错误")
	}
}

// TestRegisterRejectsNilRegistrar 校验缺少注册器时返回错误而不是 panic。
func TestRegisterRejectsNilRegistrar(t *testing.T) {
	if err := New(&fakeDayTask{}, nil, nil).Register(context.Background(), nil); err == nil {
		t.Fatal("缺少注册器时应返回错误")
	}
}
