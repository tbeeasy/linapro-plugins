// 本文件覆盖单据查询的数据范围（任务 6.1d / 6.6，design D10，决策 3、4）：连真实 PostgreSQL。
//
// 员工端只看本人、看他人的单据号按不存在返回（越权访问）；管理端按租户过滤、看不到其他租户；筛选与分页。
package document

import (
	"context"
	"testing"
	"time"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/plugin/capability/bizctxcap"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/docenum"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/testdb"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// insertDoc 直接写入一张单据（查询用例不需要走锁与校验）。
func insertDoc(t *testing.T, ctx context.Context, tenantID int, empID int64, docNo string, status docenum.DocStatus) {
	t.Helper()
	start := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)
	end := start.Add(time.Hour)
	if _, err := dao.Document.Ctx(ctx).Data(&do.Document{
		TenantId: tenantID, DocNo: docNo, DocType: int(docenum.DocTypeLeave), EmpId: empID,
		Status: int(status), LeaveType: int(docenum.LeavePersonal), StartTime: &start, EndTime: &end,
	}).Insert(); err != nil {
		t.Fatalf("写入单据 %s 失败：%v", docNo, err)
	}
}

// TestQueryRespectsScope 校验员工端只看本人、越权查他人单据按不存在返回；管理端只看本租户。
func TestQueryRespectsScope(t *testing.T) {
	var (
		ctx     = testdb.Setup(t)
		tenant  = testdb.Tenant(t, ctx)
		other   = testdb.Tenant(t, ctx)
		svc     = &serviceImpl{now: time.Now}
		mine    = docEmp
		someone = docEmp + 1
	)
	insertDoc(t, ctx, tenant, mine, "Q-MINE-1", docenum.DocStatusPending)
	insertDoc(t, ctx, tenant, mine, "Q-MINE-2", docenum.DocStatusApproved)
	insertDoc(t, ctx, tenant, someone, "Q-SOMEONE", docenum.DocStatusPending)
	insertDoc(t, ctx, other, mine, "Q-OTHER-TENANT", docenum.DocStatusPending)

	employee, err := empscope.ForEmployee(empcap.WithEmpContext(ctx, empcap.EmpContext{EmpID: mine, TenantID: tenant}))
	if err != nil {
		t.Fatalf("构造员工范围失败：%v", err)
	}
	own, err := svc.List(ctx, employee, ListQuery{})
	if err != nil || own.Total != 2 || len(own.Items) != 2 {
		t.Fatalf("员工端只应看到本人本租户的 2 张单据，实际 %+v %v", own, err)
	}
	for _, item := range own.Items {
		if item.EmpId != mine || item.TenantId != tenant {
			t.Fatalf("员工端列表出现了他人或他租户的单据：%+v", item)
		}
	}
	if _, err = svc.Get(ctx, employee, "Q-SOMEONE"); !bizerr.Is(err, CodeDocumentNotFound) {
		t.Fatalf("员工查看他人单据应按不存在返回，实际 %v", err)
	}
	if _, err = svc.Get(ctx, employee, "Q-OTHER-TENANT"); !bizerr.Is(err, CodeDocumentNotFound) {
		t.Fatalf("员工查看其他租户的同名员工单据应按不存在返回，实际 %v", err)
	}
	if got, getErr := svc.Get(ctx, employee, "Q-MINE-1"); getErr != nil || got.DocNo != "Q-MINE-1" {
		t.Fatalf("员工查看本人单据应成功，实际 %+v %v", got, getErr)
	}

	admin, err := empscope.ForAdmin(bizctxcap.CurrentContext{TenantID: tenant, DataScope: 2})
	if err != nil {
		t.Fatalf("构造管理端范围失败：%v", err)
	}
	all, err := svc.List(ctx, admin, ListQuery{})
	if err != nil || all.Total != 3 {
		t.Fatalf("管理端应看到本租户 3 张单据、看不到其他租户，实际 %+v %v", all, err)
	}
	pending, err := svc.List(ctx, admin, ListQuery{Status: docenum.DocStatusPending, EmpID: someone})
	if err != nil || pending.Total != 1 || pending.Items[0].DocNo != "Q-SOMEONE" {
		t.Fatalf("按员工 + 状态筛选应只剩 Q-SOMEONE，实际 %+v %v", pending, err)
	}
	paged, err := svc.List(ctx, admin, ListQuery{Page: 2, Size: 2})
	if err != nil || paged.Total != 3 || len(paged.Items) != 1 {
		t.Fatalf("第 2 页（每页 2 条）应有 1 条、总数 3，实际 %+v %v", paged, err)
	}
}
