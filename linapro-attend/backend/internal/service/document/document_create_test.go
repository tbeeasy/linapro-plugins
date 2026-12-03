// 本文件覆盖单据写入（任务 6.1c，design D17，决策 10、11）：连真实 PostgreSQL 与本地 Redis。
//
// 覆盖：与有效单据重叠被拦截、已拒绝单据不算重叠、并发两次重叠提交只成功一次、额度不足时整单回滚、
// 法定节假日加班补偿被强制为两者都要。
package document

import (
	"context"
	"sync"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/doclock"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/ledger"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// docEmp 是单据用例的员工。
const docEmp int64 = 8101

// newTestService 用真实 Redis 锁与真实台账构造单据服务。
func newTestService(t *testing.T) *serviceImpl {
	t.Helper()
	locker, err := doclock.New(testdb.Redis(t))
	if err != nil {
		t.Fatalf("构造单据锁失败：%v", err)
	}
	svc, ok := New(locker, ledger.New()).(*serviceImpl)
	if !ok {
		t.Fatal("New 应返回 *serviceImpl")
	}
	return svc
}

// personalLeave 返回一张事假（按小时、不扣余额）输入，时段为某天 from 点到 to 点。
func personalLeave(tenantID int, from, to int) CreateInput {
	base := time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
	return CreateInput{
		TenantID: tenantID, EmpID: docEmp, EmployeeName: "测试员工", Position: "运营", Reason: "私事",
		DocType: docenum.DocTypeLeave, LeaveType: docenum.LeavePersonal,
		StartTime: base.Add(time.Duration(from) * time.Hour), EndTime: base.Add(time.Duration(to) * time.Hour),
		DurationHours: float64(to - from), AppID: "cli_test",
	}
}

// countDocs 统计某租户的单据数。
func countDocs(t *testing.T, ctx context.Context, tenantID int) int {
	t.Helper()
	count, err := dao.Document.Ctx(ctx).Where(dao.Document.Columns().TenantId, tenantID).Count()
	if err != nil {
		t.Fatalf("统计单据失败：%v", err)
	}
	return count
}

// TestCreateRejectsOverlap 校验与审批中单据重叠被拦截；把旧单据改为已拒绝后，同一时段可以再提交（决策 11）。
func TestCreateRejectsOverlap(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService(t)
	)
	first, err := svc.Create(ctx, personalLeave(tenant, 9, 12))
	if err != nil {
		t.Fatalf("首张单据应写入成功：%v", err)
	}
	if first.Status != int(docenum.DocStatusPending) || first.DocNo == "" || first.AppId != "cli_test" {
		t.Fatalf("新单据应为审批中、带单据号与提交应用，实际 %+v", first)
	}
	if _, err = svc.Create(ctx, personalLeave(tenant, 11, 14)); !bizerr.Is(err, CodeOverlap) {
		t.Fatalf("与审批中单据重叠应被拦截，实际 %v", err)
	}
	if _, err = svc.Create(ctx, personalLeave(tenant, 12, 14)); err != nil {
		t.Fatalf("首尾相接（12:00 结束、12:00 开始）不算重叠：%v", err)
	}
	if _, err = dao.Document.Ctx(ctx).Data(&do.Document{Status: int(docenum.DocStatusRejected)}).
		Where(dao.Document.Columns().Id, first.Id).Update(); err != nil {
		t.Fatalf("改为已拒绝失败：%v", err)
	}
	if _, err = svc.Create(ctx, personalLeave(tenant, 9, 12)); err != nil {
		t.Fatalf("已拒绝的单据不算重叠，应能再次提交：%v", err)
	}
}

// TestCreateConcurrentOnlyOneSucceeds 校验同一员工两次重叠提交并发到达时只成功一次（design D17）。
//
// afterOverlapCheck 把「重叠校验之后、插入之前」拉长 300ms：没有员工锁时两次提交都会在对方插入前通过重叠校验，
// 两张都写入；有锁时第二次要么等到第一次提交后读到重叠，要么重试用尽返回「单据正在处理」。
func TestCreateConcurrentOnlyOneSucceeds(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService(t)
		wg     sync.WaitGroup
		errs   = make([]error, 2)
	)
	svc.afterOverlapCheck = func() { time.Sleep(300 * time.Millisecond) }
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.Create(ctx, personalLeave(tenant, 9+i, 12+i))
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case bizerr.Is(err, CodeOverlap), bizerr.Is(err, doclock.CodeDocBusy):
		default:
			t.Fatalf("失败的一方应是时间重叠或单据正在处理，实际 %v", err)
		}
	}
	if succeeded != 1 || countDocs(t, ctx, tenant) != 1 {
		t.Fatalf("并发两次重叠提交应只成功一次，实际成功 %d 次、写入 %d 张（errs=%v）", succeeded, countDocs(t, ctx, tenant), errs)
	}
}

// TestCreateRollsBackWhenBalanceInsufficient 校验额度不足时整单回滚：不留单据、不留预占。
func TestCreateRollsBackWhenBalanceInsufficient(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService(t)
		in     = personalLeave(tenant, 9, 18)
	)
	if _, err := dao.LeaveBalance.Ctx(ctx).Data(&do.LeaveBalance{
		TenantId: tenant, EmpId: docEmp, LeaveType: int(docenum.LeaveAnnual),
		ValidFrom: "2026-03-01", ValidTo: "2027-02-28", Granted: 0.5,
	}).Insert(); err != nil {
		t.Fatalf("写入台账失败：%v", err)
	}
	in.LeaveType, in.DurationHours, in.DurationDays = docenum.LeaveAnnual, 0, 1
	if _, err := svc.Create(ctx, in); !bizerr.Is(err, ledger.CodeBalanceInsufficient) {
		t.Fatalf("年假只剩 0.5 天时请 1 天应余额不足，实际 %v", err)
	}
	if countDocs(t, ctx, tenant) != 0 {
		t.Fatal("额度不足时单据应随事务回滚")
	}
	deductions, err := dao.LeaveDeduction.Ctx(ctx).Where(dao.LeaveDeduction.Columns().TenantId, tenant).Count()
	if err != nil || deductions != 0 {
		t.Fatalf("额度不足时不应留下预占，实际 %d %v", deductions, err)
	}

	in.DurationDays = 0.5
	created, err := svc.Create(ctx, in)
	if err != nil {
		t.Fatalf("请 0.5 天应成功：%v", err)
	}
	var deduction *entity.LeaveDeduction
	if err = dao.LeaveDeduction.Ctx(ctx).Where(dao.LeaveDeduction.Columns().DocNo, created.DocNo).Scan(&deduction); err != nil || deduction == nil {
		t.Fatalf("成功的年假单应有预占行：%v", err)
	}
}

// TestCreateStatutoryOvertimeForcesBoth 校验法定节假日加班的补偿方式被强制为两者都要。
func TestCreateStatutoryOvertimeForcesBoth(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = newTestService(t)
		otDate = time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local)
	)
	if _, err := dao.Holiday.Ctx(ctx).Data(&do.Holiday{
		TenantId: tenant, WorkDate: "2026-10-01", IsStatutoryHoliday: 1, IsAttendance: 1, Remark: "国庆",
	}).Insert(); err != nil {
		t.Fatalf("写入节假日失败：%v", err)
	}
	created, err := svc.Create(ctx, CreateInput{
		TenantID: tenant, EmpID: docEmp, Position: "运营", Reason: "国庆值班", DocType: docenum.DocTypeOT,
		StartTime: otDate.Add(9 * time.Hour), EndTime: otDate.Add(18 * time.Hour), OTDate: otDate,
		DurationDays: 1, OTComp: docenum.OTCompPay,
	})
	if err != nil {
		t.Fatalf("法定节假日加班应写入成功：%v", err)
	}
	if created.OtComp != int(docenum.OTCompBoth) || !created.OtDate.Equal(otDate) {
		t.Fatalf("补偿方式应为两者都要、加班日期为 10-01，实际 %d %s", created.OtComp, created.OtDate)
	}
}
