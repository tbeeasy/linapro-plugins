// 本文件覆盖「刷新归属」的编排（设计 D22 ③，任务 8.4f）：批量查询次数、补写流水、
// 缺行时调用预建并推迟、休息日与默认班次不改、读写出错时的整批失败语义。
//
// 替身 fakeStore 同时被 daily_build_test.go / daily_prebuild_test.go / daily_snapshot_test.go /
// daily_settle_test.go / daily_rejudge_test.go 复用：每个测试各自构造一份，不共享状态
// （.agents/rules/testing.md「单元测试必须自包含且顺序无关」）。
package daily

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
)

// 测试用的应用、租户与员工。
const (
	testAppID  = "cli_attend_test"
	testTenant = 3
)

// fakeStore 是 store 的替身：记录每次调用的入参与次数，并按预设数据返回。
//
// 三条写入路径各自记录：inserted（预建）、snapshotted（刷新快照）、rows（刷新归属 / 重算）。
// 预建与归属都会把写下的列并回 dailies，模拟下一次读库能读到，便于连跑两轮。
type fakeStore struct {
	flows   map[string]*entity.Flow
	shifts  map[shiftKey]*entity.Shift
	dailies map[dailyKey]*entity.Daily
	docs    []*entity.Document
	// fetcher 是班次补拉替身；nil 表示补拉永远失败。
	fetcher *fakeShiftSource

	loadedRecordIDs []string
	loadedShiftKeys []shiftKey
	loadedDailyKeys []dailyKey
	loadedDocs      documentQuery
	backfilledFlows []*do.Flow

	loadFlowCalls    int
	loadShiftCalls   int
	loadDailyCalls   int
	loadDocCalls     int
	upsertCalls      int
	attributionCalls int
	insertCalls      int
	snapshotCalls    int
	flowInsertCalls  int
	txCalls          int
	lockCalls        int

	rows        []*do.Daily
	inserted    []*do.Daily
	snapshotted []*do.Daily
	lockedKeys  []dailyKey

	loadErr       error
	upsertErr     error
	insertErr     error
	snapshotErr   error
	flowInsertErr error
	txErr         error
	lockErr       error

	// lockRows 非空时用它代替 dailies 作为「加锁后读到的最新行」，用于模拟预读之后对方刚提交的写入。
	lockRows map[dailyKey]*entity.Daily

	settleCandidates   []*entity.Daily
	settleClosedBefore time.Time
	markedIDs          []int64
	listSettleCalls    int
	markSettleCalls    int
	settleErr          error
}

// LoadFlows 记录入参并返回命中的流水。
func (f *fakeStore) LoadFlows(_ context.Context, recordIDs []string) (map[string]*entity.Flow, error) {
	f.loadFlowCalls++
	f.loadedRecordIDs = recordIDs
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	found := make(map[string]*entity.Flow, len(recordIDs))
	for _, id := range recordIDs {
		if flow, ok := f.flows[id]; ok {
			found[id] = flow
		}
	}
	return found, nil
}

// LoadShifts 记录入参并返回命中的班次镜像。
func (f *fakeStore) LoadShifts(_ context.Context, keys []shiftKey) (map[shiftKey]*entity.Shift, error) {
	f.loadShiftCalls++
	f.loadedShiftKeys = keys
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	found := make(map[shiftKey]*entity.Shift, len(keys))
	for _, key := range keys {
		if shift, ok := f.shifts[key]; ok {
			found[key] = shift
		}
	}
	return found, nil
}

// LoadDailies 记录入参并返回命中的已有每日记录。
func (f *fakeStore) LoadDailies(_ context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error) {
	f.loadDailyCalls++
	f.loadedDailyKeys = keys
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	found := make(map[dailyKey]*entity.Daily, len(keys))
	for _, key := range keys {
		if row, ok := f.dailies[key]; ok {
			found[key] = row
		}
	}
	return found, nil
}

// Transaction 记录一次事务，并按替身语义直接执行闭包（替身没有真实事务）。
func (f *fakeStore) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	f.txCalls++
	if f.txErr != nil {
		return f.txErr
	}
	return fn(ctx)
}

// LockDailies 记录被加锁的唯一键，返回「加锁后读到的最新行」。
//
// lockRows 非空时用它模拟预读之后对方刚提交的写入；否则与 LoadDailies 读同一份数据。
func (f *fakeStore) LockDailies(_ context.Context, keys []dailyKey) (map[dailyKey]*entity.Daily, error) {
	f.lockCalls++
	f.lockedKeys = keys
	if f.lockErr != nil {
		return nil, f.lockErr
	}
	source := f.dailies
	if f.lockRows != nil {
		source = f.lockRows
	}
	found := make(map[dailyKey]*entity.Daily, len(keys))
	for _, key := range keys {
		if row, ok := source[key]; ok {
			found[key] = row
		}
	}
	return found, nil
}

// LoadDocuments 记录入参并返回预设单据。
func (f *fakeStore) LoadDocuments(_ context.Context, query documentQuery) ([]*entity.Document, error) {
	f.loadDocCalls++
	f.loadedDocs = query
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return f.docs, nil
}

// UpsertDailies 记录整行覆盖写入（审批后重算与整行重算用）。
func (f *fakeStore) UpsertDailies(_ context.Context, rows []*do.Daily) error {
	f.upsertCalls++
	f.rows = rows
	f.store(rows, pathSnapshot)
	return f.upsertErr
}

// InsertDailiesIgnore 记录预建插入，并把新行并进 dailies（模拟下一次能读到）。
func (f *fakeStore) InsertDailiesIgnore(_ context.Context, rows []*do.Daily) error {
	f.insertCalls++
	f.inserted = append(f.inserted, rows...)
	if f.insertErr != nil {
		return f.insertErr
	}
	f.store(rows, pathPrebuild)
	return nil
}

// UpsertAttribution 记录归属写入。
func (f *fakeStore) UpsertAttribution(_ context.Context, rows []*do.Daily) error {
	f.attributionCalls++
	f.rows = rows
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.store(rows, pathAttribution)
	return nil
}

// UpsertSnapshot 记录快照刷新写入。
func (f *fakeStore) UpsertSnapshot(_ context.Context, rows []*do.Daily) error {
	f.snapshotCalls++
	f.snapshotted = append(f.snapshotted, rows...)
	if f.snapshotErr != nil {
		return f.snapshotErr
	}
	f.store(rows, pathSnapshot)
	return nil
}

// InsertFlowsIgnore 记录补写的流水，并让后续归属能读到它们。
func (f *fakeStore) InsertFlowsIgnore(_ context.Context, rows []*do.Flow) error {
	f.flowInsertCalls++
	f.backfilledFlows = append(f.backfilledFlows, rows...)
	if f.flowInsertErr != nil {
		return f.flowInsertErr
	}
	return nil
}

// 写入路径：替身按路径只把该路径负责的列并回 dailies。
type writePath int

const (
	// pathPrebuild 是「按人预建」：只插新行，写快照与初值。
	pathPrebuild writePath = iota
	// pathAttribution 是「刷新归属」：只写归属列与判定列。
	pathAttribution
	// pathSnapshot 是「刷新排班快照」：写班次 id、快照与判定列。
	pathSnapshot
)

// store 把写入的行并进 dailies，模拟下一次读库读得到刚写下的列。
func (f *fakeStore) store(rows []*do.Daily, path writePath) {
	if f.dailies == nil {
		f.dailies = make(map[dailyKey]*entity.Daily, len(rows))
	}
	for _, row := range rows {
		key := dailyKey{
			tenantID: anyInt(row.TenantId),
			empID:    anyInt64(row.EmpId),
			workDate: anyTime(row.WorkDate).Format(dateLayout),
		}
		existing, found := f.dailies[key]
		if !found {
			existing = &entity.Daily{TenantId: key.tenantID, EmpId: key.empID}
			f.dailies[key] = existing
		}
		mergeEntityFromDO(existing, row, path)
	}
}

// ListSettleCandidates 记录入参并返回预设候选。
func (f *fakeStore) ListSettleCandidates(
	_ context.Context, cutoff time.Time, _ int,
) ([]*entity.Daily, error) {
	f.listSettleCalls++
	f.settleClosedBefore = cutoff
	if f.settleErr != nil {
		return nil, f.settleErr
	}
	return f.settleCandidates, nil
}

// MarkSettled 记录被标记的记录 id。
func (f *fakeStore) MarkSettled(_ context.Context, ids []int64, _ time.Time) error {
	f.markSettleCalls++
	f.markedIDs = ids
	return f.settleErr
}

// fakeShiftSource 是班次补拉替身：命中 mirrors 时返回镜像行，否则返回 err。
type fakeShiftSource struct {
	mirrors map[shiftKey]*entity.Shift
	err     error
	calls   []shiftKey
}

// LoadShift 记录补拉请求并返回预设结果。
func (s *fakeShiftSource) LoadShift(_ context.Context, appID, shiftID string) (*entity.Shift, error) {
	key := shiftKey{appID: appID, shiftID: shiftID}
	s.calls = append(s.calls, key)
	if s.err != nil {
		return nil, s.err
	}
	if shift, found := s.mirrors[key]; found {
		return shift, nil
	}
	return nil, errors.New("镜像与飞书都查不到该班次")
}

// mergeEntityFromDO 把写入行里有的列并到实体上，模拟一次 partial upsert 之后的库内状态。
//
// 关键点：DO 里为 nil 的列在这个路径的列清单里就是「写成默认值（NULL / 0 / 空串）」，
// 而不是「没写这一列」。因此按写入路径区分：只有该路径负责的列才参与合并（含清空），
// 其余列保持库里的旧值——这正是「归属改不到快照」在替身里的体现。
func mergeEntityFromDO(existing *entity.Daily, row *do.Daily, path writePath) {
	if value := anyTime(row.WorkDate); value != nil {
		existing.WorkDate = *value
	}
	if path != pathAttribution {
		existing.ScheduleStatus = anyInt(row.ScheduleStatus)
		existing.GroupId = anyString(row.GroupId)
		existing.ShiftId = anyString(row.ShiftId)
		existing.ShiftName = anyString(row.ShiftName)
		existing.ShiftOnTime = anyTime(row.ShiftOnTime)
		existing.ShiftOffTime = anyTime(row.ShiftOffTime)
		existing.CheckinWindowStart = anyTime(row.CheckinWindowStart)
		existing.CheckinWindowEnd = anyTime(row.CheckinWindowEnd)
		existing.CheckoutWindowStart = anyTime(row.CheckoutWindowStart)
		existing.CheckoutWindowEnd = anyTime(row.CheckoutWindowEnd)
		existing.RestSegments = anyString(row.RestSegments)
		existing.LateMinutesAsLate = anyInt(row.LateMinutesAsLate)
		existing.LateMinutesAsSeriousLate = anyInt(row.LateMinutesAsSeriousLate)
		existing.LateMinutesAsLack = anyInt(row.LateMinutesAsLack)
		existing.EarlyMinutesAsEarly = anyInt(row.EarlyMinutesAsEarly)
		existing.EarlyMinutesAsLack = anyInt(row.EarlyMinutesAsLack)
		existing.IsFlexible = anyInt(row.IsFlexible)
		existing.FlexibleMinutes = anyInt(row.FlexibleMinutes)
		existing.LateOffLateOnRule = anyString(row.LateOffLateOnRule)
	}
	if path != pathPrebuild {
		existing.CheckInRecordId = anyString(row.CheckInRecordId)
		existing.CheckOutRecordId = anyString(row.CheckOutRecordId)
		existing.CheckInTime = anyTime(row.CheckInTime)
		existing.CheckOutTime = anyTime(row.CheckOutTime)
		existing.CheckInIsField = anyInt(row.CheckInIsField)
		existing.CheckOutIsField = anyInt(row.CheckOutIsField)
	}
	existing.CheckInStatus = anyInt(row.CheckInStatus)
	existing.CheckOutStatus = anyInt(row.CheckOutStatus)
	existing.LateMinutes = anyInt(row.LateMinutes)
	existing.EarlyMinutes = anyInt(row.EarlyMinutes)
	existing.CheckInLeaveType = anyInt(row.CheckInLeaveType)
	existing.CheckOutLeaveType = anyInt(row.CheckOutLeaveType)
	existing.CheckInDocNo = anyString(row.CheckInDocNo)
	existing.CheckOutDocNo = anyString(row.CheckOutDocNo)
	existing.Status = anyInt(row.Status)
	existing.RecalculatedAt = anyTime(row.RecalculatedAt)
	if path == pathAttribution {
		existing.Remark = anyString(row.Remark)
	}
}

// anyInt 取 DO 里的整数列；类型不符按 0。
func anyInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	default:
		return 0
	}
}

// anyInt64 取 DO 里的 int64 列。
func anyInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	default:
		return 0
	}
}

// anyString 取 DO 里的字符串列。
func anyString(value any) string {
	text, _ := value.(string)
	return text
}

// anyTime 取 DO 里的时间列；nil 或类型不符返回 nil。
func anyTime(value any) *time.Time {
	switch typed := value.(type) {
	case time.Time:
		return &typed
	case *time.Time:
		return typed
	default:
		return nil
	}
}

// testShift 是判定用的标准班次：09:30–18:30，迟到阈值 0、严重迟到 60、按缺卡计 120，
// 早退阈值 0、按缺卡计 120，上班提前 60 分钟、下班延后 60 分钟。
func testShift(shiftID string) *entity.Shift {
	return &entity.Shift{
		AppId:                    testAppID,
		ShiftId:                  shiftID,
		ShiftName:                "标准班",
		OnMinutes:                9*60 + 30,
		OffMinutes:               18*60 + 30,
		OnAdvanceMinutes:         60,
		OffDelayMinutes:          60,
		LateMinutesAsSeriousLate: 60,
		LateMinutesAsLack:        120,
		EarlyMinutesAsLack:       120,
	}
}

// testFlow 构造一条场内打卡流水。
func testFlow(recordID string, checkTime time.Time, field int) *entity.Flow {
	return &entity.Flow{RecordId: recordID, CheckTime: &checkTime, IsField: field}
}

// testTask 构造一条 user_tasks 结果：一个正常班段，上下班卡 record_id 可以为空。
func testTask(day time.Time, shiftID, inID, outID string) larkattend.UserTask {
	return larkattend.UserTask{
		UserID:  "u-" + strconv.FormatInt(day.Unix(), 10),
		Day:     dayInt(day),
		GroupID: "7647",
		ShiftID: shiftID,
		Tasks: []larkattend.UserTaskResult{
			{CheckInRecordID: inID, CheckOutRecordID: outID, TaskShiftType: 0},
		},
	}
}

// testTaskWithRecords 构造一条带完整流水对象的 user_tasks 结果（飞书随打卡结果一起返回）。
func testTaskWithRecords(day time.Time, shiftID string, in, out *larkattend.UserFlow) larkattend.UserTask {
	task := testTask(day, shiftID, "", "")
	if in != nil {
		task.Tasks[0].CheckInRecordID = in.RecordID
		task.Tasks[0].CheckInRecord = in
	}
	if out != nil {
		task.Tasks[0].CheckOutRecordID = out.RecordID
		task.Tasks[0].CheckOutRecord = out
	}
	return task
}

// testLarkFlow 构造一条飞书随 user_tasks 返回的流水对象。
func testLarkFlow(recordID string, checkTime time.Time, field bool) *larkattend.UserFlow {
	return &larkattend.UserFlow{
		RecordID:  recordID,
		CheckTime: strconv.FormatInt(checkTime.Unix(), 10),
		IsField:   field,
	}
}

// dayInt 把日期转换成 user_tasks 的 yyyyMMdd 整数。
func dayInt(day time.Time) int {
	value, err := strconv.Atoi(day.Format(taskDayLayout))
	if err != nil {
		panic(err)
	}
	return value
}

// testSubject 构造一条待归属输入。
func testSubject(empID int64, workDate time.Time, tasks ...larkattend.UserTask) attribution.Subject {
	return attribution.Subject{
		Marker: pendingqMarker(empID, workDate),
		Tasks:  tasks,
	}
}

// pendingqMarker 构造一条与 empID、workDate 对应的待归属标记。
func pendingqMarker(empID int64, workDate time.Time) pendingq.Marker {
	return pendingq.Marker{
		AppID:      testAppID,
		TenantID:   testTenant,
		EmpID:      empID,
		LarkUserID: "u-" + strconv.FormatInt(empID, 10),
		WorkDate:   workDate.Format(dateLayout),
	}
}

// morning 返回某天 hh:mm 的时间。
func morning(day time.Time, hour, minute int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.Local)
}

// timePtr 返回时间指针，便于构造已有记录。
func timePtr(value time.Time) *time.Time {
	return &value
}

// testDaily 构造一条已有的每日记录（已按某个班次写好快照）。
func testDaily(empID int64, workDate time.Time, shiftID string) *entity.Daily {
	return testDailyWithShift(empID, workDate, testShift(shiftID))
}

// testDailyWithShift 用给定的班次定义构造已有记录，便于测晚走晚到这类依赖班次规则的场景。
func testDailyWithShift(empID int64, workDate time.Time, shift *entity.Shift) *entity.Daily {
	row := &entity.Daily{
		TenantId:       testTenant,
		EmpId:          empID,
		WorkDate:       workDate,
		ScheduleStatus: int(docenum.ScheduleShifted),
		Status:         int(processPending),
		ShiftId:        shift.ShiftId,
	}
	snapshot := fillSnapshotFor(snapshotRow(), shift, workDate)
	applySnapshotEntity(row, snapshot, shift)
	return row
}

// snapshotRow 返回用于复用 fillSnapshot 的临时 DO。
func snapshotRow() *do.Daily {
	return &do.Daily{}
}

// snapshotColumns 是 fillSnapshot 写进 DO 的快照列，测试里需要把它们搬回实体。
type snapshotColumns struct {
	shiftSnapshot
	name          string
	shiftID       string
	restSegments  string
	lateOffLateOn string
}

// fillSnapshotFor 在临时 DO 上执行 fillSnapshot 并取回快照值。
func fillSnapshotFor(row *do.Daily, shift *entity.Shift, workDate time.Time) snapshotColumns {
	snapshot := fillSnapshot(row, shift, workDate)
	return snapshotColumns{
		shiftSnapshot: snapshot,
		name:          shift.ShiftName,
		shiftID:       shift.ShiftId,
		restSegments:  shift.RestSegments,
		lateOffLateOn: shift.LateOffLateOnRule,
	}
}

// applySnapshotEntity 把快照值写回实体，模拟「这一行早就按该班次建好」。
func applySnapshotEntity(row *entity.Daily, snapshot snapshotColumns, shift *entity.Shift) {
	row.ShiftName = snapshot.name
	row.ShiftOnTime = timePtr(snapshot.onTime)
	row.ShiftOffTime = timePtr(snapshot.offTime)
	row.CheckinWindowEnd = timePtr(snapshot.checkinWindowEnd)
	row.CheckoutWindowEnd = timePtr(snapshot.checkoutWindowEnd)
	row.CheckinWindowStart = timePtr(snapshot.onTime.Add(-time.Duration(shift.OnAdvanceMinutes) * time.Minute))
	row.CheckoutWindowStart = timePtr(snapshot.offTime)
	row.RestSegments = snapshot.restSegments
	row.LateMinutesAsLate = shift.LateMinutesAsLate
	row.LateMinutesAsSeriousLate = shift.LateMinutesAsSeriousLate
	row.LateMinutesAsLack = shift.LateMinutesAsLack
	row.EarlyMinutesAsEarly = shift.EarlyMinutesAsEarly
	row.EarlyMinutesAsLack = shift.EarlyMinutesAsLack
	row.IsFlexible = shift.IsFlexible
	row.FlexibleMinutes = shift.FlexibleMinutes
	row.LateOffLateOnRule = snapshot.lateOffLateOn
}

// newTestService 返回注入替身、时钟固定在 now 的服务。
//
// store.fetcher 为空时传真正的 nil：`(*fakeShiftSource)(nil)` 装进接口会变成非 nil，
// 生产代码会以为「装配了补拉能力」而去调用一个 nil 接收者。
// dailyRowsMap 把实体按唯一键建成替身里的库内行，供预读与加锁读取共用。
func dailyRowsMap(rows ...*entity.Daily) map[dailyKey]*entity.Daily {
	out := make(map[dailyKey]*entity.Daily, len(rows))
	for _, row := range rows {
		out[dailyKey{
			tenantID: row.TenantId,
			empID:    row.EmpId,
			workDate: row.WorkDate.Format(dateLayout),
		}] = row
	}
	return out
}

// newTestService 用给定替身与时钟构造实现体，供各用例显式调用。
//
// 重拉用的飞书查询、身份解析与告警在这里都不装配（nil）：预建、归属与判定的用例不该触发飞书调用，
// 装配了反而会掩盖「哪一步打了网络」。结算用例单独构造带飞书替身的实现体。
func newTestService(store *fakeStore, now time.Time) *serviceImpl {
	var source shiftSource
	if store.fetcher != nil {
		source = store.fetcher
	}
	svc := newService(store, source, nil, nil, nil)
	svc.now = func() time.Time { return now }
	return svc
}

// writeRound 模拟 worker 的两轮：第一轮缺行时由预建补建并把标记推迟，第二轮写归属。
//
// 与真实链路的差别只有「推迟」这一步：测试直接在同一个调用里重放一次归属。
func writeRound(t *testing.T, store *fakeStore, now time.Time, subjects []attribution.Subject) []error {
	t.Helper()
	svc := newTestService(store, now)
	errs := svc.RefreshAttribution(context.Background(), subjects)
	if hasPostponed(errs) {
		store.rows = nil
		errs = svc.RefreshAttribution(context.Background(), subjects)
	}
	return errs
}

// hasPostponed 报告结果里是否有「等下一轮」的标记。
func hasPostponed(errs []error) bool {
	for _, err := range errs {
		if errors.Is(err, attribution.ErrSubjectPostponed) {
			return true
		}
	}
	return false
}

// rowOf 取出一行写入结果，找不到时终止测试。
func rowOf(t *testing.T, rows []*do.Daily, empID int64, workDate time.Time) *do.Daily {
	t.Helper()
	want := workDate.Format(dateLayout)
	for _, row := range rows {
		stored, ok := row.WorkDate.(time.Time)
		if !ok {
			continue
		}
		if anyInt64(row.EmpId) == empID && stored.Format(dateLayout) == want {
			return row
		}
	}
	t.Fatalf("没有找到员工 %d 考勤日 %s 的记录，实际 %d 行", empID, want, len(rows))
	return nil
}

// stringOf 取出 DO 的字符串列。
func stringOf(t *testing.T, value any, column string) string {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("列 %s 期望字符串，实际 %T", column, value)
	}
	return text
}

// intOf 取出 DO 的整数列。
func intOf(t *testing.T, value any, column string) int {
	t.Helper()
	number, ok := value.(int)
	if !ok {
		t.Fatalf("列 %s 期望整数，实际 %T", column, value)
	}
	return number
}

// TestRefreshAttributionUsesFixedQueryCount 校验一批 40 人只做固定次数的批量读写，次数与人数无关。
//
// 归属路径不读班次镜像：归属不写快照，判定用记录里已有的快照列（设计 D22「谁可以改哪些列」）。
func TestRefreshAttributionUsesFixedQueryCount(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			flows:   map[string]*entity.Flow{},
			dailies: map[dailyKey]*entity.Daily{},
		}
		now      = workDate.AddDate(0, 0, 2)
		subjects = make([]attribution.Subject, 0, 40)
	)
	for i := int64(1); i <= 40; i++ {
		var (
			inID  = "in-" + strconv.FormatInt(i, 10)
			outID = "out-" + strconv.FormatInt(i, 10)
		)
		store.flows[inID] = testFlow(inID, morning(workDate, 9, 30), 0)
		store.flows[outID] = testFlow(outID, morning(workDate, 18, 30), 0)
		store.dailies[dailyKey{tenantID: testTenant, empID: i, workDate: workDate.Format(dateLayout)}] =
			testDaily(i, workDate, "1001")
		subjects = append(subjects, testSubject(i, workDate, testTask(workDate, "1001", inID, outID)))
	}

	errs := newTestService(store, now).RefreshAttribution(context.Background(), subjects)

	for i, err := range errs {
		if err != nil {
			t.Fatalf("第 %d 个员工归属失败：%v", i, err)
		}
	}
	if store.loadFlowCalls != 1 || store.loadDailyCalls != 1 || store.loadDocCalls != 1 {
		t.Fatalf("批量读取应各 1 次，实际 流水=%d 每日记录=%d 单据=%d",
			store.loadFlowCalls, store.loadDailyCalls, store.loadDocCalls)
	}
	if store.loadShiftCalls != 0 {
		t.Fatalf("归属不应读班次镜像，实际读了 %d 次", store.loadShiftCalls)
	}
	if store.txCalls != 1 || store.lockCalls != 1 {
		t.Fatalf("归属应在 1 个事务里加锁 1 次，实际 事务=%d 加锁=%d", store.txCalls, store.lockCalls)
	}
	if store.attributionCalls != 1 || len(store.rows) != 40 {
		t.Fatalf("归属应 1 次批量写入 40 行，实际 %d 次 %d 行", store.attributionCalls, len(store.rows))
	}
	if store.insertCalls != 0 {
		t.Fatalf("已有记录时不应触发预建，实际插入 %d 次", store.insertCalls)
	}
}

// TestRefreshAttributionJudgesFromLockedRow 校验判定用的是加锁后读到的最新行（design D22「行锁」）。
//
// 场景：预读之后、加锁之前，排班刷新刚把快照从 09:30 上班换成 10:30 上班。worker 必须按新快照判 10:00 的
// 打卡为正常；若沿用预读的旧快照，就会写出「快照是新的、判定是按旧班次算的」的行，而且这行已完成，
// 后面没有任务再改它。
func TestRefreshAttributionJudgesFromLockedRow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		empID    = int64(88)
		inID     = "in-88"
		late     = testShift("1002")
	)
	late.OnMinutes = 10*60 + 30
	late.OffMinutes = 19*60 + 30
	var store = &fakeStore{
		flows: map[string]*entity.Flow{inID: testFlow(inID, morning(workDate, 10, 0), 0)},
		// 预读看到旧快照（09:30 上班），加锁读到的是排班刷新刚提交的新快照（10:30 上班）。
		dailies:  dailyRowsMap(testDaily(empID, workDate, "1001")),
		lockRows: dailyRowsMap(testDailyWithShift(empID, workDate, late)),
	}
	errs := newTestService(store, workDate.AddDate(0, 0, 2)).
		RefreshAttribution(context.Background(), []attribution.Subject{
			testSubject(empID, workDate, testTask(workDate, "1002", inID, "")),
		})
	if errs[0] != nil {
		t.Fatalf("归属失败：%v", errs[0])
	}
	if store.txCalls != 1 || store.lockCalls != 1 {
		t.Fatalf("应在 1 个事务里加锁 1 次，实际 事务=%d 加锁=%d", store.txCalls, store.lockCalls)
	}
	row := rowOf(t, store.rows, empID, workDate)
	if status := intOf(t, row.CheckInStatus, "check_in_status"); status != int(statusNormal) {
		t.Fatalf("10:00 打卡应按加锁后读到的新快照（10:30 上班）判正常，实际 %d", status)
	}
	if minutes := intOf(t, row.LateMinutes, "late_minutes"); minutes != 0 {
		t.Fatalf("按新快照判定迟到分钟应为 0，实际 %d", minutes)
	}
	if written := stringOf(t, row.CheckInRecordId, "check_in_record_id"); written != inID {
		t.Fatalf("归属应写入打卡流水 %s，实际 %q", inID, written)
	}
}

// TestRefreshAttributionPrebuildsMissingDay 校验考勤日缺行时调用预建补建，并把标记推迟到下一轮。
func TestRefreshAttributionPrebuildsMissingDay(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{shifts: map[shiftKey]*entity.Shift{
			{appID: testAppID, shiftID: "1001"}: testShift("1001"),
		}}
		now = workDate.AddDate(0, 0, 1)
	)
	errs := newTestService(store, now).RefreshAttribution(context.Background(), []attribution.Subject{
		testSubject(7, workDate, testTask(workDate, "1001", "", "")),
	})

	if !errors.Is(errs[0], attribution.ErrSubjectPostponed) {
		t.Fatalf("缺行时应返回「下一轮再归属」，实际 %v", errs[0])
	}
	if store.insertCalls != 1 || len(store.inserted) != 1 {
		t.Fatalf("应由预建补建 1 行，实际 %d 次 %d 行", store.insertCalls, len(store.inserted))
	}
	inserted := rowOf(t, store.inserted, 7, workDate)
	if intOf(t, inserted.ScheduleStatus, "schedule_status") != int(docenum.ScheduleShifted) {
		t.Fatalf("飞书返回有班次时应建有班次记录，实际 %v", inserted.ScheduleStatus)
	}
	if intOf(t, inserted.Status, "status") != int(processPending) ||
		intOf(t, inserted.CheckInStatus, "check_in_status") != int(statusUndecided) {
		t.Fatalf("预建只写快照与初值：应待处理、两端未判定，实际 status=%v in=%v",
			inserted.Status, inserted.CheckInStatus)
	}
	if len(store.rows) != 0 {
		t.Fatalf("缺行这一轮不应写归属，实际写了 %d 行", len(store.rows))
	}

	// 第二轮：记录已在，归属照常写入。
	store.rows = nil
	errs = newTestService(store, now).RefreshAttribution(context.Background(), []attribution.Subject{
		testSubject(7, workDate, testTask(workDate, "1001", "", "")),
	})
	if errs[0] != nil {
		t.Fatalf("第二轮应归属成功，实际 %v", errs[0])
	}
	if len(store.rows) != 1 {
		t.Fatalf("第二轮应写 1 行归属，实际 %d 行", len(store.rows))
	}
}

// TestRefreshAttributionDropsUnbuildableDay 校验预建判定不应建记录时返回「移出标记」。
func TestRefreshAttributionDropsUnbuildableDay(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{}
	)
	errs := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			// 排到默认班次 "9"：不建行，标记应移出队列。
			testSubject(8, workDate, testTask(workDate, defaultShiftID, "", "")),
		})

	if !errors.Is(errs[0], attribution.ErrSubjectDropped) {
		t.Fatalf("排到默认班次时应移出标记，实际 %v", errs[0])
	}
	if len(store.inserted) != 0 {
		t.Fatalf("默认班次不应建记录，实际建了 %d 行", len(store.inserted))
	}
}

// TestRefreshAttributionBackfillsMissingFlow 校验用 user_tasks 带出的完整流水对象补本地缺失的流水。
func TestRefreshAttributionBackfillsMissingFlow(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		inAt     = morning(workDate, 9, 40)
		outAt    = morning(workDate, 18, 20)
		store    = &fakeStore{
			flows: map[string]*entity.Flow{}, // 本地一条都没有：事件丢失
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 9, workDate: workDate.Format(dateLayout)}: testDaily(9, workDate, "1001"),
			},
		}
	)
	errs := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			testSubject(9, workDate, testTaskWithRecords(workDate, "1001",
				testLarkFlow("in-9", inAt, true), testLarkFlow("out-9", outAt, false))),
		})

	if errs[0] != nil {
		t.Fatalf("补到流水后归属应成功，实际 %v", errs[0])
	}
	if store.flowInsertCalls != 1 || len(store.backfilledFlows) != 2 {
		t.Fatalf("应补写 2 条流水，实际 %d 次 %d 条", store.flowInsertCalls, len(store.backfilledFlows))
	}
	for _, row := range store.backfilledFlows {
		if row.EmployeeNo != nil || row.RiskResult != nil || row.EventId != nil {
			t.Fatalf("补写的流水 employee_no / risk_result / event_id 应留空，实际 %+v", row)
		}
	}
	row := rowOf(t, store.rows, 9, workDate)
	if stringOf(t, row.CheckInRecordId, "check_in_record_id") != "in-9" {
		t.Fatalf("上班卡应记为 in-9，实际 %v", row.CheckInRecordId)
	}
	if row.CheckInTime == nil || !row.CheckInTime.Equal(inAt) {
		t.Fatalf("上班时间应取补写流水的时间，实际 %v", row.CheckInTime)
	}
	if intOf(t, row.CheckInIsField, "check_in_is_field") != 1 {
		t.Fatalf("外勤标记应取补写流水，实际 %v", row.CheckInIsField)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusLate) {
		t.Fatalf("09:40 打卡应判迟到（迟到阈值 0），实际 %v", row.CheckInStatus)
	}
	if stringOf(t, row.Remark, "remark") != "" {
		t.Fatalf("流水补上后不应再记缺失备注，实际 %v", row.Remark)
	}
}

// TestRefreshAttributionKeepsPrebuiltSnapshot 是 8.4f 的核心约束：排班变化后归属仍不改快照。
//
// 场景：预建按「班次 A」写好快照 → 排班换成班次 B（本组件尚未刷新快照）→ 归属写入。
// 归属只能改卡与判定，班次 id、应上下班时间必须还是预建那一刻的值。
func TestRefreshAttributionKeepsPrebuiltSnapshot(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		prebuilt = testDaily(10, workDate, "1001")
		store    = &fakeStore{
			flows: map[string]*entity.Flow{
				"in-10": testFlow("in-10", morning(workDate, 9, 30), 0),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 10, workDate: workDate.Format(dateLayout)}: prebuilt,
			},
			// 排班已经换成班次 2002，归属仍然按记录里的班次 1001 判。
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "2002"}: testShift("2002"),
			},
		}
	)
	errs := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			testSubject(10, workDate, testTask(workDate, "2002", "in-10", "")),
		})
	if errs[0] != nil {
		t.Fatalf("归属应成功，实际 %v", errs[0])
	}
	row := rowOf(t, store.rows, 10, workDate)
	for name, written := range map[string]bool{
		"schedule_status":       row.ScheduleStatus != nil,
		"shift_id":              row.ShiftId != nil,
		"shift_name":            row.ShiftName != nil,
		"shift_on_time":         row.ShiftOnTime != nil,
		"shift_off_time":        row.ShiftOffTime != nil,
		"checkin_window_start":  row.CheckinWindowStart != nil,
		"checkin_window_end":    row.CheckinWindowEnd != nil,
		"checkout_window_start": row.CheckoutWindowStart != nil,
		"checkout_window_end":   row.CheckoutWindowEnd != nil,
		"rest_segments":         row.RestSegments != nil,
		"late_off_late_on_rule": row.LateOffLateOnRule != nil,
	} {
		if written {
			t.Fatalf("归属不得写班次快照列，%s 却出现在写入行里", name)
		}
	}
	if stringOf(t, row.CheckInRecordId, "check_in_record_id") != "in-10" {
		t.Fatalf("归属应写上班卡，实际 %v", row.CheckInRecordId)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusNormal) {
		t.Fatalf("应按记录里的班次 1001 判定 09:30 正常，实际 %v", row.CheckInStatus)
	}
	// 库里的快照也确实是预建那一刻的值。
	stored := store.dailies[dailyKey{tenantID: testTenant, empID: 10, workDate: workDate.Format(dateLayout)}]
	if stored.ShiftId != "1001" || stored.ShiftOnTime == nil || !stored.ShiftOnTime.Equal(morning(workDate, 9, 30)) {
		t.Fatalf("库内快照应保持预建的班次 1001 / 09:30，实际 %s %v", stored.ShiftId, stored.ShiftOnTime)
	}
}

// TestRefreshAttributionSkipsRestDay 校验休息日 / 未排班的记录不被归属改动。
func TestRefreshAttributionSkipsRestDay(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		restRow  = &entity.Daily{
			TenantId:       testTenant,
			EmpId:          11,
			WorkDate:       workDate,
			ScheduleStatus: int(docenum.ScheduleRest),
			Status:         int(processDone),
			CheckInStatus:  int(statusRest),
			CheckOutStatus: int(statusRest),
		}
		store = &fakeStore{dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 11, workDate: workDate.Format(dateLayout)}: restRow,
		}}
	)
	errs := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			testSubject(11, workDate, testTask(workDate, restShiftID, "", "")),
		})
	if errs[0] != nil {
		t.Fatalf("休息日应直接成功，实际 %v", errs[0])
	}
	if len(store.rows) != 0 {
		t.Fatalf("休息日不应写归属，实际写了 %d 行", len(store.rows))
	}
}

// TestRefreshAttributionKeepsRowForDefaultShift 校验排到默认班次 "9" 时不改已有记录。
func TestRefreshAttributionKeepsRowForDefaultShift(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			// 默认班次没有镜像，能走到这里说明归属没有去补拉、也没有重建快照。
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 12, workDate: workDate.Format(dateLayout)}: testDaily(12, workDate, "1001"),
			},
		}
	)
	errs := newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			testSubject(12, workDate, testTask(workDate, defaultShiftID, "in-12", "")),
		})
	if errs[0] != nil {
		t.Fatalf("默认班次应直接成功（不改这一行），实际 %v", errs[0])
	}
	if len(store.rows) != 0 || store.loadShiftCalls != 0 || store.flowInsertCalls != 0 {
		t.Fatalf("默认班次不应写归属、不读镜像、不补流水，实际 行=%d 镜像=%d 流水=%d",
			len(store.rows), store.loadShiftCalls, store.flowInsertCalls)
	}
}

// TestRefreshAttributionPreviousDayOnlyWhenReturned 校验前一天只有飞书返回时才处理，且缺行时不新建。
func TestRefreshAttributionPreviousDayOnlyWhenReturned(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		previous = workDate.AddDate(0, 0, -1)
		store    = &fakeStore{
			shifts: map[shiftKey]*entity.Shift{
				{appID: testAppID, shiftID: "1001"}: testShift("1001"),
			},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 13, workDate: workDate.Format(dateLayout)}: testDaily(13, workDate, "1001"),
				{tenantID: testTenant, empID: 13, workDate: previous.Format(dateLayout)}: testDaily(13, previous, "1001"),
			},
		}
		now = workDate.AddDate(0, 0, 1)
	)
	newTestService(store, now).RefreshAttribution(context.Background(), []attribution.Subject{
		testSubject(13, workDate, testTask(previous, "1001", "", ""), testTask(workDate, "1001", "", "")),
	})
	if rowOf(t, store.rows, 13, previous) == nil {
		t.Fatal("前一天被飞书返回且已有记录时应写归属")
	}
	if len(store.rows) != 2 {
		t.Fatalf("两天都应写归属，实际 %d 行", len(store.rows))
	}

	// 前一天缺记录时只写当天，不新建（查不到历史成员身份）。
	store.rows = nil
	newTestService(store, now).RefreshAttribution(context.Background(), []attribution.Subject{
		testSubject(15, workDate, testTask(previous, "1001", "", ""), testTask(workDate, "1001", "", "")),
	})
	if len(store.rows) != 0 {
		t.Fatalf("当天也缺行时应只走预建，实际写了 %d 行归属", len(store.rows))
	}
	if len(store.inserted) != 1 {
		t.Fatalf("只应预建当天一行，实际 %d 行", len(store.inserted))
	}
	if rowOf(t, store.inserted, 15, workDate) == nil {
		t.Fatal("预建的应是当天，不是前一天")
	}
}

// TestRefreshAttributionFlowMissingKeepsPending 校验流水与详细对象都没有时不判定、置待处理并备注。
func TestRefreshAttributionFlowMissingKeepsPending(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{
			flows: map[string]*entity.Flow{},
			dailies: map[dailyKey]*entity.Daily{
				{tenantID: testTenant, empID: 16, workDate: workDate.Format(dateLayout)}: testDaily(16, workDate, "1001"),
			},
		}
	)
	newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(
		context.Background(), []attribution.Subject{
			testSubject(16, workDate, testTask(workDate, "1001", "in-missing", "")),
		})

	row := rowOf(t, store.rows, 16, workDate)
	if intOf(t, row.Status, "status") != int(processPending) || stringOf(t, row.Remark, "remark") != remarkFlowMissing {
		t.Fatalf("流水缺失应置待处理并备注，实际 status=%v remark=%v", row.Status, row.Remark)
	}
	if intOf(t, row.CheckInStatus, "check_in_status") != int(statusUndecided) {
		t.Fatalf("流水缺失不应判定，实际 %v", row.CheckInStatus)
	}
	if stringOf(t, row.CheckInRecordId, "check_in_record_id") != "in-missing" {
		t.Fatalf("归属记录 id 应照写，实际 %v", row.CheckInRecordId)
	}
	if store.flowInsertCalls != 0 {
		t.Fatalf("飞书没返回详细对象时不应写流水，实际 %d 次", store.flowInsertCalls)
	}
}

// TestRefreshAttributionDedupesSameEmployeeDay 校验同一员工同一天在批内出现两次时只写一行。
func TestRefreshAttributionDedupesSameEmployeeDay(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		store    = &fakeStore{dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 17, workDate: workDate.Format(dateLayout)}: testDaily(17, workDate, "1001"),
		}}
	)
	newTestService(store, workDate.AddDate(0, 0, 1)).RefreshAttribution(context.Background(), []attribution.Subject{
		testSubject(17, workDate, testTask(workDate, "1001", "", "")),
		testSubject(17, workDate, testTask(workDate, "1001", "", "")),
	})
	if len(store.rows) != 1 {
		t.Fatalf("同一员工同一天只应写一行，实际 %d 行", len(store.rows))
	}
}

// TestRefreshAttributionEmptySubjects 校验空入参不查库、返回空切片。
func TestRefreshAttributionEmptySubjects(t *testing.T) {
	store := &fakeStore{}
	errs := newTestService(store, time.Now()).RefreshAttribution(context.Background(), nil)
	if len(errs) != 0 {
		t.Fatalf("空入参应返回空切片，实际 %d 个结果", len(errs))
	}
	if store.loadFlowCalls != 0 || store.upsertCalls != 0 || store.insertCalls != 0 {
		t.Fatalf("空入参不应访问数据库：流水=%d 归属=%d 预建=%d",
			store.loadFlowCalls, store.upsertCalls, store.insertCalls)
	}
}

// TestRefreshAttributionFailsWholeBatchOnStoreError 校验读写出错时整批失败（归属 worker 据此推迟重试）。
func TestRefreshAttributionFailsWholeBatchOnStoreError(t *testing.T) {
	var (
		workDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		subjects = []attribution.Subject{testSubject(18, workDate), testSubject(19, workDate)}
		wantErr  = errors.New("数据库不可用")
		store    = &fakeStore{loadErr: wantErr}
		now      = workDate.AddDate(0, 0, 1)
	)
	for i, err := range newTestService(store, now).RefreshAttribution(context.Background(), subjects) {
		if !errors.Is(err, wantErr) {
			t.Fatalf("第 %d 个员工应拿到读取错误，实际 %v", i, err)
		}
	}

	store = &fakeStore{
		dailies: map[dailyKey]*entity.Daily{
			{tenantID: testTenant, empID: 18, workDate: workDate.Format(dateLayout)}: testDaily(18, workDate, "1001"),
			{tenantID: testTenant, empID: 19, workDate: workDate.Format(dateLayout)}: testDaily(19, workDate, "1001"),
		},
		upsertErr: wantErr,
	}
	for i, err := range newTestService(store, now).RefreshAttribution(context.Background(), subjects) {
		if !errors.Is(err, wantErr) {
			t.Fatalf("第 %d 个员工应拿到写入错误，实际 %v", i, err)
		}
	}
}
