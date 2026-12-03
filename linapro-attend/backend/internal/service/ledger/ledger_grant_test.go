// 本文件覆盖加班单对调休额度的影响（任务 6.4b，design D19，决策 26、30）：连真实 PostgreSQL。
package ledger

import (
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// TestGrantFromOvertimePeriodAndOnce 校验发放的有效期（加班日次日起 180 天）、最小 0.5 天，以及同一加班单只发一笔。
func TestGrantFromOvertimePeriodAndOnce(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
		otDate = day(time.November, 20)
		in     = OvertimeGrantInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "OT-G1", OTDate: otDate, Days: 1}
	)
	first, err := svc.GrantFromOvertime(ctx, in)
	if err != nil || !first.Granted {
		t.Fatalf("首次发放应成功，实际 %+v %v", first, err)
	}
	second, err := svc.GrantFromOvertime(ctx, in)
	if err != nil || second.Granted {
		t.Fatalf("同一加班单再次发放应被唯一索引挡住，实际 %+v %v", second, err)
	}
	var grants []*entity.CompGrant
	cols := dao.CompGrant.Columns()
	if err = dao.CompGrant.Ctx(ctx).Where(cols.TenantId, tenant).Where(cols.SourceDocNo, "OT-G1").Scan(&grants); err != nil {
		t.Fatalf("读取发放结果失败：%v", err)
	}
	if len(grants) != 1 {
		t.Fatalf("同一加班单应只有一笔额度，实际 %d 笔", len(grants))
	}
	got := grants[0]
	wantFrom, wantExpire := day(time.November, 21), time.Date(2027, time.May, 19, 0, 0, 0, 0, time.Local)
	if !got.ValidFrom.Equal(wantFrom) || !got.ExpireAt.Equal(wantExpire) || !got.OriginalExpireAt.Equal(wantExpire) {
		t.Fatalf("有效期应为 %s ~ %s，实际 %s ~ %s（原始到期 %s）", wantFrom.Format(dateLayout), wantExpire.Format(dateLayout),
			got.ValidFrom.Format(dateLayout), got.ExpireAt.Format(dateLayout), got.OriginalExpireAt.Format(dateLayout))
	}
	if got.Days != 1 || got.Status != int(docenum.CompGrantNormal) || got.ExtendedAt != nil {
		t.Fatalf("应发放 1 天、状态正常、未展期，实际 %+v", got)
	}

	below, err := svc.GrantFromOvertime(ctx, OvertimeGrantInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "OT-G2", OTDate: otDate, Days: 0.4})
	if err != nil || below.Granted || !below.BelowMin {
		t.Fatalf("不足 0.5 天不应发放，实际 %+v %v", below, err)
	}
}

// TestVoidOvertimeGrant 校验加班单撤销：未使用的额度作废；已用或正被预占的不作废、返回 Used（决策 30）。
func TestVoidOvertimeGrant(t *testing.T) {
	var (
		ctx    = testdb.Setup(t)
		tenant = testdb.Tenant(t, ctx)
		svc    = New()
		otDate = day(time.November, 20)
	)
	grant := func(docNo string) int64 {
		t.Helper()
		if _, err := svc.GrantFromOvertime(ctx, OvertimeGrantInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: docNo, OTDate: otDate, Days: 1}); err != nil {
			t.Fatalf("发放 %s 失败：%v", docNo, err)
		}
		var row *entity.CompGrant
		cols := dao.CompGrant.Columns()
		if err := dao.CompGrant.Ctx(ctx).Where(cols.TenantId, tenant).Where(cols.SourceDocNo, docNo).Scan(&row); err != nil || row == nil {
			t.Fatalf("读取 %s 的额度失败：%v", docNo, err)
		}
		return row.Id
	}

	unused := grant("OT-V1")
	if result, err := svc.VoidOvertimeGrant(ctx, tenant, "OT-V1"); err != nil || !result.Voided {
		t.Fatalf("未使用的额度应作废，实际 %+v %v", result, err)
	}
	if got := grantOf(t, ctx, unused); got.Status != int(docenum.CompGrantVoided) {
		t.Fatalf("状态应为已作废，实际 %d", got.Status)
	}

	reserved := grant("OT-V2")
	if err := svc.Reserve(ctx, ReserveInput{TenantID: tenant, EmpID: ledgerEmp, DocNo: "CL-V2",
		LeaveType: docenum.LeaveComp, StartDate: leaveDay, Amount: 0.5, CompGrantID: reserved}); err != nil {
		t.Fatalf("预占调休失败：%v", err)
	}
	if result, err := svc.VoidOvertimeGrant(ctx, tenant, "OT-V2"); err != nil || !result.Used || result.Voided {
		t.Fatalf("正被预占的额度不应作废，实际 %+v %v", result, err)
	}
	if _, err := svc.Deduct(ctx, tenant, "CL-V2"); err != nil {
		t.Fatalf("扣减失败：%v", err)
	}
	if result, err := svc.VoidOvertimeGrant(ctx, tenant, "OT-V2"); err != nil || !result.Used {
		t.Fatalf("已使用的额度不应作废，实际 %+v %v", result, err)
	}
	if got := grantOf(t, ctx, reserved); got.Status != int(docenum.CompGrantNormal) {
		t.Fatalf("已使用的额度状态应保持正常，实际 %d", got.Status)
	}

	if result, err := svc.VoidOvertimeGrant(ctx, tenant, "OT-NONE"); err != nil || result.Found {
		t.Fatalf("没有发放过额度的加班单应返回 Found=false，实际 %+v %v", result, err)
	}
}
