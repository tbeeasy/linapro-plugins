// 本文件提供 daytask 测试共用的替身：飞书路由层、镜像同步、每日记录服务、考勤组镜像、流水读写、考勤周期与告警出口。
//
// 每个替身只实现本组件真正调用的方法，其余方法留空；计数与入参全部由测试自行断言，
// 替身本身不保留跨用例状态（每个用例各自构造）。
package daytask

import (
	"context"
	"errors"
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/larkcfg"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/period"
	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// 测试用的固定时刻：2026-11-27 00:05，考勤日为 2026-11-27。
var (
	testNow   = time.Date(2026, 11, 27, 0, 5, 0, 0, time.Local)
	testToday = time.Date(2026, 11, 27, 0, 0, 0, 0, time.Local)
)

// memberCall 是一次 list_user 调用。
type memberCall struct {
	appID     string
	groupID   string
	clockType larkattend.MemberClockType
}

// shiftCall 是一次 user_daily_shifts 调用。
type shiftCall struct {
	appID   string
	userIDs []string
	from    int
	to      int
}

// flowCall 是一次 user_flows 调用。
type flowCall struct {
	appID   string
	userIDs []string
	from    int64
	to      int64
}

// fakeLark 是 larksvc.Service 的替身。
type fakeLark struct {
	apps []larkcfg.App
	// members 是考勤组 id → 需打卡成员的 user_id。
	members map[string][]string
	// memberFailures 是各考勤组 list_user 剩余的失败次数。
	memberFailures map[string]int
	// shifts 是排班接口返回的行。
	shifts []larkattend.UserDailyShift
	// shiftFailures 是排班接口剩余的失败次数。
	shiftFailures int
	// tasks 是 user_tasks 接口返回的打卡结果。
	tasks []larkattend.UserTask
	// taskFailures 是 user_tasks 接口剩余的失败次数。
	taskFailures int
	// flows 是 user_flows 接口返回的流水；flowFailures 是该接口剩余的失败次数。
	flows        []larkattend.UserFlow
	flowFailures int
	// flowCalls 记录 user_flows 的调用入参。
	flowCalls []flowCall
	// memberCalls / shiftCalls / taskCalls 记录调用入参（taskCalls 复用 shiftCall 的形状）。
	memberCalls []memberCall
	shiftCalls  []shiftCall
	taskCalls   []shiftCall
}

// Apps 返回配置的应用清单。
func (f *fakeLark) Apps() []larkcfg.App { return f.apps }

// ListGroups 本测试不涉及。
func (f *fakeLark) ListGroups(context.Context, string) ([]larkattend.GroupMeta, error) {
	return nil, nil
}

// GetGroup 本测试不涉及。
func (f *fakeLark) GetGroup(context.Context, string, string) (*larkattend.GroupDetail, error) {
	return nil, nil
}

// ListShifts 本测试不涉及。
func (f *fakeLark) ListShifts(context.Context, string) ([]larkattend.Shift, error) { return nil, nil }

// GetShift 本测试不涉及。
func (f *fakeLark) GetShift(context.Context, string, string) (*larkattend.Shift, error) {
	return nil, nil
}

// QueryUserTasks 记录入参，按配置的失败次数先失败再返回打卡结果。
func (f *fakeLark) QueryUserTasks(
	_ context.Context, appID string, userIDs []string, from, to int,
) (*larkattend.UserTaskQueryResult, error) {
	f.taskCalls = append(f.taskCalls, shiftCall{
		appID: appID, userIDs: append([]string(nil), userIDs...), from: from, to: to,
	})
	if f.taskFailures > 0 {
		f.taskFailures--
		return nil, errors.New("飞书打卡结果接口不可用")
	}
	return &larkattend.UserTaskQueryResult{Tasks: append([]larkattend.UserTask(nil), f.tasks...)}, nil
}

// QueryUserFlows 记录入参，按配置的失败次数先失败再返回流水。
func (f *fakeLark) QueryUserFlows(
	_ context.Context, appID string, userIDs []string, from, to int64,
) ([]larkattend.UserFlow, error) {
	f.flowCalls = append(f.flowCalls, flowCall{
		appID: appID, userIDs: append([]string(nil), userIDs...), from: from, to: to,
	})
	if f.flowFailures > 0 {
		f.flowFailures--
		return nil, errors.New("飞书打卡流水接口不可用")
	}
	return append([]larkattend.UserFlow(nil), f.flows...), nil
}

// ListGroupMembers 记录入参，按配置的失败次数先失败再返回成员。
func (f *fakeLark) ListGroupMembers(
	_ context.Context, appID, groupID string, clockType larkattend.MemberClockType,
) ([]string, error) {
	f.memberCalls = append(f.memberCalls, memberCall{appID: appID, groupID: groupID, clockType: clockType})
	if left := f.memberFailures[groupID]; left > 0 {
		f.memberFailures[groupID] = left - 1
		return nil, errors.New("飞书考勤组成员接口不可用")
	}
	return append([]string(nil), f.members[groupID]...), nil
}

// QueryUserDailyShifts 记录入参，按配置的失败次数先失败再返回排班。
func (f *fakeLark) QueryUserDailyShifts(
	_ context.Context, appID string, userIDs []string, from, to int,
) ([]larkattend.UserDailyShift, error) {
	f.shiftCalls = append(f.shiftCalls, shiftCall{
		appID: appID, userIDs: append([]string(nil), userIDs...), from: from, to: to,
	})
	if f.shiftFailures > 0 {
		f.shiftFailures--
		return nil, errors.New("飞书排班接口不可用")
	}
	return append([]larkattend.UserDailyShift(nil), f.shifts...), nil
}

// fakeShiftSync 是 shiftsync.Service 的替身：只记录 Run 的调用与结果。
type fakeShiftSync struct {
	runs     int
	runErr   error
	runValue *shiftsync.RunResult
}

// Run 记录一次镜像同步。
func (f *fakeShiftSync) Run(context.Context) (*shiftsync.RunResult, error) {
	f.runs++
	if f.runValue != nil || f.runErr != nil {
		return f.runValue, f.runErr
	}
	return &shiftsync.RunResult{}, nil
}

// LoadShift 本测试不涉及。
func (f *fakeShiftSync) LoadShift(context.Context, string, string) (*entity.Shift, error) {
	return nil, nil
}

// fakeDaily 是 daily.Service 的替身：记录预建、刷新快照与刷新归属的入参，按配置返回结果。
type fakeDaily struct {
	daily.Service
	// prebuildInputs / snapshotInputs / attributionSubjects 记录历次调用的入参。
	prebuildInputs      [][]daily.PrebuildInput
	snapshotInputs      [][]daily.SnapshotInput
	attributionSubjects [][]attribution.Subject
	// attributionErr 非空时刷新归属对每个入参都返回它。
	attributionErr error
	// prebuildOutcomes / snapshotOutcomes 为空时分别按「全部新建」「全部未变」返回。
	prebuildOutcomes []daily.PrebuildOutcome
	snapshotOutcomes []daily.SnapshotOutcome
	// prebuildErr / snapshotErr 非空时该调用直接失败。
	prebuildErr error
	snapshotErr error
}

// Prebuild 记录入参并返回配置的结果（长度必须与入参一致）。
func (f *fakeDaily) Prebuild(_ context.Context, inputs []daily.PrebuildInput) ([]daily.PrebuildOutcome, error) {
	f.prebuildInputs = append(f.prebuildInputs, inputs)
	if f.prebuildErr != nil {
		return nil, f.prebuildErr
	}
	if f.prebuildOutcomes != nil {
		return f.prebuildOutcomes, nil
	}
	outcomes := make([]daily.PrebuildOutcome, len(inputs))
	for i := range outcomes {
		outcomes[i] = daily.PrebuildCreated
	}
	return outcomes, nil
}

// RefreshSnapshot 记录入参并返回配置的结果（长度必须与入参一致）。
func (f *fakeDaily) RefreshSnapshot(
	_ context.Context, inputs []daily.SnapshotInput,
) ([]daily.SnapshotOutcome, error) {
	f.snapshotInputs = append(f.snapshotInputs, inputs)
	if f.snapshotErr != nil {
		return nil, f.snapshotErr
	}
	if f.snapshotOutcomes != nil {
		return f.snapshotOutcomes, nil
	}
	outcomes := make([]daily.SnapshotOutcome, len(inputs))
	for i := range outcomes {
		outcomes[i] = daily.SnapshotUnchanged
	}
	return outcomes, nil
}

// RefreshAttribution 记录入参；配置了 attributionErr 时每个入参都返回它，否则全部成功。
func (f *fakeDaily) RefreshAttribution(_ context.Context, subjects []attribution.Subject) []error {
	f.attributionSubjects = append(f.attributionSubjects, subjects)
	errs := make([]error, len(subjects))
	for i := range errs {
		errs[i] = f.attributionErr
	}
	return errs
}

// fakeGroupStore 是 store 的替身，记录查询的组类型。
type fakeGroupStore struct {
	groups []*entity.Group
	err    error
	types  []int
	// queried 报告 LoadGroups 是否被调用。
	queried bool
}

// LoadGroups 记录组类型筛选并返回配置的镜像行。
func (f *fakeGroupStore) LoadGroups(_ context.Context, groupTypes []int) ([]*entity.Group, error) {
	f.queried = true
	f.types = append([]int(nil), groupTypes...)
	if f.err != nil {
		return nil, f.err
	}
	return f.groups, nil
}

// fakeAlert 记录发出的告警种类与正文。
type fakeAlert struct {
	kinds   []opsalert.Kind
	details []string
}

// Notify 记录一条告警。
func (f *fakeAlert) Notify(_ context.Context, kind opsalert.Kind, detail string) {
	f.kinds = append(f.kinds, kind)
	f.details = append(f.details, detail)
}

// backfillCall 是一次流水回填 UPDATE 的入参。
type backfillCall struct {
	user  flowUser
	emp   Employee
	since time.Time
}

// fakeFlowStore 是 flowStore 的替身：记录查询与回填调用。
type fakeFlowStore struct {
	// users 是未解析流水涉及的飞书用户。
	users []flowUser
	// listErr / backfillErr 非空时对应调用直接失败。
	listErr     error
	backfillErr error
	// affected 是每次回填返回的改动行数。
	affected int
	// lists 是 ListUnresolvedFlowUsers 的调用次数，sinces 记录其入参。
	lists  int
	sinces []time.Time
	// backfills 记录每次回填的入参。
	backfills []backfillCall
	// inserted 记录补拉流水写入的行；insertErr 非空时写入直接失败。
	inserted  [][]*do.Flow
	insertErr error
}

// ListUnresolvedFlowUsers 记录一次查询并返回配置的用户。
func (f *fakeFlowStore) ListUnresolvedFlowUsers(_ context.Context, since time.Time) ([]flowUser, error) {
	f.lists++
	f.sinces = append(f.sinces, since)
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]flowUser(nil), f.users...), nil
}

// BackfillFlowEmployee 记录一次回填。
func (f *fakeFlowStore) BackfillFlowEmployee(_ context.Context, user flowUser, emp Employee, since time.Time) (int, error) {
	f.backfills = append(f.backfills, backfillCall{user: user, emp: emp, since: since})
	if f.backfillErr != nil {
		return 0, f.backfillErr
	}
	return f.affected, nil
}

// InsertFlowsIgnore 记录一次补拉流水写入，按全部新写入返回行数。
func (f *fakeFlowStore) InsertFlowsIgnore(_ context.Context, rows []*do.Flow) (int, error) {
	f.inserted = append(f.inserted, rows)
	if f.insertErr != nil {
		return 0, f.insertErr
	}
	return len(rows), nil
}

// fakePeriod 是 period.Service 的替身：固定返回配置的周期，并记录查询的租户。
type fakePeriod struct {
	current period.Period
	tenants []int
}

// StartDay 本测试不涉及，返回默认值。
func (f *fakePeriod) StartDay(context.Context, int) int { return period.DefaultStartDay }

// PeriodOf 记录租户并返回配置的周期。
func (f *fakePeriod) PeriodOf(_ context.Context, tenantID int, _ time.Time) period.Period {
	f.tenants = append(f.tenants, tenantID)
	return f.current
}

// defaultPeriod 返回 testNow 所在的默认周期（2026-11-26 ~ 2026-12-25）。
func defaultPeriod(t *testing.T) *fakePeriod {
	t.Helper()
	current, err := period.CalcPeriod(testNow, period.DefaultStartDay)
	if err != nil {
		t.Fatalf("计算测试周期失败：%v", err)
	}
	return &fakePeriod{current: current}
}

// testService 用替身构造被测组件：时钟固定、重试间隔为 0（不真的等 30 秒）。
func testService(
	t *testing.T, store *fakeGroupStore, lark *fakeLark, sync *fakeShiftSync, dailySvc *fakeDaily,
	emps map[string]map[string]Employee,
) (*serviceImpl, *fakeAlert) {
	t.Helper()
	alert := &fakeAlert{}
	if dailySvc == nil {
		dailySvc = &fakeDaily{}
	}
	svc := newService(lark, sync, dailySvc, func(_ context.Context, appID string, userIDs []string) (map[string]Employee, error) {
		resolved := make(map[string]Employee, len(userIDs))
		for _, userID := range userIDs {
			if emp, found := emps[appID][userID]; found {
				resolved[userID] = emp
			}
		}
		return resolved, nil
	}, defaultPeriod(t), alert, store)
	svc.now = func() time.Time { return testNow }
	svc.retryDelay = 0
	// 默认不碰数据库：需要断言回填的用例自行替换成带数据的替身。
	svc.flows = &fakeFlowStore{}
	return svc, alert
}

// groupOf 构造一条考勤组镜像行。
func groupOf(appID, groupID string, groupType int) *entity.Group {
	return &entity.Group{AppId: appID, GroupId: groupID, GroupName: groupID, GroupType: groupType}
}

// shiftRow 构造一条排班行。
func shiftRow(userID, groupID, shiftID string, day time.Time) larkattend.UserDailyShift {
	return larkattend.UserDailyShift{
		UserID:  userID,
		GroupID: groupID,
		ShiftID: shiftID,
		Month:   day.Year()*100 + int(day.Month()),
		DayNo:   day.Day(),
	}
}
