// 本文件覆盖管理端打卡流水列表（flowquery_list.go）：连真实 PostgreSQL。
//
//   - 数据范围：只看本租户，其他租户同一时段的流水不出现；
//   - 日期区间：含首尾两天，区间外的不出现；开始晚于结束、超过 31 天拒绝；
//   - 按工号筛选：先在本租户解析成员工，解析不到返回空页且不查流水；
//   - 当页员工信息一次批量读取，同一员工多条流水只查一次；目录不可用时列表照常返回、姓名留空。
//
// 流水按随机 app_id 写入，用例结束时按 app_id 硬删（流水表不在 testdb 的按租户清理清单里）。
package flowquery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/gogf/gf/v2/frame/g"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/plugin/capability/bizctxcap"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/empscope"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// flowFixture 准备两个租户的流水，返回本租户的管理端范围、随机 app_id 与区间首日。
func flowFixture(t *testing.T, ctx context.Context) (empscope.Scope, string, time.Time) {
	t.Helper()
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成测试 app_id 失败：%v", err)
	}
	var (
		appID  = "ut-flowq-" + hex.EncodeToString(buf)
		tenant = testdb.Tenant(t, ctx)
		other  = testdb.Tenant(t, ctx)
		day    = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
	)
	t.Cleanup(func() {
		if _, err := g.DB().Exec(ctx, "DELETE FROM plugin_linapro_attend_flow WHERE app_id = $1", appID); err != nil {
			t.Errorf("清理测试流水失败：%v", err)
		}
	})
	insert := func(recordID string, tenantID int, empID int64, at time.Time) {
		if _, err := dao.Flow.Ctx(ctx).Data(&do.Flow{
			TenantId: tenantID, AppId: appID, RecordId: appID + "-" + recordID, EmpId: empID, CheckTime: &at,
		}).Insert(); err != nil {
			t.Fatalf("写入测试流水 %s 失败：%v", recordID, err)
		}
	}
	insert("a1", tenant, 1, day.Add(9*time.Hour))                   // 首日，员工 1
	insert("a2", tenant, 1, day.Add(18*time.Hour))                  // 首日，员工 1
	insert("b1", tenant, 2, day.AddDate(0, 0, 1).Add(23*time.Hour)) // 末日最后一小时，员工 2
	insert("x1", tenant, 1, day.AddDate(0, 0, 2))                   // 末日次日 0 点：区间外
	insert("x2", tenant, 1, day.Add(-time.Second))                  // 首日前一秒：区间外
	insert("o1", other, 1, day.Add(10*time.Hour))                   // 其他租户：不可见
	scope, err := empscope.ForAdmin(bizctxcap.CurrentContext{TenantID: tenant, DataScope: 2})
	if err != nil {
		t.Fatalf("构造管理端范围失败：%v", err)
	}
	return scope, appID, day
}

// TestListRespectsScopeAndRange 校验租户隔离、区间含首尾两天、按打卡时间倒序，当页员工只批量读一次。
func TestListRespectsScopeAndRange(t *testing.T) {
	var (
		ctx               = testdb.Setup(t)
		scope, appID, day = flowFixture(t, ctx)
		loads             [][]int64
		svc               = New(nil, func(_ context.Context, empIDs []int64) (map[int64]Employee, error) {
			loads = append(loads, append([]int64(nil), empIDs...))
			return map[int64]Employee{1: {EmployeeNo: "HG001", Name: "张三"}}, nil
		})
	)
	result, err := svc.List(ctx, scope, ListQuery{From: day, To: day.AddDate(0, 0, 1)})
	if err != nil {
		t.Fatalf("查询失败：%v", err)
	}
	var mine []*Item
	for _, item := range result.Items {
		if item.Flow.AppId == appID {
			mine = append(mine, item)
		}
	}
	if len(mine) != 3 {
		t.Fatalf("本租户区间内应有 3 条（a1、a2、b1），实际 %d 条", len(mine))
	}
	if want := []string{appID + "-b1", appID + "-a2", appID + "-a1"}; mine[0].Flow.RecordId != want[0] ||
		mine[1].Flow.RecordId != want[1] || mine[2].Flow.RecordId != want[2] {
		t.Fatalf("应按打卡时间倒序，实际 %s,%s,%s", mine[0].Flow.RecordId, mine[1].Flow.RecordId, mine[2].Flow.RecordId)
	}
	if mine[1].Employee.Name != "张三" || mine[0].Employee.Name != "" {
		t.Fatalf("员工 1 应带姓名、目录里没有的员工 2 留空，实际 %+v / %+v", mine[1].Employee, mine[0].Employee)
	}
	if len(loads) != 1 {
		t.Fatalf("当页员工应只批量读取 1 次，实际 %d 次", len(loads))
	}
}

// TestListFiltersByEmployeeNo 校验按工号筛选：解析到就只看这名员工，解析不到返回空页。
func TestListFiltersByEmployeeNo(t *testing.T) {
	var (
		ctx               = testdb.Setup(t)
		scope, appID, day = flowFixture(t, ctx)
		resolvedTenant    int
		svc               = New(func(_ context.Context, tenantID int, employeeNo string) (int64, bool, error) {
			resolvedTenant = tenantID
			if employeeNo == "HG002" {
				return 2, true, nil
			}
			return 0, false, nil
		}, func(context.Context, []int64) (map[int64]Employee, error) {
			return nil, errors.New("员工目录不可用")
		})
	)
	result, err := svc.List(ctx, scope, ListQuery{From: day, To: day.AddDate(0, 0, 1), EmployeeNo: " HG002 "})
	if err != nil {
		t.Fatalf("目录不可用时列表不应失败：%v", err)
	}
	if resolvedTenant != scope.TenantID() {
		t.Fatalf("应在本租户内解析工号，实际租户 %d", resolvedTenant)
	}
	if result.Total != 1 || len(result.Items) != 1 || result.Items[0].Flow.RecordId != appID+"-b1" {
		t.Fatalf("按 HG002 应只看到 b1，实际 %+v", result)
	}
	empty, err := svc.List(ctx, scope, ListQuery{From: day, To: day, EmployeeNo: "HG404"})
	if err != nil || empty.Total != 0 || len(empty.Items) != 0 {
		t.Fatalf("解析不到的工号应返回空页，实际 %+v %v", empty, err)
	}
}

// TestListRejectsInvalidRange 校验开始晚于结束、超过 31 天都拒绝，恰好 31 天放行。
func TestListRejectsInvalidRange(t *testing.T) {
	var (
		ctx   = testdb.Setup(t)
		scope = func() empscope.Scope {
			s, err := empscope.ForAdmin(bizctxcap.CurrentContext{TenantID: testdb.Tenant(t, ctx), DataScope: 1})
			if err != nil {
				t.Fatalf("构造管理端范围失败：%v", err)
			}
			return s
		}()
		day = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
		svc = New(nil, nil)
	)
	if _, err := svc.List(ctx, scope, ListQuery{From: day, To: day.AddDate(0, 0, -1)}); !bizerr.Is(err, CodeRangeInvalid) {
		t.Fatalf("开始晚于结束应拒绝，实际 %v", err)
	}
	if _, err := svc.List(ctx, scope, ListQuery{From: day, To: day.AddDate(0, 0, MaxDays)}); !bizerr.Is(err, CodeRangeTooLong) {
		t.Fatalf("32 天应拒绝，实际 %v", err)
	}
	if _, err := svc.List(ctx, scope, ListQuery{From: day, To: day.AddDate(0, 0, MaxDays-1)}); err != nil {
		t.Fatalf("恰好 31 天应放行：%v", err)
	}
}
