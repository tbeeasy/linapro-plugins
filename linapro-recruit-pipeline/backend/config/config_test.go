// config_test.go 验证配置层的 sys_config 解析与定时任务开关读取行为，sys_config 部分重点覆盖 FB-6 三表分离：
//   - 面试表 / 报表表 table id 单独配置时各自生效；
//   - 二者未配置时回退到候选人决策表 table id（candidate_bitable_table_id），保持单表兼容；
//   - 候选人决策表 table id 始终来自 candidate_bitable_table_id。
//
// 测试自包含且顺序无关：每个测试自行构造 sys_config 替身，不依赖共享状态或网络。
package config

import (
	"context"
	"testing"
	"time"

	"github.com/gogf/gf/v2/container/gvar"

	"lina-core/pkg/plugin/capability"
	"lina-core/pkg/plugin/capability/capmodel"
	"lina-core/pkg/plugin/capability/hostconfigcap"
)

// fakeSysConfig 是 hostconfigcap.SysConfigService 的最小替身，
// 仅按预置 values 返回 Get 结果，其余写操作在配置读取路径中不会被触达。
type fakeSysConfig struct {
	values map[hostconfigcap.SysConfigKey]string
}

func (f *fakeSysConfig) Get(_ context.Context, key hostconfigcap.SysConfigKey) (*hostconfigcap.SysConfigInfo, error) {
	if v, ok := f.values[key]; ok {
		return &hostconfigcap.SysConfigInfo{Key: key, Value: v}, nil
	}
	return nil, nil
}

func (f *fakeSysConfig) BatchGet(_ context.Context, keys []hostconfigcap.SysConfigKey) (*capmodel.BatchResult[*hostconfigcap.SysConfigInfo, hostconfigcap.SysConfigKey], error) {
	out := &capmodel.BatchResult[*hostconfigcap.SysConfigInfo, hostconfigcap.SysConfigKey]{
		Items: map[hostconfigcap.SysConfigKey]*hostconfigcap.SysConfigInfo{},
	}
	for _, key := range keys {
		if v, ok := f.values[key]; ok {
			out.Items[key] = &hostconfigcap.SysConfigInfo{Key: key, Value: v}
		} else {
			out.MissingIDs = append(out.MissingIDs, key)
		}
	}
	return out, nil
}

func (f *fakeSysConfig) List(context.Context, hostconfigcap.ListSysConfigInput) (*capmodel.PageResult[*hostconfigcap.SysConfigInfo], error) {
	return &capmodel.PageResult[*hostconfigcap.SysConfigInfo]{}, nil
}

func (f *fakeSysConfig) SetValue(_ context.Context, key hostconfigcap.SysConfigKey, value string, _ *hostconfigcap.SetSysConfigValueOptions) error {
	f.values[key] = value
	return nil
}

func (f *fakeSysConfig) BatchSetValue(_ context.Context, items []hostconfigcap.SetSysConfigValueItem, _ *hostconfigcap.SetSysConfigValueOptions) error {
	for _, item := range items {
		f.values[item.Key] = item.Value
	}
	return nil
}

func (f *fakeSysConfig) Reset(context.Context, hostconfigcap.SysConfigKey) error { return nil }

func (f *fakeSysConfig) EnsureVisible(context.Context, []hostconfigcap.SysConfigKey) error {
	return nil
}

// fakeHostConfig 是 hostconfigcap.Service 的最小替身，静态读取返回默认值（Bool 优先取 bools 预置值），
// SysConfig() 返回预置的 fakeSysConfig，供 loadSysConfig 消费。
type fakeHostConfig struct {
	sc    *fakeSysConfig
	bools map[string]bool
}

func (f *fakeHostConfig) Get(_ context.Context, _ string, defaultValue any) (*gvar.Var, error) {
	return gvar.New(defaultValue), nil
}
func (f *fakeHostConfig) Exists(context.Context, string) (bool, error) { return false, nil }
func (f *fakeHostConfig) String(_ context.Context, _ string, defaultValue string) (string, error) {
	return defaultValue, nil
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
func (f *fakeHostConfig) Duration(_ context.Context, _ string, defaultValue time.Duration) (time.Duration, error) {
	return defaultValue, nil
}
func (f *fakeHostConfig) SysConfig() hostconfigcap.SysConfigService { return f.sc }

// newHostConfig 用给定的 sys_config 键值对构造 fakeHostConfig。
func newHostConfig(values map[hostconfigcap.SysConfigKey]string) *fakeHostConfig {
	return &fakeHostConfig{sc: &fakeSysConfig{values: values}}
}

// TestLoadSysConfig_SeparateTableIDs 验证三张表分别配置时各自生效（FB-6）。
func TestLoadSysConfig_SeparateTableIDs(t *testing.T) {
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyCandidateBitableTableID: "tblCandidate",
		keyInterviewBitableTableID: "tblInterview",
		keyReportBitableTableID:    "tblReport",
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if cfg.CandidateBitableTableID != "tblCandidate" {
		t.Fatalf("候选人决策表 table id: got=%q want=tblCandidate", cfg.CandidateBitableTableID)
	}
	if cfg.InterviewBitableTableID != "tblInterview" {
		t.Fatalf("面试状态表 table id: got=%q want=tblInterview", cfg.InterviewBitableTableID)
	}
	if cfg.ReportBitableTableID != "tblReport" {
		t.Fatalf("人才台账报表 table id: got=%q want=tblReport", cfg.ReportBitableTableID)
	}
}

// TestLoadSysConfig_TableIDFallback 验证面试表未配置时回退候选人决策表（保持单表部署兼容），
// 而人才台账报表未配置时不回退、保持空串，由 RunReportSync 跳过本轮以避免误写候选人决策表。
func TestLoadSysConfig_TableIDFallback(t *testing.T) {
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyCandidateBitableTableID: "tblCandidate",
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if cfg.InterviewBitableTableID != "tblCandidate" {
		t.Fatalf("面试状态表未配置应回退候选人表: got=%q want=tblCandidate", cfg.InterviewBitableTableID)
	}
	if cfg.ReportBitableTableID != "" {
		t.Fatalf("人才台账报表未配置应保持空串(不回退): got=%q want=\"\"", cfg.ReportBitableTableID)
	}
}

// TestLoadSysConfig_PartialTableIDOverride 验证仅覆盖其中一张表时，
// 被覆盖的表用自身配置、未覆盖的表回退候选人表（FB-6）。
func TestLoadSysConfig_PartialTableIDOverride(t *testing.T) {
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyCandidateBitableTableID: "tblCandidate",
		keyReportBitableTableID:    "tblReport",
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if cfg.InterviewBitableTableID != "tblCandidate" {
		t.Fatalf("面试状态表未配置应回退候选人表: got=%q want=tblCandidate", cfg.InterviewBitableTableID)
	}
	if cfg.ReportBitableTableID != "tblReport" {
		t.Fatalf("人才台账报表已配置应生效: got=%q want=tblReport", cfg.ReportBitableTableID)
	}
}

// TestLoadSysConfig_FieldMappingMerge 验证 sys_config field_mapping 是覆盖式合并而非整体替换：
// 运营只配了需求1 的候选人列（覆盖 name、新增自定义键）时，需求2 的组合键列
// （applicationId/group_interview_id）仍保留 defaultFieldMapping 的默认值，
// 避免面试同步因缺列在守卫处提前返回。
func TestLoadSysConfig_FieldMappingMerge(t *testing.T) {
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyFieldMapping: `{"name":"姓名列改名","custom":"自定义列"}`,
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	// 运营覆盖的键生效。
	if got := cfg.FieldMapping[FieldKeyName]; got != "姓名列改名" {
		t.Fatalf("name 列应被 sys_config 覆盖: got=%q want=姓名列改名", got)
	}
	// 运营新增的键并入。
	if got := cfg.FieldMapping["custom"]; got != "自定义列" {
		t.Fatalf("自定义键应并入: got=%q want=自定义列", got)
	}
	// 未覆盖的需求2 组合键列保留默认值（回归本次修复的核心）。
	if got := cfg.FieldMapping[FieldKeyApplicationID]; got != defaultFieldMapping[FieldKeyApplicationID] {
		t.Fatalf("applicationId 列应保留默认值: got=%q want=%q", got, defaultFieldMapping[FieldKeyApplicationID])
	}
	if got := cfg.FieldMapping[FieldKeyGroupInterviewID]; got != defaultFieldMapping[FieldKeyGroupInterviewID] {
		t.Fatalf("group_interview_id 列应保留默认值: got=%q want=%q", got, defaultFieldMapping[FieldKeyGroupInterviewID])
	}
}

// TestDefaultFieldMapping_IncludesResumeOwner 守护 FB-17：defaultFieldMapping 含
// resume_owner 键（默认「简历归属者」），供候选人轮询任务与 Bitable 人员列写入。
func TestDefaultFieldMapping_IncludesResumeOwner(t *testing.T) {
	if got, ok := defaultFieldMapping[FieldKeyResumeOwner]; !ok {
		t.Fatalf("defaultFieldMapping 缺少 %q 键", FieldKeyResumeOwner)
	} else if got != "简历归属者" {
		t.Fatalf("resume_owner 默认列名: got=%q want=简历归属者", got)
	}
}

// TestLoadSysConfig_FieldMappingDefaultNotMutated 验证合并不会污染包级 defaultFieldMapping 全局变量：
// 一次带 field_mapping 的加载后，defaultFieldMapping 中被覆盖的键仍为原始默认值，
// 保证后续加载（含未配置 field_mapping 的场景）拿到干净的默认底座。
func TestLoadSysConfig_FieldMappingDefaultNotMutated(t *testing.T) {
	original := defaultFieldMapping[FieldKeyName]
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyFieldMapping: `{"name":"临时改名"}`,
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if got := defaultFieldMapping[FieldKeyName]; got != original {
		t.Fatalf("defaultFieldMapping 全局不应被合并污染: got=%q want=%q", got, original)
	}
}

// TestLoadSysConfig_ReportFieldMappingMerge 验证 FB-12：需求3 报表列映射从独立 sys_config 键
// report_field_mapping 覆盖式合并。key 为 Moka 报表列标题（源）、value 为飞书目标列名；
// 运营只改一列（覆盖「最终总分」的目标列名）时，其余列（申请/匹配度等级-初）保留默认映射。
func TestLoadSysConfig_ReportFieldMappingMerge(t *testing.T) {
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyReportFieldMapping: `{"最终总分":"综合评分","自定义源列":"自定义目标列"}`,
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	// 运营覆盖的键生效。
	if got := cfg.ReportFieldMapping["最终总分"]; got != "综合评分" {
		t.Fatalf("最终总分 目标列应被覆盖: got=%q want=综合评分", got)
	}
	// 运营新增的键并入。
	if got := cfg.ReportFieldMapping["自定义源列"]; got != "自定义目标列" {
		t.Fatalf("自定义源列应并入: got=%q want=自定义目标列", got)
	}
	// 未覆盖的键保留默认映射。
	if got := cfg.ReportFieldMapping[ReportSourceApplicationTitle]; got != defaultReportFieldMapping[ReportSourceApplicationTitle] {
		t.Fatalf("「申请」列应保留默认值: got=%q want=%q", got, defaultReportFieldMapping[ReportSourceApplicationTitle])
	}
	if got := cfg.ReportFieldMapping["匹配度等级-初"]; got != defaultReportFieldMapping["匹配度等级-初"] {
		t.Fatalf("「匹配度等级-初」列应保留默认值: got=%q want=%q", got, defaultReportFieldMapping["匹配度等级-初"])
	}
}

// TestLoadSysConfig_ReportFieldMappingDefaultNotMutated 验证合并不污染包级 defaultReportFieldMapping。
func TestLoadSysConfig_ReportFieldMappingDefaultNotMutated(t *testing.T) {
	original := defaultReportFieldMapping["最终总分"]
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyReportFieldMapping: `{"最终总分":"临时目标列"}`,
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if got := defaultReportFieldMapping["最终总分"]; got != original {
		t.Fatalf("defaultReportFieldMapping 全局不应被合并污染: got=%q want=%q", got, original)
	}
}

// TestDefaultReportFieldMapping_NoCandidateName 验证报表侧不再配置「候选人 → 姓名」：
// 姓名改由基础字段（report_api_field_mapping）写入，避免两路写同一列互相覆盖。
// 同时守护报表侧其余默认键不变。
func TestDefaultReportFieldMapping_NoCandidateName(t *testing.T) {
	if _, ok := defaultReportFieldMapping["候选人"]; ok {
		t.Fatalf("defaultReportFieldMapping 不应再包含「候选人」键: %v", defaultReportFieldMapping)
	}
	for _, larkCol := range defaultReportFieldMapping {
		if larkCol == defaultReportAPIFieldMapping[ReportFieldKeyName] {
			t.Fatalf("报表侧不应有任何源列写入姓名列 %q: %v", larkCol, defaultReportFieldMapping)
		}
	}
	want := map[string]string{
		ReportSourceApplicationTitle:     "applicationId",
		ReportSourceRecommendedTimeTitle: "recommendedTime",
		"最终总分":                           "人才画像评分",
		"匹配度等级-初":                        "匹配度等级",
		"匹配度等级-中":                        "匹配度等级",
		"匹配度等级-高":                        "匹配度等级",
	}
	if len(defaultReportFieldMapping) != len(want) {
		t.Fatalf("defaultReportFieldMapping 键数: got=%d want=%d (%v)", len(defaultReportFieldMapping), len(want), defaultReportFieldMapping)
	}
	for k, v := range want {
		if got := defaultReportFieldMapping[k]; got != v {
			t.Fatalf("defaultReportFieldMapping[%q]: got=%q want=%q", k, got, v)
		}
	}
}

// TestDefaultReportAPIFieldMapping_Complete 验证基础字段默认映射覆盖 design D9 的全部九个逻辑字段键，
// 且默认列名与设计一致；岗位级别按业务要求不同步，故不在映射中。
func TestDefaultReportAPIFieldMapping_Complete(t *testing.T) {
	want := map[string]string{
		ReportFieldKeyName:           "姓名",
		ReportFieldKeyJobTitle:       "岗位名称",
		ReportFieldKeyAcademicDegree: "学历",
		ReportFieldKeyExperience:     "从业年限",
		ReportFieldKeyContact:        "联系方式",
		ReportFieldKeyEmail:          "个人邮箱",
		ReportFieldKeySource:         "简历来源",
		ReportFieldKeyRecruitHR:      "招聘HR",
		ReportFieldKeyPassDate:       "通过日期",
	}
	if len(defaultReportAPIFieldMapping) != len(want) {
		t.Fatalf("defaultReportAPIFieldMapping 键数: got=%d want=%d (%v)", len(defaultReportAPIFieldMapping), len(want), defaultReportAPIFieldMapping)
	}
	for k, v := range want {
		if got := defaultReportAPIFieldMapping[k]; got != v {
			t.Fatalf("defaultReportAPIFieldMapping[%q]: got=%q want=%q", k, got, v)
		}
	}
}

// TestLoadSysConfig_ReportAPIFieldMappingMerge 验证 report_api_field_mapping 覆盖式合并：
// 运营只改招聘HR 列名时其余九个默认键保留，且不污染包级默认映射。
func TestLoadSysConfig_ReportAPIFieldMappingMerge(t *testing.T) {
	original := defaultReportAPIFieldMapping[ReportFieldKeyRecruitHR]
	hc := newHostConfig(map[hostconfigcap.SysConfigKey]string{
		keyReportAPIFieldMapping: `{"report_field_recruit_hr":"负责HR"}`,
	})
	cfg := &Config{}
	loadSysConfig(context.Background(), hc, cfg)

	if got := cfg.ReportAPIFieldMapping[ReportFieldKeyRecruitHR]; got != "负责HR" {
		t.Fatalf("招聘HR 列名应被覆盖: got=%q want=负责HR", got)
	}
	if len(cfg.ReportAPIFieldMapping) != len(defaultReportAPIFieldMapping) {
		t.Fatalf("覆盖式合并不应丢默认键: got=%d want=%d (%v)", len(cfg.ReportAPIFieldMapping), len(defaultReportAPIFieldMapping), cfg.ReportAPIFieldMapping)
	}
	for k, v := range defaultReportAPIFieldMapping {
		if k == ReportFieldKeyRecruitHR {
			continue
		}
		if got := cfg.ReportAPIFieldMapping[k]; got != v {
			t.Fatalf("未覆盖键 %q 应保留默认值: got=%q want=%q", k, got, v)
		}
	}
	if got := defaultReportAPIFieldMapping[ReportFieldKeyRecruitHR]; got != original {
		t.Fatalf("defaultReportAPIFieldMapping 全局不应被合并污染: got=%q want=%q", got, original)
	}
}

// TestLoad_ReportAPIFieldMappingDefault 验证 sys_config 未配置 report_api_field_mapping 时，
// Load 产出的配置使用默认映射副本（与包级变量不共享底层 map）。
func TestLoad_ReportAPIFieldMappingDefault(t *testing.T) {
	services := &fakeServices{hc: &fakeHostConfig{sc: &fakeSysConfig{values: map[hostconfigcap.SysConfigKey]string{}}}}
	// 静态凭证由 String 返回默认值（空串）时 Load 会报错，故用带凭证的替身包一层。
	cfg, err := Load(context.Background(), &credServices{fakeServices: services})
	if err != nil {
		t.Fatalf("Load 不应报错: %v", err)
	}
	if got := cfg.ReportAPIFieldMapping[ReportFieldKeyPassDate]; got != "通过日期" {
		t.Fatalf("通过日期默认列名: got=%q want=通过日期", got)
	}
	cfg.ReportAPIFieldMapping[ReportFieldKeyPassDate] = "改名"
	if defaultReportAPIFieldMapping[ReportFieldKeyPassDate] != "通过日期" {
		t.Fatalf("Load 应返回默认映射副本, 修改配置不应污染包级变量")
	}
}

// TestLoad_ReportLookback 验证人才台账报表已归档申请回溯窗口：未配置时取默认 2 天；
// 配置正整数天数时按天覆盖；非法值（0、负数、非数字）保留默认值。未归档申请全量拉取，不再有回溯配置。
func TestLoad_ReportLookback(t *testing.T) {
	const day = 24 * time.Hour
	cases := []struct {
		name         string
		values       map[hostconfigcap.SysConfigKey]string
		wantArchived time.Duration
	}{
		{"未配置取默认", map[hostconfigcap.SysConfigKey]string{}, 2 * day},
		{"按天覆盖", map[hostconfigcap.SysConfigKey]string{keyReportArchivedLookbackDays: "31"}, 31 * day},
		{"零值保留默认", map[hostconfigcap.SysConfigKey]string{keyReportArchivedLookbackDays: "0"}, 2 * day},
		{"非数字保留默认", map[hostconfigcap.SysConfigKey]string{keyReportArchivedLookbackDays: "abc"}, 2 * day},
		{"负数保留默认", map[hostconfigcap.SysConfigKey]string{keyReportArchivedLookbackDays: "-3"}, 2 * day},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			services := &fakeServices{hc: &fakeHostConfig{sc: &fakeSysConfig{values: c.values}}}
			cfg, err := Load(context.Background(), &credServices{fakeServices: services})
			if err != nil {
				t.Fatalf("Load 不应报错: %v", err)
			}
			if cfg.ReportArchivedLookback != c.wantArchived {
				t.Fatalf("已归档回溯窗口: got=%v want=%v", cfg.ReportArchivedLookback, c.wantArchived)
			}
		})
	}
}

// credHostConfig 在 fakeHostConfig 基础上为飞书凭证键返回固定值，使 Load 通过凭证校验。
type credHostConfig struct {
	*fakeHostConfig
}

func (c *credHostConfig) String(_ context.Context, key string, defaultValue string) (string, error) {
	switch key {
	case keyLarkAppID:
		return "cli_test", nil
	case keyLarkAppSecret:
		return "secret_test", nil
	}
	return defaultValue, nil
}

// credServices 让 HostConfig() 返回带凭证的 credHostConfig。
type credServices struct {
	*fakeServices
}

func (c *credServices) HostConfig() hostconfigcap.Service {
	return &credHostConfig{fakeHostConfig: c.hc}
}

// 各表字段名无法统一（匹配度等级-初/中/高），默认映射把这三个源列都指向飞书同一列「匹配度等级」，
// 且不再包含旧键「匹配度定级备份」。
func TestDefaultReportFieldMapping_MatchLevelThreeSources(t *testing.T) {
	for _, src := range []string{"匹配度等级-初", "匹配度等级-中", "匹配度等级-高"} {
		if got := defaultReportFieldMapping[src]; got != "匹配度等级" {
			t.Fatalf("默认映射 %q 应指向飞书「匹配度等级」, got=%q", src, got)
		}
	}
	if _, ok := defaultReportFieldMapping["匹配度定级备份"]; ok {
		t.Fatalf("默认映射不应再包含旧键「匹配度定级备份」")
	}
}

// fakeServices 是 capability.Services 的最小替身，仅 HostConfig() 返回预置替身，
// 其余能力未实现（被调用会 panic），开关读取路径不会触达。
type fakeServices struct {
	capability.Services
	hc *fakeHostConfig
}

func (f *fakeServices) HostConfig() hostconfigcap.Service { return f.hc }

// TestJobEnabled_PerJobSwitch 验证各定时任务开关按 <job>_enabled 独立读取：
// 显式置 false 的任务关闭，未配置的任务缺省开启，互不影响。
func TestJobEnabled_PerJobSwitch(t *testing.T) {
	ctx := context.Background()
	services := &fakeServices{hc: &fakeHostConfig{
		sc: &fakeSysConfig{values: map[hostconfigcap.SysConfigKey]string{}},
		bools: map[string]bool{
			"plugin.linapro-recruit-pipeline.candidate_poll_enabled": false,
			"plugin.linapro-recruit-pipeline.report_sync_enabled":    true,
		},
	}}

	cases := map[Job]bool{
		JobCandidatePoll: false,
		JobAIVerdict:     true, // 未配置，缺省开启
		JobInterviewSync: true, // 未配置，缺省开启
		JobReportSync:    true,
	}
	for job, want := range cases {
		if got := JobEnabled(ctx, services, job); got != want {
			t.Errorf("JobEnabled(%s) = %v, want %v", job, got, want)
		}
	}
}

// TestJobEnabled_NilServicesDefaultsTrue 验证宿主服务缺失时开关缺省开启，与 SyncEnabled 口径一致。
func TestJobEnabled_NilServicesDefaultsTrue(t *testing.T) {
	if !JobEnabled(context.Background(), nil, JobAIVerdict) {
		t.Fatal("services 为 nil 时 JobEnabled 应缺省返回 true")
	}
}

// TestDefaultFieldMapping_OrgColumns 守护 FB-9：面试状态表组织归属三列的默认列名与人才台账报表同名列一致。
func TestDefaultFieldMapping_OrgColumns(t *testing.T) {
	want := map[string]string{
		FieldKeyStudio:       "工作室",
		FieldKeyProjectGroup: "项目组",
		FieldKeyDepartment:   "具体部门",
	}
	for key, col := range want {
		if got := defaultFieldMapping[key]; got != col {
			t.Fatalf("defaultFieldMapping[%q]: got=%q want=%q", key, got, col)
		}
	}
}
