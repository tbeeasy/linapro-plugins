// 本文件覆盖提交时的额度预占（任务 6.4a，design D19，决策 22、28）：连真实 PostgreSQL。
//
// 为什么连库：「预占计入余额」靠 SQL 汇总（SUM amount WHERE status=预占），「覆盖请假日」靠 DATE 列范围条件，
// 替身断不出谓词与汇总写错。所有数据写在随机测试租户下，用例结束按租户硬删。
package ledger

import (
	"context"
	"strconv"
	"testing"
	"time"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// ledgerEmp 是台账用例的员工。
const ledgerEmp int64 = 7001

// day 返回 2026 年某月某日的本地 0 点。
func day(month time.Month, d int) time.Time {
	return time.Date(2026, month, d, 0, 0, 0, 0, time.Local)
}

// insertBalance 写入一行年假 / 病假台账并返回 id。
func insertBalance(
	t *testing.T, ctx context.Context, tenantID int, leaveType docenum.LeaveType,
	from, to time.Time, granted, adjust, used float64,
) int64 {
	t.Helper()
	id, err := dao.LeaveBalance.Ctx(ctx).Data(&do.LeaveBalance{
		TenantId: tenantID, EmpId: ledgerEmp, LeaveType: int(leaveType),
		ValidFrom: from, ValidTo: to, Granted: granted, Adjust: adjust, Used: used,
	}).InsertAndGetId()
	if err != nil {
		t.Fatalf("写入测试台账失败：%v", err)
	}
	return id
}

// insertGrant 写入一笔调休额度并返回 id。
func insertGrant(
	t *testing.T, ctx context.Context, tenantID int, empID int64,
	days, used float64, expireAt time.Time, status docenum.CompGrantStatus,
) int64 {
	t.Helper()
	id, err := dao.CompGrant.Ctx(ctx).Data(&do.CompGrant{
		TenantId: tenantID, EmpId: empID, Days: days, UsedDays: used,
		ValidFrom: expireAt.AddDate(0, 0, -179), ExpireAt: expireAt, OriginalExpireAt: expireAt,
		Status: int(status),
	}).InsertAndGetId()
	if err != nil {
		t.Fatalf("写入测试调休额度失败：%v", err)
	}
	return id
}

// deductionOf 读取某单据的扣减行；没有时返回 nil。
func deductionOf(t *testing.T, ctx context.Context, tenantID int, docNo string) *entity.LeaveDeduction {
	t.Helper()
	var row *entity.LeaveDeduction
	cols := dao.LeaveDeduction.Columns()
	if err := dao.LeaveDeduction.Ctx(ctx).Where(cols.TenantId, tenantID).Where(cols.DocNo, docNo).Scan(&row); err != nil {
		t.Fatalf("读取扣减行失败：%v", err)
	}
	return row
}

// balanceOf 读取一行台账。
func balanceOf(t *testing.T, ctx context.Context, id int64) *entity.LeaveBalance {
	t.Helper()
	var row *entity.LeaveBalance
	if err := dao.LeaveBalance.Ctx(ctx).Where(dao.LeaveBalance.Columns().Id, id).Scan(&row); err != nil || row == nil {
		t.Fatalf("读取台账失败：%v", err)
	}
	return row
}

// grantOf 读取一笔调休额度。
func grantOf(t *testing.T, ctx context.Context, id int64) *entity.CompGrant {
	t.Helper()
	var row *entity.CompGrant
	if err := dao.CompGrant.Ctx(ctx).Where(dao.CompGrant.Columns().Id, id).Scan(&row); err != nil || row == nil {
		t.Fatalf("读取调休额度失败：%v", err)
	}
	return row
}

// TestReserveCountsPendingReservations 校验审批中的预占计入余额（决策 22）：
// 年假发放 2 天，先预占 1.5 天，再申请 1 天应被拦截，申请 0.5 天正好用完。
func TestReserveCountsPendingReservations(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
		from   = day(time.March, 1)
	)
	balanceID := insertBalance(t, ctx, tenant, docenum.LeaveAnnual, from, from.AddDate(1, 0, -1), 2, 0, 0)
	reserve := func(docNo string, amount float64) error {
		return svc.Reserve(ctx, ReserveInput{
			TenantID: tenant, EmpID: ledgerEmp, DocNo: docNo, LeaveType: docenum.LeaveAnnual,
			StartDate: day(time.November, 20).Add(9 * time.Hour), Amount: amount,
		})
	}
	if err := reserve("LV-A", 1.5); err != nil {
		t.Fatalf("首笔 1.5 天应预占成功：%v", err)
	}
	if err := reserve("LV-B", 1); !bizerr.Is(err, CodeBalanceInsufficient) {
		t.Fatalf("剩余 0.5 天时申请 1 天应余额不足，实际 %v", err)
	}
	if deductionOf(t, ctx, tenant, "LV-B") != nil {
		t.Fatal("被拦截的单据不应留下预占行")
	}
	if err := reserve("LV-C", 0.5); err != nil {
		t.Fatalf("剩余 0.5 天申请 0.5 天应成功：%v", err)
	}
	got := deductionOf(t, ctx, tenant, "LV-A")
	if got == nil || got.SourceId != balanceID || got.Status != int(docenum.DeductionReserved) || got.Amount != 1.5 {
		t.Fatalf("预占行应指向该台账、状态预占、数量 1.5，实际 %+v", got)
	}
}

// TestReserveSickByCoveringPeriodInHours 校验病假按小时、取覆盖请假开始日的那一期台账；没有覆盖的台账时拒绝。
func TestReserveSickByCoveringPeriodInHours(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
	)
	// 两个考勤周期各一行：10-26~11-25 剩 3 小时，11-26~12-25 剩 8 小时。
	insertBalance(t, ctx, tenant, docenum.LeaveSick, day(time.October, 26), day(time.November, 25), 8, -2, 3)
	decemberID := insertBalance(t, ctx, tenant, docenum.LeaveSick, day(time.November, 26), day(time.December, 25), 8, 0, 0)

	in := ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "SK-1", LeaveType: docenum.LeaveSick,
		StartDate: day(time.November, 26).Add(14 * time.Hour), Amount: 4}
	if err := svc.Reserve(ctx, in); err != nil {
		t.Fatalf("11-26 起的病假应取 12 月周期（剩 8 小时）：%v", err)
	}
	if got := deductionOf(t, ctx, tenant, "SK-1"); got == nil || got.SourceId != decemberID {
		t.Fatalf("应扣 12 月周期的台账 %d，实际 %+v", decemberID, got)
	}
	in.DocNo, in.StartDate = "SK-2", day(time.November, 25).Add(9*time.Hour)
	if err := svc.Reserve(ctx, in); !bizerr.Is(err, CodeBalanceInsufficient) {
		t.Fatalf("11 月周期只剩 8-2-3=3 小时，申请 4 小时应不足，实际 %v", err)
	}
	in.DocNo, in.StartDate = "SK-3", day(time.January, 5)
	if err := svc.Reserve(ctx, in); !bizerr.Is(err, CodeBalanceNotFound) {
		t.Fatalf("没有覆盖 1-5 的台账应返回 CodeBalanceNotFound，实际 %v", err)
	}
}

// TestReserveCompGrantChecks 校验调休只能选一笔、属于本人、未过期、未作废、剩余扣掉预占后足够（决策 28）。
func TestReserveCompGrantChecks(t *testing.T) {
	var (
		ctx      = testdb.Setup(t)
		tenant   = testdb.Tenant(t, ctx)
		svc      = New()
		leaveDay = day(time.November, 20).Add(9 * time.Hour)
		mine     = insertGrant(t, ctx, tenant, ledgerEmp, 1, 0, day(time.December, 31), docenum.CompGrantNormal)
		others   = insertGrant(t, ctx, tenant, ledgerEmp+1, 1, 0, day(time.December, 31), docenum.CompGrantNormal)
		expired  = insertGrant(t, ctx, tenant, ledgerEmp, 1, 0, day(time.November, 19), docenum.CompGrantNormal)
		voided   = insertGrant(t, ctx, tenant, ledgerEmp, 1, 0, day(time.December, 31), docenum.CompGrantVoided)
	)
	reserve := func(docNo string, grantID int64, amount float64) error {
		return svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: docNo,
			LeaveType: docenum.LeaveComp, StartDate: leaveDay, Amount: amount, CompGrantID: grantID})
	}
	cases := []struct {
		name    string
		grantID int64
		amount  float64
		want    *bizerr.Code
	}{
		{name: "未选额度", grantID: 0, amount: 0.5, want: CodeCompGrantRequired},
		{name: "别人的额度", grantID: others, amount: 0.5, want: CodeCompGrantNotFound},
		{name: "已作废", grantID: voided, amount: 0.5, want: CodeCompGrantNotFound},
		{name: "已过期", grantID: expired, amount: 0.5, want: CodeCompGrantExpired},
		{name: "超过额度", grantID: mine, amount: 1.5, want: CodeBalanceInsufficient},
	}
	for _, c := range cases {
		if err := reserve("CL-"+c.name, c.grantID, c.amount); !bizerr.Is(err, c.want) {
			t.Fatalf("%s：期望 %s，实际 %v", c.name, c.want.RuntimeCode(), err)
		}
	}
	if err := reserve("CL-OK", mine, 0.5); err != nil {
		t.Fatalf("自己的有效额度预占 0.5 天应成功：%v", err)
	}
	if err := reserve("CL-AGAIN", mine, 1); !bizerr.Is(err, CodeBalanceInsufficient) {
		t.Fatalf("同一笔额度已预占 0.5 天，再申请 1 天应不足，实际 %v", err)
	}
}

// TestReserveSkipsLeaveWithoutLedger 校验事假 / 婚假 / 陪产假不扣余额、不写预占行。
func TestReserveSkipsLeaveWithoutLedger(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
	)
	for _, leaveType := range []docenum.LeaveType{docenum.LeavePersonal, docenum.LeaveMarriage, docenum.LeavePaternity} {
		docNo := "NL-" + strconv.Itoa(int(leaveType))
		if err := New().Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: docNo,
			LeaveType: leaveType, StartDate: day(time.November, 20), Amount: 3}); err != nil {
			t.Fatalf("类型 %d 不扣余额，不应报错：%v", leaveType, err)
		}
		if deductionOf(t, ctx, tenant, docNo) != nil {
			t.Fatalf("类型 %d 不应写预占行", leaveType)
		}
	}
}
