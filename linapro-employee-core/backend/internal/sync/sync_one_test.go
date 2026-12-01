// sync_one_test.go 覆盖单员工同步的各条分支：正常写入、事件缺工号、事件缺 user_id
// （断言绝不写身份映射）、Moka 查不到 / 非在职、公司为空 / 公司未映射、
// 应用不是身份应用、同步总开关关闭，以及与全量同步并发写同一人。
package sync

import (
	"context"
	"sync"
	"testing"

	"lina-core/pkg/bizerr"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// singleSyncAppID 是单员工同步用例中的身份应用。
const singleSyncAppID = "cli_hegs"

// newSingleSync 构造单员工同步用例的 Syncer：一个身份应用 + 指定同步开关状态。
func newSingleSync(svc *fakeEmpSvc, moka *fakeMokaFetcher, enabled bool) *Syncer {
	return NewSyncer(svc, moka, []LarkAppFetcher{&fakeLarkFetcher{appID: singleSyncAppID}}, enabled)
}

// activeMokaEmployee 返回一名在职、部门可映射公司的 Moka 员工。
func activeMokaEmployee() MokaEmployee {
	return MokaEmployee{
		EmployeeNo:       "GZ000001",
		Realname:         "Alice",
		Department:       "广州星嘉/公共部门",
		Status:           MokaStatusActive,
		OnBoardingDate:   "2021-03-01",
		EndProbationDate: "2021-06-01",
	}
}

// TestSyncOne_WritesEmployeeAndIdentity 验证入职正常路径：员工行按 Moka 档案落库、
// 身份映射写 own + user_id，返回值为写入后回读的员工行。
func TestSyncOne_WritesEmployeeAndIdentity(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}

	got, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if err != nil {
		t.Fatalf("SyncOne: %v", err)
	}
	if got == nil || got.Employee == nil {
		t.Fatalf("want synced employee, got %+v", got)
	}
	if got.LarkUserID != "uid_alice" {
		t.Fatalf("want lark user id uid_alice, got %q", got.LarkUserID)
	}
	emp := got.Employee
	if emp.EmpID == 0 || emp.TenantID != 3 {
		t.Fatalf("want emp_id 分配且租户 3，got empID=%d tenant=%d", emp.EmpID, emp.TenantID)
	}
	if emp.EmployeeNo != "GZ000001" || emp.Name != "Alice" || !emp.Active() {
		t.Fatalf("want 工号/姓名取 Moka 且在职，got %+v", emp)
	}
	if emp.OnBoardingDate != "2021-03-01" || emp.EndProbationDate != "2021-06-01" || emp.LeaveDate != "" {
		t.Fatalf("want 三个任职日期取 Moka，got 入职=%q 转正=%q 离职=%q",
			emp.OnBoardingDate, emp.EndProbationDate, emp.LeaveDate)
	}

	// 身份映射：own + user_id，且能按 user_id 反查到同一员工。
	row, ok := svc.identities[identityKey{singleSyncAppID, "ou_alice"}]
	if !ok || row.idSource != empcap.IDSourceOwn || row.empID != emp.EmpID {
		t.Fatalf("want own 身份映射指向 emp %d，got %+v ok=%v", emp.EmpID, row, ok)
	}
	id, err := svc.ResolveEmpIDByLarkUserID(ctx, singleSyncAppID, "uid_alice")
	if err != nil || id != emp.EmpID {
		t.Fatalf("want 按 user_id 反查到 emp %d，got %d err %v", emp.EmpID, id, err)
	}
}

// TestSyncOne_MissingEmployeeNo_Retryable 验证事件缺工号时按可重试处理且不写库：
// 缺工号的唯一原因是应用缺「获取用户雇佣信息」权限，补权限后重投即可。
func TestSyncOne_MissingEmployeeNo_Retryable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID: singleSyncAppID,
		OpenID:    "ou_alice",
		UserID:    "uid_alice",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncNotReady) {
		t.Fatalf("want 可重试错误 SYNC_NOT_READY，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_MissingUserID_NoIdentityWrite 验证事件缺 user_id 时拒绝且绝不写身份映射：
// UpsertLarkIdentity 是整体覆盖，写空值会把全量同步已写好的 user_id 清掉。
func TestSyncOne_MissingUserID_NoIdentityWrite(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncUnavailable) {
		t.Fatalf("want 不可重试错误 SYNC_UNAVAILABLE，got %v", err)
	}
	if len(svc.identities) != 0 {
		t.Fatalf("want 不写身份映射，got %+v", svc.identities)
	}
	if len(svc.rows) != 0 {
		t.Fatalf("want 不写员工行（user_id 校验先于 Moka 查询），got rows=%d", len(svc.rows))
	}
}

// TestSyncOne_MokaNotFound_Retryable 验证 Moka 查不到该工号时按可重试处理、不写库：
// Moka 可能还停在「待入职」，重投事件即可自动补上。
func TestSyncOne_MokaNotFound_Retryable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_ghost",
		UserID:     "uid_ghost",
		EmployeeNo: "GZ999999",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncNotReady) {
		t.Fatalf("want 可重试错误 SYNC_NOT_READY，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_MokaNotActive_Retryable 验证 Moka 报非在职时按可重试处理、不写库。
func TestSyncOne_MokaNotActive_Retryable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	departed := activeMokaEmployee()
	departed.Status = MokaStatusDeparted
	moka := &fakeMokaFetcher{employees: []MokaEmployee{departed}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncNotReady) {
		t.Fatalf("want 可重试错误 SYNC_NOT_READY，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_EmptyCompany_Retryable 验证 Moka 部门路径为空、无法确定公司时
// 按可重试处理（Moka 侧还在补部门信息），不写库。
func TestSyncOne_EmptyCompany_Retryable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	noDept := activeMokaEmployee()
	noDept.Department = ""
	moka := &fakeMokaFetcher{employees: []MokaEmployee{noDept}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncNotReady) {
		t.Fatalf("want 可重试错误 SYNC_NOT_READY，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_CompanyNotMapped_Unavailable 验证公司未在 company_tenant_map 中时
// 按不可重试处理（配置缺口），不写库。
func TestSyncOne_CompanyNotMapped_Unavailable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	unknown := activeMokaEmployee()
	unknown.Department = "未知公司/某部门"
	moka := &fakeMokaFetcher{employees: []MokaEmployee{unknown}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncUnavailable) {
		t.Fatalf("want 不可重试错误 SYNC_UNAVAILABLE，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_NotIdentityApp_Unavailable 验证投递事件的应用不是身份应用时
// 按不可重试处理，不写库。
func TestSyncOne_NotIdentityApp_Unavailable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}

	_, err := newSingleSync(svc, moka, true).SyncOne(ctx, map[string]int{"广州星嘉": 3}, "cli_login_app", empcap.SyncEmployeeInput{
		LarkAppID:  "cli_login_app",
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncUnavailable) {
		t.Fatalf("want 不可重试错误 SYNC_UNAVAILABLE，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_SyncDisabled_Unavailable 验证同步总开关关闭时拒绝写入，
// 避免本地/测试环境的库被线上 Moka 数据覆盖。
func TestSyncOne_SyncDisabled_Unavailable(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}
	syncer := newSingleSync(svc, moka, false)

	if syncer.SyncEnabled() {
		t.Fatal("want SyncEnabled=false")
	}
	_, err := syncer.SyncOne(ctx, map[string]int{"广州星嘉": 3}, singleSyncAppID, empcap.SyncEmployeeInput{
		LarkAppID:  singleSyncAppID,
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
	})
	if !bizerr.Is(err, empcap.CodeEmployeeSyncUnavailable) {
		t.Fatalf("want 不可重试错误 SYNC_UNAVAILABLE，got %v", err)
	}
	if len(svc.rows) != 0 || len(svc.identities) != 0 {
		t.Fatalf("want 不写任何数据，got rows=%d identities=%d", len(svc.rows), len(svc.identities))
	}
}

// TestSyncOne_ConcurrentWithFullSync 验证单员工同步与全量同步并发写同一人时，
// 员工行与身份映射都只落一份、且都指向同一 emp_id（幂等键分别为
// (tenant_id, 工号) 与 (app_id, open_id)，因此不需要加锁）。
func TestSyncOne_ConcurrentWithFullSync(t *testing.T) {
	ctx := context.Background()
	svc := newFakeEmpSvc()
	moka := &fakeMokaFetcher{employees: []MokaEmployee{activeMokaEmployee()}}
	lark := &fakeLarkFetcher{appID: singleSyncAppID, users: []LarkUser{{
		Name:       "Alice",
		OpenID:     "ou_alice",
		UserID:     "uid_alice",
		EmployeeNo: "GZ000001",
		Source:     empcap.IDSourceOwn,
	}}}
	companyMap := map[string]int{"广州星嘉": 3}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := NewSyncer(svc, moka, []LarkAppFetcher{lark}, true).RunFullSync(ctx, companyMap); err != nil {
			t.Errorf("RunFullSync: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		syncer := newSingleSync(svc, moka, true)
		in := empcap.SyncEmployeeInput{
			LarkAppID:  singleSyncAppID,
			OpenID:     "ou_alice",
			UserID:     "uid_alice",
			EmployeeNo: "GZ000001",
		}
		for i := range 20 {
			if _, err := syncer.SyncOne(ctx, companyMap, singleSyncAppID, in); err != nil {
				t.Errorf("SyncOne 第 %d 轮: %v", i+1, err)
				return
			}
		}
	}()
	wg.Wait()

	if len(svc.rows) != 1 {
		t.Fatalf("want 只有一行员工（并发写同一人应命中同一唯一键），got %d", len(svc.rows))
	}
	empID, err := svc.ResolveEmpIDByLarkUserID(ctx, singleSyncAppID, "uid_alice")
	if err != nil {
		t.Fatalf("want 按 user_id 反查到员工: %v", err)
	}
	ownID, err := svc.ResolveEmpIDByLarkIdentity(ctx, singleSyncAppID, "ou_alice")
	if err != nil || ownID != empID {
		t.Fatalf("want 单员工同步与全量同步写同一 emp_id %d，got %d err %v", empID, ownID, err)
	}
	if len(svc.identities) != 1 {
		t.Fatalf("want 只有一条身份映射，got %+v", svc.identities)
	}
}
