// 本文件是入职事件单人预建的数据库集成测试（真实 PostgreSQL，准备工具见 internal/testdb）：
// 与真实每日记录服务连起来，需打卡成员当天的记录被创建且带班次快照；当天已有记录时再来一次入职预建
// 不重复建、不覆盖（即使飞书此刻返回了不同的排班）。
//
// 班次镜像按随机 app_id 隔离并在用例结束时硬删（testAppID），每日记录按随机租户由 testdb.Tenant 清理。
package daytask

import (
	"testing"
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/dao"
	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/testdb"
)

// TestPrebuildMemberCreatesRowOnceWithRealDaily 校验入职预建建出当天记录，重复入职预建不重复建、不覆盖。
func TestPrebuildMemberCreatesRowOnceWithRealDaily(t *testing.T) {
	var (
		ctx       = testdb.Setup(t)
		appID     = testAppID(t, ctx)
		tenantID  = testdb.Tenant(t, ctx)
		empID     = int64(tenantID)
		today     = dayStart(time.Now())
		realDaily = daily.New(nil, nil, nil, nil)
		in        = MemberInput{AppID: appID, LarkUserID: "u-new", Employee: Employee{EmpID: empID, TenantID: tenantID}}
	)
	insertShift(t, ctx, appID, "2001", 9*60+30, 18*60+30)
	newSvc := func(shiftID string) *serviceImpl {
		var (
			store = &fakeGroupStore{groups: []*entity.Group{groupOf(appID, "g1", 0)}}
			lark  = &fakeLark{
				members: map[string][]string{"g1": {"u-new"}},
				shifts:  []larkattend.UserDailyShift{shiftRow("u-new", "g1", shiftID, today)},
			}
			svc = newService(lark, &fakeShiftSync{}, realDaily, nil, defaultPeriod(t), &fakeAlert{}, store)
		)
		svc.retryDelay = 0
		return svc
	}

	result, err := newSvc("2001").PrebuildMember(ctx, in)
	if err != nil {
		t.Fatalf("入职预建失败：%v", err)
	}
	if !result.Member || result.Outcome != daily.PrebuildCreated {
		t.Fatalf("首次入职预建应新建，实际 %+v", result)
	}
	row := loadDaily(t, ctx, tenantID, empID, today)
	if row == nil || row.ShiftId != "2001" || row.ShiftOnTime == nil {
		t.Fatalf("应建出带班次 2001 快照的当天记录，实际 %+v", row)
	}
	if want := today.Add(9*time.Hour + 30*time.Minute); !row.ShiftOnTime.In(time.Local).Equal(want) {
		t.Fatalf("应上班时间应为 09:30，实际 %s", row.ShiftOnTime.In(time.Local).Format(time.DateTime))
	}

	// 飞书此刻返回休息日：已有记录必须原样保留，不能被改成休息。
	result, err = newSvc("0").PrebuildMember(ctx, in)
	if err != nil {
		t.Fatalf("第二次入职预建失败：%v", err)
	}
	if !result.Member || result.Outcome != daily.PrebuildExists {
		t.Fatalf("已有记录时应报告 Exists，实际 %+v", result)
	}
	count, err := dao.Daily.Ctx(ctx).
		Where(do.Daily{TenantId: tenantID, EmpId: empID}).
		Where(dao.Daily.Columns().WorkDate, today.Format(time.DateOnly)).
		Count()
	if err != nil {
		t.Fatalf("统计当天记录失败：%v", err)
	}
	if count != 1 {
		t.Fatalf("当天应只有 1 条记录，实际 %d 条", count)
	}
	if again := loadDaily(t, ctx, tenantID, empID, today); again.ShiftId != "2001" ||
		again.ScheduleStatus != row.ScheduleStatus || !again.ShiftOnTime.Equal(*row.ShiftOnTime) {
		t.Fatalf("已有记录不应被覆盖，之前 %+v，之后 %+v", row, again)
	}
}

// TestPrebuildMemberSkipsNonMemberWithRealDaily 校验不是需打卡成员时库里不出现这个人的记录。
func TestPrebuildMemberSkipsNonMemberWithRealDaily(t *testing.T) {
	var (
		ctx      = testdb.Setup(t)
		appID    = testAppID(t, ctx)
		tenantID = testdb.Tenant(t, ctx)
		empID    = int64(tenantID)
		today    = dayStart(time.Now())
		store    = &fakeGroupStore{groups: []*entity.Group{groupOf(appID, "g1", 0)}}
		lark     = &fakeLark{members: map[string][]string{"g1": {"someone-else"}}}
		svc      = newService(lark, &fakeShiftSync{}, daily.New(nil, nil, nil, nil), nil, defaultPeriod(t), &fakeAlert{}, store)
	)
	result, err := svc.PrebuildMember(ctx, MemberInput{
		AppID: appID, LarkUserID: "u-new", Employee: Employee{EmpID: empID, TenantID: tenantID},
	})
	if err != nil {
		t.Fatalf("入职预建不应失败：%v", err)
	}
	if result.Member {
		t.Fatalf("不是需打卡成员，实际 %+v", result)
	}
	if row := loadDaily(t, ctx, tenantID, empID, today); row != nil {
		t.Fatalf("不是需打卡成员不应建记录，实际 %+v", row)
	}
}
