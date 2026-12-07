// 本文件验证定时任务的启停开关：缺省全部声明、单任务开关独立生效、总开关关闭时一个都不声明、
// 配置能力缺失或读取失败时按缺省 true 处理。
//
// 测试自包含且顺序无关：每个测试自行构造宿主配置与注册器替身，不触达飞书、Redis 或数据库。
// 任务执行回调用的是同包已有的 fake 服务（fakeDayTask / fakeAttribution / fakeDaily）。

package cron

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/capability/hostconfigcap"
	"lina-core/pkg/plugin/pluginhost"
)

// switchHostConfig 是 hostconfigcap.Service 的最小替身：Bool 按预置值或预置错误返回，
// 其余方法与 SysConfig 由嵌入的 nil 接口占位，开关读取路径不会触达。
type switchHostConfig struct {
	hostconfigcap.Service
	bools map[string]bool
	errs  map[string]error
}

// Bool 返回预设的布尔值；未预设时返回默认值，与宿主配置的缺省语义一致。
func (f *switchHostConfig) Bool(_ context.Context, key string, defaultValue bool) (bool, error) {
	if err, ok := f.errs[key]; ok {
		return defaultValue, err
	}
	if v, ok := f.bools[key]; ok {
		return v, nil
	}
	return defaultValue, nil
}

// switchServices 是 capability.Services 的最小替身，仅 HostConfig() 返回预置替身。
type switchServices struct {
	capability.Services
	hc hostconfigcap.Service
}

// HostConfig 返回预置的宿主配置替身。
func (f *switchServices) HostConfig() hostconfigcap.Service { return f.hc }

// switchRegistrar 是 pluginhost.JobsRegistrar 的替身，只记录被声明的任务名，不真正调度。
type switchRegistrar struct {
	services capability.Services
	names    []string
}

// Add 记录不带元数据的任务声明。
func (f *switchRegistrar) Add(_ context.Context, _ string, name string, _ pluginhost.JobHandler) error {
	f.names = append(f.names, name)
	return nil
}

// AddWithMetadata 记录带元数据的任务声明。
func (f *switchRegistrar) AddWithMetadata(_ context.Context, _ string, name string, _ string, _ string, _ pluginhost.JobHandler) error {
	f.names = append(f.names, name)
	return nil
}

// IsPrimaryNode 恒为 true，与宿主托管任务的语义一致。
func (f *switchRegistrar) IsPrimaryNode() bool { return true }

// Services 返回预置的宿主能力替身。
func (f *switchRegistrar) Services() capability.Services { return f.services }

// switchAllJobNames 是缺省开启时按注册顺序声明的全部任务名。
var switchAllJobNames = []string{
	"linapro-attend-prebuild",
	"linapro-attend-attribution",
	"linapro-attend-settle-window",
	"linapro-attend-schedule-refresh",
	"linapro-attend-reconcile",
}

// newSwitchService 构造装配齐全的注册组件。
func newSwitchService() Service {
	return New(&fakeDayTask{}, &fakeAttribution{}, &fakeDaily{})
}

// newSwitchRegistrar 用给定的布尔值与读取错误构造注册器替身。
func newSwitchRegistrar(bools map[string]bool, errs map[string]error) *switchRegistrar {
	return &switchRegistrar{
		services: &switchServices{hc: &switchHostConfig{bools: bools, errs: errs}},
	}
}

// TestRegisterSwitchAllEnabledByDefault 验证未配置任何开关时五个任务全部声明。
func TestRegisterSwitchAllEnabledByDefault(t *testing.T) {
	registrar := newSwitchRegistrar(nil, nil)

	if err := newSwitchService().Register(context.Background(), registrar); err != nil {
		t.Fatalf("Register 返回错误: %v", err)
	}
	if !reflect.DeepEqual(registrar.names, switchAllJobNames) {
		t.Fatalf("声明的任务 = %v, want %v", registrar.names, switchAllJobNames)
	}
}

// TestRegisterSwitchPerJob 验证单任务开关独立生效：关闭预建与结算后，只声明其余三个任务。
func TestRegisterSwitchPerJob(t *testing.T) {
	registrar := newSwitchRegistrar(map[string]bool{
		"plugin.linapro-attend.prebuild_enabled": false,
		"plugin.linapro-attend.settle_enabled":   false,
	}, nil)

	if err := newSwitchService().Register(context.Background(), registrar); err != nil {
		t.Fatalf("Register 返回错误: %v", err)
	}
	want := []string{
		"linapro-attend-attribution",
		"linapro-attend-schedule-refresh",
		"linapro-attend-reconcile",
	}
	if !reflect.DeepEqual(registrar.names, want) {
		t.Fatalf("声明的任务 = %v, want %v", registrar.names, want)
	}
}

// TestRegisterSwitchGlobalOff 验证总开关关闭时一个任务都不声明。
func TestRegisterSwitchGlobalOff(t *testing.T) {
	registrar := newSwitchRegistrar(map[string]bool{
		"plugin.linapro-attend.jobs_enabled": false,
	}, nil)

	if err := newSwitchService().Register(context.Background(), registrar); err != nil {
		t.Fatalf("Register 返回错误: %v", err)
	}
	if len(registrar.names) != 0 {
		t.Fatalf("总开关关闭时不应声明任务, got %v", registrar.names)
	}
}

// TestRegisterSwitchConfigUnavailableDefaultsOn 验证宿主配置能力缺失时按缺省 true 处理，
// 不会因为拿不到开关而把线上任务全部停掉。
func TestRegisterSwitchConfigUnavailableDefaultsOn(t *testing.T) {
	registrar := &switchRegistrar{services: &switchServices{}}

	if err := newSwitchService().Register(context.Background(), registrar); err != nil {
		t.Fatalf("Register 返回错误: %v", err)
	}
	if !reflect.DeepEqual(registrar.names, switchAllJobNames) {
		t.Fatalf("配置能力缺失时应按缺省 true 声明全部任务, got %v", registrar.names)
	}
}

// TestRegisterSwitchReadErrorDefaultsOn 验证读取单个开关失败时按缺省 true 处理，其余开关照常生效。
func TestRegisterSwitchReadErrorDefaultsOn(t *testing.T) {
	registrar := newSwitchRegistrar(
		map[string]bool{"plugin.linapro-attend.settle_enabled": false},
		map[string]error{"plugin.linapro-attend.prebuild_enabled": errors.New("配置读取失败")},
	)

	if err := newSwitchService().Register(context.Background(), registrar); err != nil {
		t.Fatalf("Register 返回错误: %v", err)
	}
	want := []string{
		"linapro-attend-prebuild",
		"linapro-attend-attribution",
		"linapro-attend-schedule-refresh",
		"linapro-attend-reconcile",
	}
	if !reflect.DeepEqual(registrar.names, want) {
		t.Fatalf("读取失败的任务应按 true 声明、其余开关照常生效, got %v", registrar.names)
	}
}
