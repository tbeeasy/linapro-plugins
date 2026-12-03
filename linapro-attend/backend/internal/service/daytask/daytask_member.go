// 本文件实现入职事件的单人预建（任务 8.4e，design D22「入职事件」）。
//
// 只为一名刚同步进员工目录的员工建当天记录，不跑一整轮 Prebuild：
//  1. 从镜像列出该应用的考勤组，复用 appMembers 逐组查需打卡成员（重试口径同预建）；
//     目标 user_id 不在其中 → 不是需打卡成员，不建（只记调试日志）；
//  2. 单人查当天排班（user_daily_shifts，不攒批），失败按固定间隔重试，用尽跳过并告警；
//  3. 拼 daily.PrebuildInput 调「按人预建」。已有行由 INSERT ... ON CONFLICT DO NOTHING 挡住，
//     班次镜像缺行、默认班次 "9" 等边界全部沿用 daily.Prebuild 的口径，本文件不另做判断。
//
// 有考勤组读取失败、且在其余组里没找到这个人时无法断定他是不是需打卡成员：本次不建并告警，
// 由 00:05 预建、打卡时的 worker 缺行兜底或每日对账补上。
package daytask

import (
	"context"
	"fmt"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// PrebuildMember 为一名员工预建当天记录。
func (s *serviceImpl) PrebuildMember(ctx context.Context, in MemberInput) (MemberResult, error) {
	var (
		workDate = dayStart(s.now())
		result   = MemberResult{Outcome: daily.PrebuildSkipped}
	)
	groups, err := s.store.LoadGroups(ctx, nil)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：入职预建读取考勤组镜像失败（app_id=%s user_id=%s）：%v",
			in.AppID, in.LarkUserID, err)
		return result, err
	}
	target, found := s.findMember(ctx, in, groups)
	if !found {
		return result, nil
	}
	result.Member = true

	day := dayOf(workDate)
	shifts, err := withRetry(ctx, s.retryDelay, "当天排班", in.AppID, func(ctx context.Context) ([]larkattend.UserDailyShift, error) {
		return s.lark.QueryUserDailyShifts(ctx, in.AppID, []string{in.LarkUserID}, day, day)
	})
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：入职预建查询当天排班失败，本次不建（app_id=%s user_id=%s emp_id=%d）：%v",
			in.AppID, in.LarkUserID, in.Employee.EmpID, err)
		s.notifySkipped(ctx, fmt.Sprintf("应用=%s 入职预建查询当天排班失败，员工 emp_id=%d 本次不建：%v",
			in.AppID, in.Employee.EmpID, err))
		return result, nil
	}
	inputs := planPrebuild(in.AppID, workDate, []member{target},
		map[string]Employee{in.LarkUserID: in.Employee}, shifts)
	outcomes, err := s.daily.Prebuild(ctx, inputs)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：入职预建写入失败（app_id=%s emp_id=%d）：%v",
			in.AppID, in.Employee.EmpID, err)
		return result, err
	}
	if len(outcomes) == 1 {
		result.Outcome = outcomes[0]
	}
	return result, nil
}

// findMember 在该应用各考勤组的需打卡成员里找目标员工，找不到时说明原因并按需告警。
func (s *serviceImpl) findMember(ctx context.Context, in MemberInput, groups []*entity.Group) (member, bool) {
	for _, app := range groupByApp(groups) {
		if app.appID != in.AppID {
			continue
		}
		members, skippedGroups := s.appMembers(ctx, app)
		for _, m := range members {
			if m.userID == in.LarkUserID {
				return m, true
			}
		}
		if skippedGroups > 0 {
			logger.Warningf(ctx, "linapro-attend：入职预建有 %d 个考勤组读取需打卡成员失败，无法确认 user_id=%s（应用 %s）是否需打卡，本次不建",
				skippedGroups, in.LarkUserID, in.AppID)
			s.notifySkipped(ctx, fmt.Sprintf("应用=%s 入职预建有 %d 个考勤组读取需打卡成员失败，员工 emp_id=%d 本次不建",
				in.AppID, skippedGroups, in.Employee.EmpID))
			return member{}, false
		}
		break
	}
	logger.Debugf(ctx, "linapro-attend：入职员工不是任何考勤组的需打卡成员，不预建（app_id=%s user_id=%s emp_id=%d）",
		in.AppID, in.LarkUserID, in.Employee.EmpID)
	return member{}, false
}
