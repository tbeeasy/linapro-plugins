// 本文件是缺卡结算（任务 5.8）的数据库集成测试：连真实 PostgreSQL
// （LINA_TEST_DATABASE_DSN，未设置时用本地开发库），按安装 SQL 建表，验证扫描条件只命中
// 「下班打卡窗口已关闭 + 待处理」的记录（不看有没有下班卡），并验证批量标记的口径。
//
// 为什么要连库：扫描条件是 SQL 谓词（`checkout_window_end < now`、`status = 待处理`），替身存根只能断言调用次数，断不出谓词用的是哪一列。
package daily

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
	"github.com/gogf/gf/v2/frame/g"
	"linapro-lark-sdk/larkattend"

	_ "lina-core/pkg/dbdriver"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
)

// defaultTestDSN 是本地开发库连接串（与 hack/config.yaml 一致）。
const defaultTestDSN = "pgsql:postgres:postgres@tcp(127.0.0.1:5432)/linapro?sslmode=disable"

// setupSettleDB 把包测试指向真实数据库、按安装 SQL 建表，返回上下文与本用例专用的 app_id 前缀。
func setupSettleDB(t *testing.T) (context.Context, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("LINA_TEST_DATABASE_DSN"))
	if dsn == "" {
		dsn = defaultTestDSN
	}
	original := gdb.GetAllConfig()
	if err := gdb.SetConfig(gdb.Config{gdb.DefaultGroupName: gdb.ConfigGroup{{Link: dsn}}}); err != nil {
		t.Fatalf("配置测试数据库失败: %v", err)
	}
	ctx := context.Background()
	if _, err := g.DB().Exec(ctx, installSQL(t)); err != nil {
		t.Skipf("测试数据库不可用，跳过（%v）", err)
	}

	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成前缀: %v", err)
	}
	prefix := "ut-settle-" + hex.EncodeToString(buf) + "-"
	t.Cleanup(func() {
		if _, err := dao.Daily.Ctx(ctx).WhereLike(dao.Daily.Columns().AppId, prefix+"%").Delete(); err != nil {
			t.Errorf("清理测试数据失败: %v", err)
		}
		if _, err := dao.Shift.Ctx(ctx).WhereLike(dao.Shift.Columns().AppId, prefix+"%").Delete(); err != nil {
			t.Errorf("清理班次镜像失败: %v", err)
		}
		if _, err := dao.Flow.Ctx(ctx).WhereLike(dao.Flow.Columns().AppId, prefix+"%").Delete(); err != nil {
			t.Errorf("清理打卡流水失败: %v", err)
		}
		if err := g.DB().Close(ctx); err != nil {
			t.Errorf("关闭测试数据库失败: %v", err)
		}
		if err := gdb.SetConfig(original); err != nil {
			t.Errorf("还原数据库配置失败: %v", err)
		}
	})
	return ctx, prefix
}

// installSQL 读取插件安装 SQL（与生产建表同源）。
func installSQL(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件路径")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "manifest", "sql", "001-linapro-attend-schema.sql")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取安装 SQL: %v", err)
	}
	return string(b)
}

// settleFixture 是一次扫描用到的记录集合。
type settleFixture struct {
	// closedWithCheckIn 窗口已关、有上班卡与上班判定（应被结算，上班端保持原判定）。
	closedWithCheckIn int64
	// closedWithoutCheckIn 窗口已关、两端都没卡（应被结算，两端都记缺卡）。
	closedWithoutCheckIn int64
	// closedOffCovered 窗口已关、两端都没卡，下班端被下午请假覆盖但还未判定（应被结算，两端记缺卡，
	// 覆盖类型与单据号保持）。
	closedOffCovered int64
	// closedOnCovered 窗口已关、上班端被上午请假覆盖且 13:50 打卡已判正常、下班没卡（应被结算，
	// 上班端保持正常 + 请假，下班端记缺卡）。
	closedOnCovered int64
	// closedWithCheckOut 窗口已关、已有下班卡并判正常、上班端仍未判定（应被结算，上班端记缺卡、
	// 下班端保持正常；2026-11-26 用户确认这类记录也要结算）。
	closedWithCheckOut int64
	// all 是本用例写入的全部记录 id，用于断言哪些没被改动。
	all []int64
}

// insertSettleFixture 写入 8 条覆盖各分支的每日记录，返回其 id。
func insertSettleFixture(t *testing.T, ctx context.Context, prefix string, now time.Time) settleFixture {
	t.Helper()
	var (
		workDate = now.AddDate(0, 0, -1)
		closed   = now.Add(-time.Minute)
		open     = now.Add(time.Hour)
		shiftOff = now.Add(-2 * time.Hour)
		checkIn  = now.Add(-10 * time.Hour)
		checkOut = now.Add(-time.Minute)
		// 员工号用前缀的哈希低位，避开库里可能存在的真实数据。
		baseEmp = int64(900000) + int64(len(prefix))
	)
	insert := func(row *do.Daily) int64 {
		id, err := dao.Daily.Ctx(ctx).Data(row).InsertAndGetId()
		if err != nil {
			t.Fatalf("写入测试记录失败: %v", err)
		}
		return id
	}

	fixture := settleFixture{}
	fixture.closedWithCheckIn = insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 1, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
		CheckInTime: &checkIn, CheckInStatus: int(statusLate), LateMinutes: 5,
	})
	fixture.closedWithoutCheckIn = insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 2, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
	})
	fixture.closedOffCovered = insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 7, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
		CheckOutLeaveType: int(docenum.DocTypeLeave), CheckOutDocNo: "LV-PM",
	})
	fixture.closedOnCovered = insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 8, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
		CheckInTime: &checkIn, CheckInStatus: int(statusNormal),
		CheckInLeaveType: int(docenum.DocTypeLeave), CheckInDocNo: "LV-AM",
	})
	// 窗口未关：不能被结算。
	openID := insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 3, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &open,
	})
	// 已判定完成：不能被结算。
	doneID := insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 4, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processDone),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
		CheckInStatus: int(statusNormal), CheckOutStatus: int(statusNormal),
	})
	// 窗口已关、已有下班卡但上班端仍未判定：要结算上班端，下班端保持正常。
	fixture.closedWithCheckOut = insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 5, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff, CheckoutWindowEnd: &closed,
		CheckOutTime: &checkOut, CheckOutStatus: int(statusNormal),
	})
	// 没有班次快照（班次镜像缺失 / 打卡流水缺失）：不能被结算，交给每日对账重算。
	nilWindowID := insert(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: baseEmp + 6, WorkDate: workDate,
		ScheduleStatus: 1, Status: int(processPending),
		ShiftOffTime: &shiftOff,
	})

	fixture.all = []int64{
		fixture.closedWithCheckIn, fixture.closedWithoutCheckIn, fixture.closedOffCovered, fixture.closedOnCovered,
		fixture.closedWithCheckOut, openID, doneID, nilWindowID,
	}
	return fixture
}

// TestListSettleCandidatesSelection 校验扫描条件：只有「窗口已关 + 待处理」的记录命中，有没有下班卡都一样。
func TestListSettleCandidatesSelection(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	now := time.Now()
	fixture := insertSettleFixture(t, ctx, prefix, now)

	rows, err := dailyStoreDAO{}.ListSettleCandidates(ctx, now, 5000)
	if err != nil {
		t.Fatalf("读取缺卡结算候选失败: %v", err)
	}
	got := make(map[int64]struct{}, len(rows))
	for _, row := range rows {
		if row.AppId == prefix {
			got[row.Id] = struct{}{}
		}
	}
	want := map[int64]struct{}{
		fixture.closedWithCheckIn:    {},
		fixture.closedWithoutCheckIn: {},
		fixture.closedOffCovered:     {},
		fixture.closedOnCovered:      {},
		fixture.closedWithCheckOut:   {},
	}
	for id := range want {
		if _, ok := got[id]; !ok {
			t.Errorf("记录 %d 应命中缺卡结算候选", id)
		}
	}
	for id := range got {
		if _, ok := want[id]; !ok {
			t.Errorf("记录 %d 不应命中缺卡结算候选", id)
		}
	}
}

// TestMarkSettledUpdatesRows 校验批量标记的口径：只给判定状态为 0 的一端补缺卡，已有结论的一端
// （按打卡判过的迟到、被上午请假覆盖后判出的正常）保持原状态，覆盖类型与单据号不被改动；记录置为已完成。
func TestMarkSettledUpdatesRows(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	now := time.Now()
	fixture := insertSettleFixture(t, ctx, prefix, now)

	ids := []int64{
		fixture.closedWithCheckIn, fixture.closedWithoutCheckIn, fixture.closedOffCovered, fixture.closedOnCovered,
		fixture.closedWithCheckOut,
	}
	if err := (dailyStoreDAO{}).MarkSettled(ctx, ids, now); err != nil {
		t.Fatalf("批量结算缺卡失败: %v", err)
	}

	rows := loadByIDs(t, ctx, ids)
	withCheckIn := rows[fixture.closedWithCheckIn]
	if withCheckIn.CheckOutStatus != int(statusLack) {
		t.Errorf("下班端应记缺卡，实际 %d", withCheckIn.CheckOutStatus)
	}
	if withCheckIn.CheckInStatus != int(statusLate) || withCheckIn.LateMinutes != 5 {
		t.Errorf("有上班卡时上班端应保持原判定（迟到 / 5 分钟），实际 %d / %d",
			withCheckIn.CheckInStatus, withCheckIn.LateMinutes)
	}
	if withCheckIn.Status != int(processDone) {
		t.Errorf("标记后应为已完成，实际 %d", withCheckIn.Status)
	}
	if withCheckIn.RecalculatedAt == nil {
		t.Error("标记后应刷新 recalculated_at")
	}

	withoutCheckIn := rows[fixture.closedWithoutCheckIn]
	if withoutCheckIn.CheckInStatus != int(statusLack) || withoutCheckIn.CheckOutStatus != int(statusLack) {
		t.Errorf("两端都没卡时应都记缺卡，实际 %d / %d",
			withoutCheckIn.CheckInStatus, withoutCheckIn.CheckOutStatus)
	}
	if withoutCheckIn.Status != int(processDone) {
		t.Errorf("标记后应为已完成，实际 %d", withoutCheckIn.Status)
	}

	// 下午请假、员工一次卡都没打（中午也没打下班卡）：两端都还未判定，都补缺卡；覆盖类型与单据号保持。
	offCovered := rows[fixture.closedOffCovered]
	if offCovered.CheckInStatus != int(statusLack) || offCovered.CheckOutStatus != int(statusLack) {
		t.Errorf("两端未判定时都应补缺卡，实际 上班=%d 下班=%d", offCovered.CheckInStatus, offCovered.CheckOutStatus)
	}
	if offCovered.CheckOutLeaveType != int(docenum.DocTypeLeave) || offCovered.CheckOutDocNo != "LV-PM" {
		t.Errorf("结算不应改动覆盖类型与单据号，实际 %d / %q", offCovered.CheckOutLeaveType, offCovered.CheckOutDocNo)
	}
	// 上午请假、13:50 已打上班卡判正常、下班忘打卡：下班端记缺卡，上班端的正常 + 请假不能被改成缺卡。
	onCovered := rows[fixture.closedOnCovered]
	if onCovered.CheckInStatus != int(statusNormal) || onCovered.CheckOutStatus != int(statusLack) {
		t.Errorf("上班端已有结论时应保持正常、下班端记缺卡，实际 上班=%d 下班=%d",
			onCovered.CheckInStatus, onCovered.CheckOutStatus)
	}
	if onCovered.CheckInLeaveType != int(docenum.DocTypeLeave) || onCovered.CheckInDocNo != "LV-AM" {
		t.Errorf("结算不应改动覆盖类型与单据号，实际 %d / %q", onCovered.CheckInLeaveType, onCovered.CheckInDocNo)
	}
	if offCovered.Status != int(processDone) || onCovered.Status != int(processDone) {
		t.Errorf("标记后应为已完成，实际 %d / %d", offCovered.Status, onCovered.Status)
	}
	// 已有下班卡（判正常）、上班端仍未判定：上班端补缺卡，下班端保持正常。
	withCheckOut := rows[fixture.closedWithCheckOut]
	if withCheckOut.CheckInStatus != int(statusLack) || withCheckOut.CheckOutStatus != int(statusNormal) ||
		withCheckOut.Status != int(processDone) {
		t.Errorf("有下班卡时应只给上班端补缺卡并置已完成，实际 上班=%d 下班=%d 状态=%d",
			withCheckOut.CheckInStatus, withCheckOut.CheckOutStatus, withCheckOut.Status)
	}

	// 未命中的记录不能被这次更新波及。
	others := make([]int64, 0, len(fixture.all))
	for _, id := range fixture.all {
		if _, hit := map[int64]struct{}{
			fixture.closedWithCheckIn: {}, fixture.closedWithoutCheckIn: {},
			fixture.closedOffCovered: {}, fixture.closedOnCovered: {}, fixture.closedWithCheckOut: {},
		}[id]; !hit {
			others = append(others, id)
		}
	}
	for id, row := range loadByIDs(t, ctx, others) {
		if row.CheckOutStatus == int(statusLack) {
			t.Errorf("记录 %d 不在本次命中范围，不应被标为缺卡", id)
		}
	}
}

// loadByIDs 按 id 读回每日记录，返回以 id 为键的映射。
func loadByIDs(t *testing.T, ctx context.Context, ids []int64) map[int64]*entity.Daily {
	t.Helper()
	var rows []*entity.Daily
	if err := dao.Daily.Ctx(ctx).WhereIn(dao.Daily.Columns().Id, ids).Scan(&rows); err != nil {
		t.Fatalf("读回测试记录失败: %v", err)
	}
	out := make(map[int64]*entity.Daily, len(rows))
	for _, row := range rows {
		out[row.Id] = row
	}
	return out
}

// 以下四个用例验证窗口关闭结算的「结算前重拉」（design D22「窗口关闭结算的口径」第 2~5 条）：
// 重拉把缺的卡补上后不再判缺卡、班次变了而新窗口未关时保持待处理、限流留到下一轮、
// 其他错误告警后照常结算。飞书侧用替身（fakeTaskSource），本地写入走真实 DAO。

// 重拉用例的默认考勤组与班次 id。
const (
	settleRepullGroupID = "g-repull"
	settleRepullShiftID = "shift-repull"
)

// settleRepullStore 把「扫描候选」限制在本用例的 app_id 前缀内。
//
// 结算任务没有按应用过滤的参数，而测试用的本地开发库里可能还有别的待处理记录：只在测试里收窄
// 扫描范围，避免这一轮结算波及用例之外的数据。其余读写原样走 DAO。
type settleRepullStore struct {
	dailyStoreDAO
	appID string
}

// ListSettleCandidates 只返回本用例 app_id 前缀下的候选。
func (s settleRepullStore) ListSettleCandidates(
	ctx context.Context, closedBefore time.Time, limit int,
) ([]*entity.Daily, error) {
	rows, err := s.dailyStoreDAO.ListSettleCandidates(ctx, closedBefore, limit)
	if err != nil {
		return nil, err
	}
	scoped := make([]*entity.Daily, 0, len(rows))
	for _, row := range rows {
		if row.AppId == s.appID {
			scoped = append(scoped, row)
		}
	}
	return scoped, nil
}

// settleRepullUserID 是员工在飞书侧的 user_id（与 settleTestUsers 的映射一致）。
func settleRepullUserID(empID int64) string {
	return "u" + strconv.FormatInt(empID, 10)
}

// settleRepullDay 是重拉用例的考勤日：取上一天，保证默认班次的下班窗口已经过去。
func settleRepullDay(now time.Time) time.Time {
	return dayStart(now).AddDate(0, 0, -1)
}

// insertSettleRepullRow 插入一条「下班窗口已关闭、仍待处理」的每日记录，带完整的班次快照。
//
// 快照按 09:30–18:30、无延后的班次写死：下班窗口终点 = 考勤日 18:30，扫到它时一定已关闭。
func insertSettleRepullRow(
	t *testing.T, ctx context.Context, prefix string, day time.Time, empID int64, shiftID string,
) int64 {
	t.Helper()
	var (
		onTime  = day.Add(570 * time.Minute)
		offTime = day.Add(1110 * time.Minute)
	)
	id, err := dao.Daily.Ctx(ctx).Data(&do.Daily{
		TenantId: 1, AppId: prefix, EmpId: empID, WorkDate: day,
		ScheduleStatus: int(docenum.ScheduleShifted), Status: int(processPending),
		GroupId: settleRepullGroupID, ShiftId: shiftID, ShiftName: shiftID,
		ShiftOnTime: &onTime, ShiftOffTime: &offTime,
		CheckinWindowStart: &onTime, CheckinWindowEnd: &offTime,
		CheckoutWindowStart: &offTime, CheckoutWindowEnd: &offTime,
	}).InsertAndGetId()
	if err != nil {
		t.Fatalf("写入重拉用例记录失败: %v", err)
	}
	return id
}

// insertSettleRepullShift 写入一条班次镜像，供「刷新排班快照」按 id 取详情。
func insertSettleRepullShift(
	t *testing.T, ctx context.Context, prefix, shiftID string, offMinutes, offDelayMinutes int,
) {
	t.Helper()
	if _, err := dao.Shift.Ctx(ctx).Data(&do.Shift{
		AppId: prefix, ShiftId: shiftID, ShiftName: shiftID,
		OnMinutes: 570, OffMinutes: offMinutes, OffDelayMinutes: offDelayMinutes,
	}).Insert(); err != nil {
		t.Fatalf("写入班次镜像失败: %v", err)
	}
}

// settleRepullService 用真实 DAO（限定本用例的 app_id）与飞书替身构造实现体。
func settleRepullService(prefix string, now time.Time, lark taskSource, alert opsalert.Service) *serviceImpl {
	svc := newService(
		settleRepullStore{dailyStoreDAO: dailyStoreDAO{}, appID: prefix}, nil, lark, settleTestUsers, alert,
	)
	svc.now = func() time.Time { return now }
	return svc
}

// TestSettleRepullFillsCardsBeforeSettling 校验重拉把刚才缺的卡补上后不再判缺卡：
// 本地一条卡都没有、飞书 user_tasks 带出上下班卡与完整流水对象，结算后该记录是正常而不是缺卡。
//
// 反向验证：去掉重拉（SettleUndecided 里不调 repullForSettle）时该记录会被记成两端缺卡、本用例失败。
func TestSettleRepullFillsCardsBeforeSettling(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	var (
		now    = time.Now()
		day    = settleRepullDay(now)
		empID  = int64(910001)
		userID = settleRepullUserID(empID)
	)
	id := insertSettleRepullRow(t, ctx, prefix, day, empID, settleRepullShiftID)

	var (
		checkInAt  = day.Add(570 * time.Minute)
		checkOutAt = day.Add(1110 * time.Minute)
		inRecord   = prefix + "in"
		outRecord  = prefix + "out"
	)
	lark := &fakeTaskSource{
		shifts: []larkattend.UserDailyShift{{
			UserID: userID, GroupID: settleRepullGroupID, ShiftID: settleRepullShiftID,
		}},
		tasks: []larkattend.UserTask{{
			UserID: userID, Day: taskDayOf(day),
			Tasks: []larkattend.UserTaskResult{{
				CheckInRecordID:  inRecord,
				CheckOutRecordID: outRecord,
				CheckInRecord: &larkattend.UserFlow{
					UserID: userID, RecordID: inRecord,
					CheckTime: strconv.FormatInt(checkInAt.Unix(), 10),
				},
				CheckOutRecord: &larkattend.UserFlow{
					UserID: userID, RecordID: outRecord,
					CheckTime: strconv.FormatInt(checkOutAt.Unix(), 10),
				},
			}},
		}},
	}
	result, err := settleRepullService(prefix, now, lark, nil).SettleUndecided(ctx)
	if err != nil {
		t.Fatalf("窗口关闭结算失败: %v", err)
	}
	if result.Requeried != 1 {
		t.Fatalf("应重拉 1 条，实际 %+v", result)
	}
	row := loadByIDs(t, ctx, []int64{id})[id]
	if row.CheckInTime == nil || row.CheckOutTime == nil {
		t.Fatalf("重拉应把飞书的卡写进记录，实际 上班=%v 下班=%v", row.CheckInTime, row.CheckOutTime)
	}
	if row.CheckInStatus != int(statusNormal) || row.CheckOutStatus != int(statusNormal) {
		t.Fatalf("补上卡后两端应判正常而不是缺卡，实际 上班=%d 下班=%d", row.CheckInStatus, row.CheckOutStatus)
	}
	if row.Status != int(processDone) {
		t.Fatalf("判完后应已完成，实际 %d", row.Status)
	}
}

// TestSettleRepullKeepsPendingWhenShiftWindowOpen 校验重拉发现班次变了、新窗口还没关时，
// 记录按新班次重写快照并保持待处理，等新窗口关闭再结算。
func TestSettleRepullKeepsPendingWhenShiftWindowOpen(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	var (
		// 时钟固定在考勤日 20:00：旧班次的下班窗口（18:30）已关，新班次的下班窗口还在开着。
		day    = settleRepullDay(time.Now())
		now    = day.Add(20 * time.Hour)
		empID  = int64(910002)
		userID = settleRepullUserID(empID)
		newID  = "shift-repull-late"
	)
	// 新班次 09:30–23:00、下班窗口延后 600 分钟 → 窗口终点是考勤日次日 09:00，当前时刻还在窗口内。
	insertSettleRepullShift(t, ctx, prefix, newID, 1380, 600)
	id := insertSettleRepullRow(t, ctx, prefix, day, empID, settleRepullShiftID)

	lark := &fakeTaskSource{
		shifts: []larkattend.UserDailyShift{{
			UserID: userID, GroupID: settleRepullGroupID, ShiftID: newID,
		}},
		tasks: []larkattend.UserTask{
			{UserID: userID, Day: taskDayOf(day), GroupID: settleRepullGroupID, ShiftID: newID},
		},
	}
	result, err := settleRepullService(prefix, now, lark, nil).SettleUndecided(ctx)
	if err != nil {
		t.Fatalf("窗口关闭结算失败: %v", err)
	}
	row := loadByIDs(t, ctx, []int64{id})[id]
	if row.ShiftId != newID {
		t.Fatalf("重拉应按新排班重写快照，实际班次 %q", row.ShiftId)
	}
	if row.Status != int(processPending) {
		t.Fatalf("新的下班窗口还没关，记录应保持待处理，实际 %d", row.Status)
	}
	if row.CheckOutStatus == int(statusLack) {
		t.Fatalf("窗口未关时不应判缺卡，实际 %d", row.CheckOutStatus)
	}
	if result.Marked != 0 {
		t.Fatalf("本轮不应结算任何记录，实际 %+v", result)
	}
}

// TestSettleRepullDefersOnRateLimit 校验飞书退避用尽仍限流时，这批记录保持待处理、留给下一轮。
func TestSettleRepullDefersOnRateLimit(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	var (
		now   = time.Now()
		day   = settleRepullDay(now)
		empID = int64(910003)
	)
	id := insertSettleRepullRow(t, ctx, prefix, day, empID, settleRepullShiftID)

	lark := &fakeTaskSource{err: &larkattend.FeishuError{
		Action: "attendance.user_daily_shifts.query", Code: feishuCodeRateLimited, Msg: "rate limited",
	}}
	result, err := settleRepullService(prefix, now, lark, nil).SettleUndecided(ctx)
	if err != nil {
		t.Fatalf("窗口关闭结算不应返回错误: %v", err)
	}
	if result.Deferred != 1 || result.Marked != 0 {
		t.Fatalf("限流时该记录应留到下一轮、不结算，实际 %+v", result)
	}
	row := loadByIDs(t, ctx, []int64{id})[id]
	if row.Status != int(processPending) || row.CheckOutStatus == int(statusLack) {
		t.Fatalf("限流时记录应保持待处理且不记缺卡，实际 状态=%d 下班=%d", row.Status, row.CheckOutStatus)
	}
}

// TestSettleRepullAlertsAndSettlesOnOtherErrors 校验非限流失败时告警、跳过重拉直接结算。
func TestSettleRepullAlertsAndSettlesOnOtherErrors(t *testing.T) {
	ctx, prefix := setupSettleDB(t)
	var (
		now   = time.Now()
		day   = settleRepullDay(now)
		empID = int64(910004)
		alert = &fakeAlert{}
	)
	id := insertSettleRepullRow(t, ctx, prefix, day, empID, settleRepullShiftID)

	lark := &fakeTaskSource{err: &larkattend.FeishuError{
		Action: "attendance.user_tasks.query", Code: 20002, Msg: "参数错误",
	}}
	result, err := settleRepullService(prefix, now, lark, alert).SettleUndecided(ctx)
	if err != nil {
		t.Fatalf("窗口关闭结算不应返回错误: %v", err)
	}
	if len(alert.kinds) != 1 || alert.kinds[0] != opsalert.KindSettleRepullFailed {
		t.Fatalf("非限流失败应发一条重拉失败告警，实际 %v", alert.kinds)
	}
	if result.Marked != 1 {
		t.Fatalf("应跳过重拉直接结算 1 条，实际 %+v", result)
	}
	row := loadByIDs(t, ctx, []int64{id})[id]
	if row.CheckInStatus != int(statusLack) || row.CheckOutStatus != int(statusLack) {
		t.Fatalf("没拿到卡时应两端记缺卡，实际 上班=%d 下班=%d", row.CheckInStatus, row.CheckOutStatus)
	}
	if row.Status != int(processDone) {
		t.Fatalf("结算后应已完成，实际 %d", row.Status)
	}
}
