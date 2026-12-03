// 本文件实现管理端「按日期区间重拉」（design D22「手动重拉」、spec「每日对账与手动重拉」，任务 8.4d）。
//
// 用途：服务不可用超过飞书事件重试窗口（约 7 小时）后补数据，或 HR 改完飞书配置后立即按新配置重算。
// 一次重拉步骤固定：
//  1. 校验入参（不写库）：区间 ≤ 31 天、不含未来日期、工号 ≤ 200 个；勾选强制刷新时区间必须全部落在
//     当前考勤周期内（design D6，起始日按租户配置）；
//  2. 同步考勤组与班次镜像（shiftsync.Run）；某个应用失败时用它现有镜像继续，结果里列出该应用；
//  3. 从镜像列出全部考勤组，逐组查需打卡成员，只保留本租户、且在指定工号内（不指定为全体）的人；
//  4. 每 50 人一批：补拉区间内 user_flows（一次请求覆盖整个区间），按 record_id 幂等入库；
//     再与每日对账走同一段 reconcileBatch：排班与 user_tasks 各 1 次 → 刷新排班快照（强制时不比较班次 id）
//     → 今天缺行补建 → 刷新归属。写库全部走 daily 的共用函数，行锁与列归属由它们保证。
//
// 数据范围（design D10）：只处理 in.TenantID 的员工——流水、每日记录都只写本租户的人；镜像同步是
// 应用级配置，不属于任何租户。
//
// 失败口径：飞书接口按固定间隔重试 3 次（与预建、对账同口径）；某一部分失败只跳过这一部分，其余照常，
// 失败原因按应用列在结果里返回给页面。补拉流水失败时仍继续这批的重算：刷新归属会按 user_tasks 带出的
// 上下班卡对象补写缺失的流水。只有读镜像失败返回错误。操作者在页面上直接看到结果，因此不发运维告警。
package daytask

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-core/pkg/bizerr"
	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/do"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
	"lina-plugin-linapro-attend/backend/internal/service/period"
)

// Repull 执行一次管理端手动重拉。
func (s *serviceImpl) Repull(ctx context.Context, in RepullInput) (*RepullResult, error) {
	var (
		today    = dayStart(s.now())
		from     = dayStart(in.From)
		to       = dayStart(in.To)
		wanted   = employeeNoSet(in.EmployeeNos)
		found    = make(map[string]struct{}, len(wanted))
		counts   = &ReconcileResult{}
		failures = &reconcileFailures{}
		result   = &RepullResult{From: from, To: to}
	)
	if err := s.validateRepull(ctx, in.TenantID, from, to, today, len(wanted), in.Force); err != nil {
		return nil, err
	}
	result.MirrorFailedApps = s.repullSyncMirror(ctx)

	groups, err := s.store.LoadGroups(ctx, nil)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：手动重拉读取考勤组镜像失败：%v", err)
		return nil, err
	}
	days := reconcileDays(from, to)
	for _, app := range groupByApp(groups) {
		s.repullApp(ctx, app, in, days, today, wanted, found, counts, result, failures)
	}

	result.Rewritten = counts.Rewritten
	result.Unchanged = counts.Unchanged
	result.Skipped = counts.Skipped
	result.MissingPast = counts.MissingPast
	result.Prebuilt = counts.Prebuilt
	result.Attributed = counts.Attributed
	result.NotFoundEmployeeNos = notFoundEmployeeNos(in.EmployeeNos, found)
	for _, appID := range failures.appIDs {
		result.Failures = append(result.Failures, RepullFailure{
			AppID:  appID,
			Reason: strings.Join(failures.reasons[appID], "；"),
		})
	}
	logger.Infof(ctx, "linapro-attend：手动重拉完成 租户=%d 区间=%s~%s 强制=%t 成员=%d 补拉流水=%d 新写入流水=%d "+
		"重写快照=%d 快照未变=%d 跳过=%d 过去缺记录=%d 补建=%d 刷新归属=%d 未找到工号=%d 失败应用=%d",
		in.TenantID, period.FormatDate(from), period.FormatDate(to), in.Force, result.Members, result.FetchedFlows,
		result.InsertedFlows, result.Rewritten, result.Unchanged, result.Skipped, result.MissingPast, result.Prebuilt,
		result.Attributed, len(result.NotFoundEmployeeNos), len(result.Failures))
	return result, nil
}

// validateRepull 校验手动重拉的入参；任何一条不满足都返回业务错误，此时没有任何写入。
//
// 区间长度按日历天数比较（from 加上限天数 − 1 仍早于 to 即超限），不用小时数相除，避免夏令时等时区偏差。
// 强制刷新的周期按今天所在周期计算，起始日读租户配置（period.Service，配置缺失回落 26）。
func (s *serviceImpl) validateRepull(
	ctx context.Context, tenantID int, from, to, today time.Time, employeeCount int, force bool,
) error {
	if from.After(to) {
		return bizerr.NewCode(CodeRepullRangeInvalid)
	}
	if to.After(today) {
		return bizerr.NewCode(CodeRepullFutureDate)
	}
	if from.AddDate(0, 0, RepullMaxDays-1).Before(to) {
		return bizerr.NewCode(CodeRepullRangeTooLong,
			bizerr.P("max", RepullMaxDays), bizerr.P("days", len(reconcileDays(from, to))))
	}
	if employeeCount > RepullMaxEmployees {
		return bizerr.NewCode(CodeRepullTooManyEmployees, bizerr.P("max", RepullMaxEmployees))
	}
	if !force {
		return nil
	}
	current := s.periods.PeriodOf(ctx, tenantID, today)
	if !withinPeriod(from, to, current) {
		return bizerr.NewCode(CodeRepullForceOutsidePeriod,
			bizerr.P("start", period.FormatDate(current.Start)), bizerr.P("end", period.FormatDate(current.End)))
	}
	return nil
}

// withinPeriod 判断 [from, to] 是否全部落在周期内（含两端）。
//
// 周期的起止是 UTC 零点、考勤日是本地零点，两者只按年月日比较（yyyyMMdd 整数），不比较时刻。
// 周期为零值（周期计算失败）时一律判为不在周期内，宁可拒绝强制刷新也不放开。
func withinPeriod(from, to time.Time, current period.Period) bool {
	if current.Start.IsZero() || current.End.IsZero() {
		return false
	}
	return dayOf(from) >= dayOf(current.Start) && dayOf(to) <= dayOf(current.End)
}

// repullSyncMirror 在重拉前同步一次镜像（design D16 的第三个触发点），返回同步失败、改用现有镜像的应用。
//
// 全部失败（Run 直接返回错误）时用 "全部应用" 表示：镜像表仍可用来枚举考勤组，只是可能不是飞书最新配置。
func (s *serviceImpl) repullSyncMirror(ctx context.Context) []string {
	syncResult, err := s.shifts.Run(ctx)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：手动重拉前的考勤组/班次同步失败，改用现有镜像继续：%v", err)
		return []string{"全部应用"}
	}
	if syncResult == nil {
		return nil
	}
	var failed []string
	for _, app := range syncResult.Apps {
		if app.Err == nil {
			continue
		}
		logger.Warningf(ctx, "linapro-attend：应用 %s 手动重拉前的镜像同步失败，改用现有镜像继续：%v", app.AppID, app.Err)
		failed = append(failed, app.AppID)
	}
	return failed
}

// repullApp 对一个应用里本租户、指定范围内的需打卡成员重拉区间；失败只记到该应用名下。
func (s *serviceImpl) repullApp(
	ctx context.Context, app appGroups, in RepullInput, days []time.Time, today time.Time,
	wanted, found map[string]struct{}, counts *ReconcileResult, result *RepullResult, failures *reconcileFailures,
) {
	members, skippedGroups := s.appMembers(ctx, app)
	if skippedGroups > 0 {
		failures.add(app.appID, fmt.Sprintf("%d 个考勤组读取需打卡成员失败，这些组本次未重拉", skippedGroups))
	}
	if len(members) == 0 {
		return
	}
	userIDs := make([]string, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.userID)
	}
	emps, err := s.users(ctx, app.appID, userIDs)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：应用 %s 解析需打卡成员的员工身份失败，本次跳过该应用：%v", app.appID, err)
		failures.add(app.appID, fmt.Sprintf("解析员工身份失败：%v", err))
		return
	}
	selected := selectRepullMembers(members, emps, in.TenantID, wanted, found)
	result.Members += len(selected)
	for start := 0; start < len(selected); start += batchSize {
		end := min(start+batchSize, len(selected))
		batch := selected[start:end]
		if flowErr := s.repullFlows(ctx, app.appID, days, batch, emps, result); flowErr != nil {
			logger.Warningf(ctx, "linapro-attend：应用 %s 补拉 %d 人的流水失败，继续重算这批：%v",
				app.appID, len(batch), flowErr)
			failures.add(app.appID, flowErr.Error())
		}
		if err = s.reconcileBatch(ctx, app.appID, days, today, batch, emps, in.Force, counts); err != nil {
			logger.Errorf(ctx, "linapro-attend：应用 %s 重拉一批 %d 人失败，跳过这批、继续下一批：%v",
				app.appID, len(batch), err)
			failures.add(app.appID, err.Error())
		}
	}
}

// repullFlows 补拉一批人在区间内的打卡流水并按 record_id 幂等入库。
//
// 区间按考勤日换算成 [首日 0 点, 末日次日 0 点)，一次请求覆盖整个区间（31 天、61 天跨度均实测可用，
// 2026-11-30）。跨天班次日凌晨的下班卡可能落在区间之外，由刷新归属按 user_tasks 带出的流水对象补写。
func (s *serviceImpl) repullFlows(
	ctx context.Context, appID string, days []time.Time, batch []member, emps map[string]Employee,
	result *RepullResult,
) error {
	userIDs := make([]string, 0, len(batch))
	for _, m := range batch {
		userIDs = append(userIDs, m.userID)
	}
	var (
		checkFrom = days[0].Unix()
		checkTo   = days[len(days)-1].AddDate(0, 0, 1).Unix()
	)
	flows, err := withRetry(ctx, s.retryDelay, "区间内的打卡流水", appID,
		func(ctx context.Context) ([]larkattend.UserFlow, error) {
			return s.lark.QueryUserFlows(ctx, appID, userIDs, checkFrom, checkTo)
		})
	if err != nil {
		return gerror.Wrapf(err, "补拉 %d 人的打卡流水失败", len(batch))
	}
	rows := planRepullFlows(appID, flows, emps)
	result.FetchedFlows += len(rows)
	inserted, err := s.flows.InsertFlowsIgnore(ctx, rows)
	if err != nil {
		return gerror.Wrapf(err, "写入 %d 条补拉的打卡流水失败", len(rows))
	}
	result.InsertedFlows += inserted
	return nil
}

// selectRepullMembers 挑出属于该租户、且在指定工号内的成员，并把命中的工号记进 found。
//
// wanted 为空表示全体。解析不到员工身份的成员不参与（每日记录必须带 EmpID 与租户）。
func selectRepullMembers(
	members []member, emps map[string]Employee, tenantID int, wanted, found map[string]struct{},
) []member {
	selected := make([]member, 0, len(members))
	for _, m := range members {
		emp, ok := emps[m.userID]
		if !ok || emp.TenantID != tenantID {
			continue
		}
		if len(wanted) > 0 {
			if _, hit := wanted[emp.EmployeeNo]; !hit {
				continue
			}
			found[emp.EmployeeNo] = struct{}{}
		}
		selected = append(selected, m)
	}
	return selected
}

// planRepullFlows 把补拉到的流水转成待插入的行；解析不到员工、没有 record_id 或打卡时间非法的跳过。
//
// 字段映射与归属补流水共用 daily.FlowRow，两处写出的行一致。
func planRepullFlows(appID string, flows []larkattend.UserFlow, emps map[string]Employee) []*do.Flow {
	rows := make([]*do.Flow, 0, len(flows))
	for i := range flows {
		flow := &flows[i]
		emp, ok := emps[flow.UserID]
		if !ok || flow.RecordID == "" {
			continue
		}
		row := daily.FlowRow(appID, emp.TenantID, emp.EmpID, flow.UserID, flow)
		if row.CheckTime == nil {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// employeeNoSet 把指定工号去掉首尾空白、去重后放进集合；空串忽略。
func employeeNoSet(employeeNos []string) map[string]struct{} {
	set := make(map[string]struct{}, len(employeeNos))
	for _, no := range employeeNos {
		if no = strings.TrimSpace(no); no != "" {
			set[no] = struct{}{}
		}
	}
	return set
}

// notFoundEmployeeNos 按入参顺序列出没有命中任何成员的工号（去重、去空白）。
func notFoundEmployeeNos(employeeNos []string, found map[string]struct{}) []string {
	var (
		seen    = make(map[string]struct{}, len(employeeNos))
		missing []string
	)
	for _, no := range employeeNos {
		no = strings.TrimSpace(no)
		if no == "" {
			continue
		}
		if _, dup := seen[no]; dup {
			continue
		}
		seen[no] = struct{}{}
		if _, hit := found[no]; !hit {
			missing = append(missing, no)
		}
	}
	return missing
}
