// sync_one.go 实现「同步单个员工」：由飞书通讯录成员入职事件驱动，只处理事件里
// 那一个人——按工号从 Moka 取权威档案、把公司映射到租户、覆盖员工行并写该应用
// 自己的身份映射，最后回读员工行返回。
//
// 刻意不做：离职对账、关联组织（assoc）身份、其他飞书应用的身份——这些仍归
// 每小时全量同步。两步写入分别按工号（全局唯一）与 (app_id, open_id) 唯一，
// 与全量同步并发写同一人也安全，因此这里不加锁。
//
// 错误口径：可重试（empcap.ErrSyncNotReady）表示员工在 Moka 侧还没就绪或外部
// 数据源暂时不可用，重投事件即可补上；不可重试（empcap.ErrSyncUnavailable）
// 表示重试无意义，必须先修配置或权限。

package sync

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"

	"lina-plugin-linapro-employee-core/backend/cap/empcap"
)

// SyncOne 同步飞书事件描述的单个员工，返回写入后重新读出的员工行与本次写入的 user_id。
//
// companyMap 是「公司名 → tenant_id」映射，appID 是投递事件的身份应用。
// 返回错误的分类见文件头说明；除 empcap 的两个同步错误码外，无其他可分类错误。
func (s *Syncer) SyncOne(
	ctx context.Context,
	companyMap map[string]int,
	appID string,
	in empcap.SyncEmployeeInput,
) (*empcap.SyncedEmployee, error) {
	// 0. 同步总开关关闭时不允许任何写入：该开关的用途是避免本地/测试环境被线上
	//    Moka 数据覆盖，单员工同步同样会写库，必须一并拦住。
	//    应用必须是身份应用：只有身份应用写的 open_id 才可用于登录与考勤反查，
	//    免登应用的事件不该进身份映射。
	if !s.syncEnabled {
		logger.Infof(ctx, "单员工同步: 同步总开关已关闭 app=%s open_id=%s — 跳过", appID, in.OpenID)
		return nil, empcap.ErrSyncUnavailable
	}
	if !s.isIdentityApp(appID) {
		logger.Warningf(ctx, "单员工同步: app=%s 未登记为身份应用 — 跳过", appID)
		return nil, empcap.ErrSyncUnavailable
	}
	// open_id 是身份映射的主键之一，缺失即事件不合法；重投不会改变结果。
	if in.OpenID == "" {
		logger.Warningf(ctx, "单员工同步: 事件缺少 open_id app=%s 工号=%s — 拒绝", appID, in.EmployeeNo)
		return nil, bizerr.WrapCode(gerror.New("单员工同步: 飞书事件缺少 open_id"), empcap.CodeEmployeeSyncUnavailable)
	}

	// 1. 事件缺工号：应用缺「获取用户雇佣信息」权限。这里刻意不调飞书 GetUser
	//    兜底——它用同一份权限，同样拿不到工号，兜底解决不了任何实际问题。
	if in.EmployeeNo == "" {
		logger.Warningf(ctx, "单员工同步: 事件缺少工号 app=%s open_id=%s — 待重试", appID, in.OpenID)
		return nil, empcap.ErrSyncNotReady
	}

	// 2. user_id 为空时绝不写身份映射：UpsertLarkIdentity 是 OnConflict().Save()，
	//    写空值会把全量同步已经写好的 user_id 清掉，考勤将无法按 user_id 反查员工。
	if in.UserID == "" {
		logger.Warningf(ctx, "单员工同步: 事件缺少 user_id app=%s open_id=%s 工号=%s — 跳过，不写身份映射",
			appID, in.OpenID, in.EmployeeNo)
		return nil, empcap.ErrSyncUnavailable
	}

	// 3. Moka 按工号取一条。查不到或非在职都按可重试处理：Moka 可能还停在
	//    「待入职」，重投事件即可自动补上。
	me, err := s.mokaFetcher.ListEmployee(ctx, in.EmployeeNo)
	if err != nil {
		return nil, bizerr.WrapCode(err, empcap.CodeEmployeeSyncNotReady)
	}
	if me == nil || me.Status != MokaStatusActive {
		logger.Infof(ctx, "单员工同步: Moka 中工号=%s 查不到或未在职 — 待重试", in.EmployeeNo)
		return nil, empcap.ErrSyncNotReady
	}

	// 4. 公司 = Moka 部门路径第一段；公司为空说明 Moka 侧部门还没填，待重试即可；
	//    公司未映射说明是配置缺口，重试无意义。
	company := companyOf(me.Department)
	if company == "" {
		logger.Warningf(ctx, "单员工同步: 工号=%s 的部门路径为空，无法确定公司 — 待重试", in.EmployeeNo)
		return nil, empcap.ErrSyncNotReady
	}
	tenantID, ok := companyMap[company]
	if !ok {
		logger.Warningf(ctx, "单员工同步: 公司=%q (工号=%s) 未在 company_tenant_map 中 — 跳过", company, in.EmployeeNo)
		return nil, empcap.ErrSyncUnavailable
	}

	// 5. 档案覆盖：姓名与三个任职日期都取 Moka。员工表姓名以 Moka 为权威源，
	//    用飞书事件的姓名会与全量同步互相覆盖。公司变化时写入网关会把该员工
	//    迁到 tenantID，不会另建一行。
	//    入职日期本来就不来自飞书，单员工同步当场写全，不等全量同步。
	empID, err := s.employees.UpsertEmployee(ctx, tenantID, empcap.Profile{
		Name:             me.Realname,
		EmployeeNo:       me.EmployeeNo,
		Departed:         me.Status != MokaStatusActive,
		OnBoardingDate:   me.OnBoardingDate,
		EndProbationDate: me.EndProbationDate,
		LeaveDate:        me.LeaveDate,
	})
	if err != nil {
		return nil, bizerr.WrapCode(err, empcap.CodeEmployeeSyncNotReady)
	}

	// 6. 只写本应用的 own 身份；其他应用与 assoc 身份归全量同步。
	if err = s.employees.UpsertLarkIdentity(
		ctx, appID, in.OpenID, in.UserID, empcap.IDSourceOwn, empID,
	); err != nil {
		return nil, bizerr.WrapCode(err, empcap.CodeEmployeeSyncNotReady)
	}

	// 7. 回读员工行，保证返回的是真实落库内容（EmpID/TenantID/状态/任职日期）。
	emp, err := s.employees.GetByID(ctx, empID)
	if err != nil {
		return nil, bizerr.WrapCode(err, empcap.CodeEmployeeSyncNotReady)
	}
	logger.Infof(ctx, "单员工同步完成: app=%s open_id=%s 工号=%s empID=%d tenant=%d",
		appID, in.OpenID, in.EmployeeNo, emp.EmpID, emp.TenantID)

	return &empcap.SyncedEmployee{Employee: emp, LarkUserID: in.UserID}, nil
}

// isIdentityApp 报告 appID 是否为已配置的身份应用。larkFetchers 只包含
// lark_apps 里的身份应用（免登应用被 LoadApps 过滤掉），因此命中它即满足
// 「在 lark_apps 里且 identity_app_id 为空」。
func (s *Syncer) isIdentityApp(appID string) bool {
	if appID == "" {
		return false
	}
	for _, fetcher := range s.larkFetchers {
		if fetcher.AppID() == appID {
			return true
		}
	}
	return false
}
