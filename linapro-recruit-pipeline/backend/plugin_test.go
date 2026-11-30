// plugin_test.go 验证 registerJobs 按 sync_enabled 总开关与 <job>_enabled 单任务开关决定注册哪些定时任务：
// 部分任务关闭时只声明其余任务，总开关关闭时一个都不声明。
// 测试自包含且顺序无关：每个测试自行构造宿主配置与注册器替身，不触达 Moka / 飞书 / Redis。

package backend

import (
	"context"
	"reflect"
	"testing"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/capability/hostconfigcap"
	"lina-core/pkg/plugin/pluginhost"
)

// fakeHostConfig 是 hostconfigcap.Service 的最小替身：Bool 按预置值返回，Int 返回默认值，
// 其余方法未实现（被调用会 panic），任务注册路径不会触达。
type fakeHostConfig struct {
	hostconfigcap.Service
	bools map[string]bool
}

func (f *fakeHostConfig) Bool(_ context.Context, key string, defaultValue bool) (bool, error) {
	if v, ok := f.bools[key]; ok {
		return v, nil
	}
	return defaultValue, nil
}

func (f *fakeHostConfig) Int(_ context.Context, _ string, defaultValue int) (int, error) {
	return defaultValue, nil
}

// fakeServices 是 capability.Services 的最小替身，仅 HostConfig() 返回预置替身。
type fakeServices struct {
	capability.Services
	hc *fakeHostConfig
}

func (f *fakeServices) HostConfig() hostconfigcap.Service { return f.hc }

// fakeRegistrar 是 pluginhost.JobsRegistrar 的替身，只记录被声明的任务名，不真正调度。
type fakeRegistrar struct {
	services capability.Services
	names    []string
}

func (f *fakeRegistrar) Add(_ context.Context, _ string, name string, _ pluginhost.JobHandler) error {
	f.names = append(f.names, name)
	return nil
}

func (f *fakeRegistrar) AddWithMetadata(_ context.Context, _ string, name string, _ string, _ string, _ pluginhost.JobHandler) error {
	f.names = append(f.names, name)
	return nil
}

func (f *fakeRegistrar) IsPrimaryNode() bool { return true }

func (f *fakeRegistrar) Services() capability.Services { return f.services }

// newFakeRegistrar 用给定的布尔配置构造注册器替身。
func newFakeRegistrar(bools map[string]bool) *fakeRegistrar {
	return &fakeRegistrar{services: &fakeServices{hc: &fakeHostConfig{bools: bools}}}
}

// TestRegisterJobs_PerJobSwitch 验证单任务开关独立生效：关闭候选人轮询与报表回写后，只声明 AI 判定与面试同步。
func TestRegisterJobs_PerJobSwitch(t *testing.T) {
	registrar := newFakeRegistrar(map[string]bool{
		"plugin.linapro-recruit-pipeline.candidate_poll_enabled": false,
		"plugin.linapro-recruit-pipeline.report_sync_enabled":    false,
	})

	if err := registerJobs(context.Background(), registrar); err != nil {
		t.Fatalf("registerJobs 返回错误: %v", err)
	}

	want := []string{
		"linapro-recruit-pipeline-ai-verdict",
		"linapro-recruit-pipeline-interview-sync",
	}
	if !reflect.DeepEqual(registrar.names, want) {
		t.Fatalf("声明的任务 = %v, want %v", registrar.names, want)
	}
}

// TestRegisterJobs_AllEnabledByDefault 验证未配置任何开关时四个任务全部声明。
func TestRegisterJobs_AllEnabledByDefault(t *testing.T) {
	registrar := newFakeRegistrar(nil)

	if err := registerJobs(context.Background(), registrar); err != nil {
		t.Fatalf("registerJobs 返回错误: %v", err)
	}

	want := []string{
		"linapro-recruit-pipeline-candidate-poll",
		"linapro-recruit-pipeline-ai-verdict",
		"linapro-recruit-pipeline-interview-sync",
		"linapro-recruit-pipeline-report-sync",
	}
	if !reflect.DeepEqual(registrar.names, want) {
		t.Fatalf("声明的任务 = %v, want %v", registrar.names, want)
	}
}

// TestRegisterJobs_SyncDisabledOverridesJobSwitch 验证总开关关闭时，即使单任务开关为 true 也一个都不声明。
func TestRegisterJobs_SyncDisabledOverridesJobSwitch(t *testing.T) {
	registrar := newFakeRegistrar(map[string]bool{
		"plugin.linapro-recruit-pipeline.sync_enabled":           false,
		"plugin.linapro-recruit-pipeline.candidate_poll_enabled": true,
	})

	if err := registerJobs(context.Background(), registrar); err != nil {
		t.Fatalf("registerJobs 返回错误: %v", err)
	}

	if len(registrar.names) != 0 {
		t.Fatalf("总开关关闭时不应声明任何任务, got %v", registrar.names)
	}
}
