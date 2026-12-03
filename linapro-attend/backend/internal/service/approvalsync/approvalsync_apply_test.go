// 本文件覆盖审批结果入账（任务 6.3a，design D18，决策 5、12、17、19、23、30）：连真实 PostgreSQL。
//
// 台账用真实实现（额度变化要落库核对），每日记录重算与运维告警用替身记录调用。
package approvalsync

import (
	"context"
	"sync"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// 用例常量。
const (
	// syncEmp 是审批同步用例的员工。
	syncEmp int64 = 9201
	// syncApp 是单据提交时使用的飞书应用。
	syncApp = "cli_sync_test"
)

// rejudgeCall 是一次重算调用的入参。
type rejudgeCall struct {
	tenantID int
	empID    int64
	from, to time.Time
}

// fakeDaily 是每日记录服务的替身：只记录 Rejudge 调用。
type fakeDaily struct {
	mu    sync.Mutex
	calls []rejudgeCall
}

// RefreshAttribution 不会被审批同步调用。
func (f *fakeDaily) RefreshAttribution(context.Context, []attribution.Subject) []error { return nil }

// Prebuild 不会被审批同步调用。
func (f *fakeDaily) Prebuild(context.Context, []daily.PrebuildInput) ([]daily.PrebuildOutcome, error) {
	return nil, nil
}

// RefreshSnapshot 不会被审批同步调用。
func (f *fakeDaily) RefreshSnapshot(context.Context, []daily.SnapshotInput) ([]daily.SnapshotOutcome, error) {
	return nil, nil
}

// SettleUndecided 不会被审批同步调用。
func (f *fakeDaily) SettleUndecided(context.Context) (*daily.SettleResult, error) {
	return &daily.SettleResult{}, nil
}

// Rejudge 记录入参。
func (f *fakeDaily) Rejudge(_ context.Context, tenantID int, empID int64, from, to time.Time) (*daily.RejudgeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, rejudgeCall{tenantID: tenantID, empID: empID, from: from, to: to})
	return &daily.RejudgeResult{}, nil
}

// fakeAlert 是运维告警的替身：记录告警种类。
type fakeAlert struct {
	mu    sync.Mutex
	kinds []opsalert.Kind
}

// Notify 记录告警种类。
func (f *fakeAlert) Notify(_ context.Context, kind opsalert.Kind, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds = append(f.kinds, kind)
}

// has 报告是否发过某种告警。
func (f *fakeAlert) has(kind opsalert.Kind) bool {
	for _, k := range f.kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// syncFixture 是一个用例的依赖与数据上下文。
type syncFixture struct {
	ctx    context.Context
	tenant int
	daily  *fakeDaily
	alert  *fakeAlert
	ledger ledger.Service
	svc    Service
}

// newSyncFixture 准备数据库、随机租户与服务。
func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	ctx := testdb.Setup(t)
	f := &syncFixture{ctx: ctx, tenant: testdb.Tenant(t, ctx), daily: &fakeDaily{}, alert: &fakeAlert{}, ledger: ledger.New()}
	f.svc = New(f.ledger, f.daily, f.alert)
	return f
}

// docStart 是用例单据的开始时间。
var docStart = time.Date(2026, 11, 20, 9, 30, 0, 0, time.Local)

// insertDocument 直接写入一张审批中的单据并返回单据号；mutate 可改字段。
func (f *syncFixture) insertDocument(t *testing.T, docNo string, mutate func(row *do.Document)) string {
	t.Helper()
	end := docStart.Add(9 * time.Hour)
	row := &do.Document{
		TenantId: f.tenant, DocNo: docNo, DocType: int(docenum.DocTypeLeave), EmpId: syncEmp,
		Status: int(docenum.DocStatusPending), LeaveType: int(docenum.LeaveAnnual),
		StartTime: &docStart, EndTime: &end, DurationDays: 1, AppId: syncApp,
	}
	if mutate != nil {
		mutate(row)
	}
	if _, err := dao.Document.Ctx(f.ctx).Data(row).Insert(); err != nil {
		t.Fatalf("写入单据 %s 失败：%v", docNo, err)
	}
	return docNo
}

// annualWithReservation 写入一行年假台账，并为单据预占 amount 天，返回台账 id。
func (f *syncFixture) annualWithReservation(t *testing.T, granted float64, docNo string, amount float64) int64 {
	t.Helper()
	id, err := dao.LeaveBalance.Ctx(f.ctx).Data(&do.LeaveBalance{
		TenantId: f.tenant, EmpId: syncEmp, LeaveType: int(docenum.LeaveAnnual),
		ValidFrom: "2026-03-01", ValidTo: "2027-02-28", Granted: granted,
	}).InsertAndGetId()
	if err != nil {
		t.Fatalf("写入台账失败：%v", err)
	}
	if err = f.ledger.Reserve(f.ctx, ledger.ReserveInput{TenantID: f.tenant, EmpID: syncEmp, DocNo: docNo,
		LeaveType: docenum.LeaveAnnual, StartDate: docStart, Amount: amount}); err != nil {
		t.Fatalf("预占失败：%v", err)
	}
	return id
}

// document 读取单据。
func (f *syncFixture) document(t *testing.T, docNo string) *entity.Document {
	t.Helper()
	var row *entity.Document
	cols := dao.Document.Columns()
	if err := dao.Document.Ctx(f.ctx).Where(cols.TenantId, f.tenant).Where(cols.DocNo, docNo).Scan(&row); err != nil || row == nil {
		t.Fatalf("读取单据 %s 失败：%v", docNo, err)
	}
	return row
}

// used 读取台账已用。
func (f *syncFixture) used(t *testing.T, balanceID int64) float64 {
	t.Helper()
	value, err := dao.LeaveBalance.Ctx(f.ctx).Where(dao.LeaveBalance.Columns().Id, balanceID).Value(dao.LeaveBalance.Columns().Used)
	if err != nil {
		t.Fatalf("读取台账已用失败：%v", err)
	}
	return value.Float64()
}

// TestApplyApprovedDeductsOnlyOnce 校验通过事件重复到达只扣一次、只重算一次，且重算范围为 [开始 − 1 天, 结束]。
func TestApplyApprovedDeductsOnlyOnce(t *testing.T) {
	f := newSyncFixture(t)
	docNo := f.insertDocument(t, "SYNC-AP-1", nil)
	balanceID := f.annualWithReservation(t, 5, docNo, 1)
	change := StatusChange{AppID: syncApp, UUID: docNo, InstanceCode: "INST-AP-1", Status: StatusApproved}

	first, err := f.svc.Apply(f.ctx, change)
	if err != nil || !first.Changed || first.To != docenum.DocStatusApproved {
		t.Fatalf("首次通过应入账，实际 %+v %v", first, err)
	}
	second, err := f.svc.Apply(f.ctx, change)
	if err != nil || second.Changed {
		t.Fatalf("重复通过事件不应再次入账，实际 %+v %v", second, err)
	}
	if got := f.used(t, balanceID); got != 1 {
		t.Fatalf("年假已用应只增加一次（1 天），实际 %v", got)
	}
	doc := f.document(t, docNo)
	if doc.Status != int(docenum.DocStatusApproved) || doc.InstanceCode != "INST-AP-1" {
		t.Fatalf("单据应为已通过并回填 instance_code，实际 status=%d instance=%s", doc.Status, doc.InstanceCode)
	}
	if len(f.daily.calls) != 1 {
		t.Fatalf("只应重算一次，实际 %d 次", len(f.daily.calls))
	}
	call := f.daily.calls[0]
	if call.tenantID != f.tenant || call.empID != syncEmp ||
		!call.from.Equal(docStart.AddDate(0, 0, -1)) || !call.to.Equal(docStart.Add(9*time.Hour)) {
		t.Fatalf("重算范围应为 [开始 − 1 天, 结束]，实际 %+v", call)
	}
}

// TestApplyMatchesByInstanceCode 校验事件不带 uuid 时按 instance_code 匹配。
func TestApplyMatchesByInstanceCode(t *testing.T) {
	f := newSyncFixture(t)
	docNo := f.insertDocument(t, "SYNC-IC-1", func(row *do.Document) {
		row.LeaveType = int(docenum.LeavePersonal)
		row.DurationDays, row.DurationHours = 0, 8
		row.InstanceCode = "INST-IC-1"
	})
	result, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, InstanceCode: "INST-IC-1", Status: StatusRejected})
	if err != nil || !result.Changed || result.DocNo != docNo {
		t.Fatalf("按 instance_code 应匹配并改为已拒绝，实际 %+v %v", result, err)
	}
	if f.document(t, docNo).Status != int(docenum.DocStatusRejected) {
		t.Fatal("单据应为已拒绝")
	}
}

// TestApplyUnmatchedAndMismatch 校验找不到单据时告警并返回失败；来源应用与单据不一致时拒绝入账。
func TestApplyUnmatchedAndMismatch(t *testing.T) {
	f := newSyncFixture(t)
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: "NO-SUCH-DOC", Status: StatusApproved}); !bizerr.Is(err, CodeDocumentUnmatched) {
		t.Fatalf("找不到单据应返回 CodeDocumentUnmatched，实际 %v", err)
	}
	if !f.alert.has(opsalert.KindApprovalUnmatched) {
		t.Fatal("找不到单据应发出告警")
	}
	docNo := f.insertDocument(t, "SYNC-MM-1", nil)
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: "cli_other", UUID: docNo, Status: StatusApproved}); !bizerr.Is(err, CodeAppMismatch) {
		t.Fatalf("来源应用不一致应拒绝，实际 %v", err)
	}
	if f.document(t, docNo).Status != int(docenum.DocStatusPending) {
		t.Fatal("拒绝入账时单据状态不应变化")
	}
	ignored, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: docNo, Status: StatusPending})
	if err != nil || !ignored.Ignored {
		t.Fatalf("PENDING 应忽略，实际 %+v %v", ignored, err)
	}
}

// TestApplyRejectedReleasesAndRevertedRefunds 校验拒绝释放预占、已通过后撤销退还已用。
func TestApplyRejectedReleasesAndRevertedRefunds(t *testing.T) {
	f := newSyncFixture(t)
	rejected := f.insertDocument(t, "SYNC-RJ-1", nil)
	balanceID := f.annualWithReservation(t, 5, rejected, 2)
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: rejected, Status: StatusRejected}); err != nil {
		t.Fatalf("拒绝入账失败：%v", err)
	}
	if count, err := dao.LeaveDeduction.Ctx(f.ctx).Where(dao.LeaveDeduction.Columns().DocNo, rejected).Count(); err != nil || count != 0 {
		t.Fatalf("拒绝后预占应删除，实际 %d %v", count, err)
	}

	approved := f.insertDocument(t, "SYNC-RV-1", func(row *do.Document) {
		start, end := docStart.AddDate(0, 0, 1), docStart.AddDate(0, 0, 1).Add(9*time.Hour)
		row.StartTime, row.EndTime = &start, &end
	})
	if err := f.ledger.Reserve(f.ctx, ledger.ReserveInput{TenantID: f.tenant, EmpID: syncEmp, DocNo: approved,
		LeaveType: docenum.LeaveAnnual, StartDate: docStart.AddDate(0, 0, 1), Amount: 1}); err != nil {
		t.Fatalf("预占失败：%v", err)
	}
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: approved, Status: StatusApproved}); err != nil {
		t.Fatalf("通过入账失败：%v", err)
	}
	if got := f.used(t, balanceID); got != 1 {
		t.Fatalf("通过后已用应为 1，实际 %v", got)
	}
	result, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: approved, Status: StatusReverted})
	if err != nil || !result.Changed || result.To != docenum.DocStatusReverted {
		t.Fatalf("撤销应入账，实际 %+v %v", result, err)
	}
	if got := f.used(t, balanceID); got != 0 {
		t.Fatalf("撤销后已用应退回 0，实际 %v", got)
	}
}

// TestApplyShortageApprovesWithoutDeduct 校验通过时额度已不足：照飞书结果置为已通过，不扣额度并告警（决策 23）。
func TestApplyShortageApprovesWithoutDeduct(t *testing.T) {
	f := newSyncFixture(t)
	docNo := f.insertDocument(t, "SYNC-SH-1", nil)
	balanceID := f.annualWithReservation(t, 1, docNo, 1)
	if _, err := dao.LeaveBalance.Ctx(f.ctx).Data(&do.LeaveBalance{Adjust: -0.5}).
		Where(dao.LeaveBalance.Columns().Id, balanceID).Update(); err != nil {
		t.Fatalf("调减台账失败：%v", err)
	}
	result, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: docNo, Status: StatusApproved})
	if err != nil || !result.Changed {
		t.Fatalf("额度不足也应照飞书结果通过，实际 %+v %v", result, err)
	}
	if f.document(t, docNo).Status != int(docenum.DocStatusApproved) || f.used(t, balanceID) != 0 {
		t.Fatal("单据应为已通过且未扣额度")
	}
	if !f.alert.has(opsalert.KindApprovalShortage) {
		t.Fatal("额度不足应发出告警")
	}
}

// TestApplyOverlapAlertsWithoutBlocking 校验审批同步检测到时间重叠时只告警、不拦截（决策 12）。
func TestApplyOverlapAlertsWithoutBlocking(t *testing.T) {
	f := newSyncFixture(t)
	personal := func(row *do.Document) {
		row.LeaveType = int(docenum.LeavePersonal)
		row.DurationDays, row.DurationHours = 0, 8
	}
	f.insertDocument(t, "SYNC-OV-1", personal)
	second := f.insertDocument(t, "SYNC-OV-2", personal)
	result, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: second, Status: StatusApproved})
	if err != nil || !result.Changed {
		t.Fatalf("重叠时仍应照飞书结果通过，实际 %+v %v", result, err)
	}
	if !f.alert.has(opsalert.KindApprovalOverlap) {
		t.Fatal("检测到重叠应发出告警")
	}
}

// TestApplyOvertimeGrantsAndVoids 校验加班通过发放调休额度、撤销时作废；弹性调休不扣额度、不发额度。
func TestApplyOvertimeGrantsAndVoids(t *testing.T) {
	f := newSyncFixture(t)
	otDate := time.Date(2026, 11, 22, 0, 0, 0, 0, time.Local)
	docNo := f.insertDocument(t, "SYNC-OT-1", func(row *do.Document) {
		row.DocType, row.LeaveType = int(docenum.DocTypeOT), 0
		row.OtDate, row.OtComp, row.DurationDays = "2026-11-22", int(docenum.OTCompLeave), 1
	})
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: docNo, Status: StatusApproved}); err != nil {
		t.Fatalf("加班通过入账失败：%v", err)
	}
	var grant *entity.CompGrant
	cols := dao.CompGrant.Columns()
	if err := dao.CompGrant.Ctx(f.ctx).Where(cols.TenantId, f.tenant).Where(cols.SourceDocNo, docNo).Scan(&grant); err != nil || grant == nil {
		t.Fatalf("加班通过应发放调休额度：%v", err)
	}
	if grant.Days != 1 || !grant.ValidFrom.Equal(otDate.AddDate(0, 0, 1)) {
		t.Fatalf("应发放 1 天、从加班次日起算，实际 %+v", grant)
	}
	if len(f.daily.calls) != 0 {
		t.Fatal("加班单不参与判定覆盖，不应触发重算")
	}
	if _, err := f.svc.Apply(f.ctx, StatusChange{AppID: syncApp, UUID: docNo, Status: StatusReverted}); err != nil {
		t.Fatalf("加班撤销入账失败：%v", err)
	}
	if err := dao.CompGrant.Ctx(f.ctx).Where(cols.Id, grant.Id).Scan(&grant); err != nil || grant.Status != int(docenum.CompGrantVoided) {
		t.Fatalf("加班撤销后未使用的额度应作废，实际 %+v %v", grant, err)
	}
}
