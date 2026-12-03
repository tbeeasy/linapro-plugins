// 本文件覆盖数据范围纯函数：员工端固定本人、管理端只接受 data_scope 1 / 2、其余失败关闭，
// 以及 ApplyEmpScope 拼出的 SQL 条件（不连库，只取 SQL 文本断言）。
package empscope

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gogf/gf/v2/database/gdb"

	"lina-core/pkg/bizerr"
	_ "lina-core/pkg/dbdriver"
	"lina-core/pkg/plugin/capability/bizctxcap"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// TestForEmployee 校验员工端范围取自员工 JWT，缺身份时拒绝。
func TestForEmployee(t *testing.T) {
	ctx := empcap.WithEmpContext(context.Background(), empcap.EmpContext{EmpID: 42, TenantID: 7})
	scope, err := ForEmployee(ctx)
	if err != nil || scope.TenantID() != 7 || scope.EmpID() != 42 {
		t.Fatalf("员工范围应为租户 7、员工 42，实际 %+v %v", scope, err)
	}
	if _, err = ForEmployee(context.Background()); !bizerr.Is(err, CodeEmployeeContextMissing) {
		t.Fatalf("缺员工身份应返回 CodeEmployeeContextMissing，实际 %v", err)
	}
}

// TestForAdmin 校验管理端只接受「全部」与「本租户」，部门 / 本人 / 不支持 / 未设置一律拒绝。
func TestForAdmin(t *testing.T) {
	for _, scope := range []int{dataScopeAll, dataScopeTenant} {
		got, err := ForAdmin(bizctxcap.CurrentContext{TenantID: 9, DataScope: scope})
		if err != nil || got.TenantID() != 9 || got.EmpID() != 0 {
			t.Fatalf("data_scope=%d 应按租户 9 过滤且不限员工，实际 %+v %v", scope, got, err)
		}
	}
	for _, current := range []bizctxcap.CurrentContext{
		{TenantID: 9, DataScope: 3},
		{TenantID: 9, DataScope: 4},
		{TenantID: 9, DataScope: 0},
		{TenantID: 9, DataScope: dataScopeAll, DataScopeUnsupported: true},
	} {
		if _, err := ForAdmin(current); !bizerr.Is(err, CodeScopeUnsupported) {
			t.Fatalf("%+v 应按失败关闭拒绝，实际 %v", current, err)
		}
	}
}

// TestApplyEmpScopeConditions 校验拼出的条件：员工端带租户 + 员工，管理端只带租户。
//
// 用 gdb.ToSQL 只生成 SQL、不提交；连接指向本地开发库（与插件其他集成测试同一个 DSN）。
func TestApplyEmpScopeConditions(t *testing.T) {
	db, err := gdb.New(gdb.ConfigNode{Link: testDSN()})
	if err != nil {
		t.Fatalf("构造 gdb 实例失败：%v", err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(context.Background()); closeErr != nil {
			t.Logf("关闭 gdb 实例失败：%v", closeErr)
		}
	})
	build := func(scope Scope) string {
		t.Helper()
		sql, buildErr := gdb.ToSQL(context.Background(), func(ctx context.Context) error {
			_, queryErr := ApplyEmpScope(db.Model("plugin_linapro_attend_document").Ctx(ctx), "tenant_id", "emp_id", scope).All()
			return queryErr
		})
		if buildErr != nil {
			t.Fatalf("生成 SQL 失败：%v", buildErr)
		}
		return sql
	}

	employee := build(Scope{tenantID: 7, empID: 42})
	whereText(t, employee, `"tenant_id"=7`, `"emp_id"=42`)

	admin := build(Scope{tenantID: 9})
	whereText(t, admin, `"tenant_id"=9`)
	if strings.Contains(admin, "emp_id") {
		t.Fatalf("管理端范围不应限定员工，实际 %s", admin)
	}
}

// testDSN 返回集成测试库连接串：优先 LINA_TEST_DATABASE_DSN，未设置时用本地开发库（与 hack/config.yaml 一致）。
func testDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("LINA_TEST_DATABASE_DSN")); dsn != "" {
		return dsn
	}
	return "pgsql:postgres:postgres@tcp(127.0.0.1:5432)/linapro?sslmode=disable"
}

// whereText 是 SQL 片段断言的小工具。
func whereText(t *testing.T, sql string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(sql, want) {
			t.Fatalf("SQL 应包含 %q，实际 %s", want, sql)
		}
	}
}
