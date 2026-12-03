// 本文件覆盖审批结果对额度的影响（任务 6.4a，design D18 / D19，决策 19、23）：连真实 PostgreSQL。
//
// 通过扣减只扣一次、额度不足时不扣并删预占、拒绝 / 撤回释放预占、撤销按扣减行退还；调休额度走同一套路径。
package ledger

import (
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// leaveDay 是台账用例的请假日。
var leaveDay = time.Date(2026, time.November, 20, 9, 0, 0, 0, time.Local)

// TestDeductOnlyOnce 校验通过扣减把预占改为已扣、累加已用，再调一次不会重复扣。
func TestDeductOnlyOnce(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
	)
	balanceID := insertBalance(t, ctx, tenant, docenum.LeaveAnnual, day(time.March, 1), day(time.December, 31), 5, 0, 1)
	if err := svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "LV-D1",
		LeaveType: docenum.LeaveAnnual, StartDate: leaveDay, Amount: 1.5}); err != nil {
		t.Fatalf("预占失败：%v", err)
	}
	first, err := svc.Deduct(ctx, tenant, "LV-D1")
	if err != nil || !first.Deducted || first.Shortage {
		t.Fatalf("首次通过应扣减成功，实际 %+v %v", first, err)
	}
	second, err := svc.Deduct(ctx, tenant, "LV-D1")
	if err != nil || second.Deducted {
		t.Fatalf("再次通过不应重复扣减，实际 %+v %v", second, err)
	}
	if got := balanceOf(t, ctx, balanceID); got.Used != 2.5 {
		t.Fatalf("已用应为 1 + 1.5 = 2.5，实际 %v", got.Used)
	}
	if got := deductionOf(t, ctx, tenant, "LV-D1"); got == nil || got.Status != int(docenum.DeductionDeducted) {
		t.Fatalf("扣减行应变为已扣，实际 %+v", got)
	}
}

// TestDeductShortageDoesNotDeduct 校验通过时额度已不足（期间 HR 调减）：不扣、删预占、返回 Shortage（决策 23）。
func TestDeductShortageDoesNotDeduct(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
	)
	balanceID := insertBalance(t, ctx, tenant, docenum.LeaveAnnual, day(time.March, 1), day(time.December, 31), 2, 0, 0)
	if err := svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "LV-S1",
		LeaveType: docenum.LeaveAnnual, StartDate: leaveDay, Amount: 1.5}); err != nil {
		t.Fatalf("预占失败：%v", err)
	}
	// HR 调减 1 天：可用 2 − 1 = 1 天，不够 1.5 天。
	if _, err := dao.LeaveBalance.Ctx(ctx).
		Data(&do.LeaveBalance{Adjust: -1}).
		Where(dao.LeaveBalance.Columns().Id, balanceID).
		Update(); err != nil {
		t.Fatalf("调整台账失败：%v", err)
	}
	result, err := svc.Deduct(ctx, tenant, "LV-S1")
	if err != nil || result.Deducted || !result.Shortage || result.Available != 1 {
		t.Fatalf("额度不足时应不扣并返回 Shortage、可用 1 天，实际 %+v %v", result, err)
	}
	if got := balanceOf(t, ctx, balanceID); got.Used != 0 {
		t.Fatalf("额度不足时已用不应变化，实际 %v", got.Used)
	}
	if deductionOf(t, ctx, tenant, "LV-S1") != nil {
		t.Fatal("额度不足时预占行应删除，不再占用额度")
	}
}

// TestReleaseAndRefund 校验拒绝 / 撤回删除预占；撤销已通过单据把已用减回并删除扣减行。
func TestReleaseAndRefund(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
	)
	balanceID := insertBalance(t, ctx, tenant, docenum.LeaveSick, day(time.October, 26), day(time.November, 25), 16, 0, 0)
	reserve := func(docNo string) {
		t.Helper()
		if err := svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: docNo,
			LeaveType: docenum.LeaveSick, StartDate: leaveDay, Amount: 4}); err != nil {
			t.Fatalf("预占 %s 失败：%v", docNo, err)
		}
	}
	reserve("SK-R1")
	if err := svc.Release(ctx, tenant, "SK-R1"); err != nil || deductionOf(t, ctx, tenant, "SK-R1") != nil {
		t.Fatalf("拒绝后预占行应删除，err=%v", err)
	}
	reserve("SK-R2")
	if _, err := svc.Deduct(ctx, tenant, "SK-R2"); err != nil {
		t.Fatalf("扣减失败：%v", err)
	}
	if err := svc.Release(ctx, tenant, "SK-R2"); err != nil || deductionOf(t, ctx, tenant, "SK-R2") == nil {
		t.Fatalf("已扣的行不应被「释放预占」删除，err=%v", err)
	}
	if err := svc.Refund(ctx, tenant, "SK-R2"); err != nil {
		t.Fatalf("退还失败：%v", err)
	}
	if got := balanceOf(t, ctx, balanceID); got.Used != 0 {
		t.Fatalf("撤销后已用应减回 0，实际 %v", got.Used)
	}
	if deductionOf(t, ctx, tenant, "SK-R2") != nil {
		t.Fatal("撤销后扣减行应删除")
	}
	if err := svc.Refund(ctx, tenant, "SK-NONE"); err != nil {
		t.Fatalf("没有扣减行时退还不应报错：%v", err)
	}
}

// TestDeductCompGrant 校验调休请假通过后累加的是调休额度的已用天数。
func TestDeductCompGrant(t *testing.T) {
	var (
		ctx     = testdb.Setup(t)
		tenant  = testdb.Tenant(t, ctx)
		svc     = New()
		grantID = insertGrant(t, ctx, tenant, ledgerEmp, 1, 0, day(time.December, 31), docenum.CompGrantNormal)
	)
	if err := svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "CL-D1",
		LeaveType: docenum.LeaveComp, StartDate: leaveDay, Amount: 0.5, CompGrantID: grantID}); err != nil {
		t.Fatalf("预占调休失败：%v", err)
	}
	if result, err := svc.Deduct(ctx, tenant, "CL-D1"); err != nil || !result.Deducted {
		t.Fatalf("调休通过应扣减，实际 %+v %v", result, err)
	}
	if got := grantOf(t, ctx, grantID); got.UsedDays != 0.5 {
		t.Fatalf("调休额度已用应为 0.5，实际 %v", got.UsedDays)
	}
}
