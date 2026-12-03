// 本文件实现考勤日预建任务（design D22 时间表、D16「预建的第一步」、任务 8.4b）。
//
// 一轮步骤固定：
//  1. 调 shiftsync.Run 同步考勤组与班次镜像。某个应用同步失败时用它现有镜像继续预建并告警：
//     镜像表是插件自己的只读副本，上次同步的结果仍然可用；
//  2. 从镜像列出全部考勤组（已标记删除的不算），按应用分组；
//  3. 逐组查需打卡成员（groups/{id}/list_user，member_clock_type=1），跨组按 user_id 去重；
//  4. 把成员解析成员工身份（EmpID / 租户），解析不到的人不建；
//  5. 每 50 人查一次当天排班（user_daily_shifts），拼成「按人预建」入参交给 daily。
//
// 休息日与未排班照建、创建即已完成，由 daily 的预建负责；本组件不判断排班三态。
// 单个飞书接口失败按固定间隔重试 3 次，仍失败只跳过对应部分并告警（design D16）。
package daytask

import (
	"context"
	"fmt"
	"time"

	"lina-core/pkg/logger"
	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/opsalert"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// Prebuild 执行一轮考勤日预建。
func (s *serviceImpl) Prebuild(ctx context.Context) (*PrebuildResult, error) {
	var (
		workDate = dayStart(s.now())
		result   = &PrebuildResult{}
	)
	s.syncMirror(ctx)
	groups, err := s.store.LoadGroups(ctx, nil)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：考勤日预建读取考勤组镜像失败：%v", err)
		return nil, err
	}
	result.Groups = len(groups)
	for _, app := range groupByApp(groups) {
		if err = s.prebuildApp(ctx, app, workDate, result); err != nil {
			return nil, err
		}
	}
	logger.Infof(ctx, "linapro-attend：考勤日预建完成 考勤组=%d 需打卡成员=%d 新建=%d 已存在=%d 跳过=%d",
		result.Groups, result.Members, result.Created, result.Existing, result.Skipped)
	return result, nil
}

// syncMirror 在执行预建前同步一次镜像（design D16 的第二个触发点，每日同步由预建承担）。
//
// 同步失败不影响本轮：现有镜像仍可用来枚举考勤组，只是可能缺当天新建的组。失败按应用告警，
// 提示 HR 或运维核对飞书侧配置与应用凭据。
func (s *serviceImpl) syncMirror(ctx context.Context) {
	syncResult, err := s.shifts.Run(ctx)
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：预建前的考勤组/班次同步失败，改用现有镜像继续预建：%v", err)
		s.notifySkipped(ctx, fmt.Sprintf("预建前的镜像同步失败，改用现有镜像：%v", err))
		return
	}
	if syncResult == nil {
		return
	}
	for _, app := range syncResult.Apps {
		if app.Err == nil {
			continue
		}
		logger.Warningf(ctx, "linapro-attend：应用 %s 预建前的镜像同步失败，改用现有镜像继续预建：%v",
			app.AppID, app.Err)
		s.notifySkipped(ctx, fmt.Sprintf("应用=%s 预建前的镜像同步失败，改用现有镜像：%v", app.AppID, app.Err))
	}
}

// prebuildApp 为一个应用的各考勤组预建当天记录；只有数据库读写失败才返回错误。
func (s *serviceImpl) prebuildApp(
	ctx context.Context, app appGroups, workDate time.Time, result *PrebuildResult,
) error {
	members, skippedGroups := s.appMembers(ctx, app)
	if skippedGroups > 0 {
		s.notifySkipped(ctx, fmt.Sprintf(
			"应用=%s 有 %d 个考勤组读取需打卡成员失败，本轮跳过这些组", app.appID, skippedGroups))
	}
	if len(members) == 0 {
		return nil
	}
	userIDs := make([]string, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.userID)
	}
	emps, err := s.users(ctx, app.appID, userIDs)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：应用 %s 解析需打卡成员的员工身份失败，本轮跳过该应用：%v",
			app.appID, err)
		s.notifySkipped(ctx, fmt.Sprintf("应用=%s 解析员工身份失败，本轮跳过该应用：%v", app.appID, err))
		return nil
	}
	resolved, unresolved := resolveMembers(members, emps)
	result.Members += len(resolved)
	if unresolved > 0 {
		logger.Warningf(ctx, "linapro-attend：应用 %s 有 %d 名需打卡成员解析不到员工身份，本轮不建记录",
			app.appID, unresolved)
	}
	for start := 0; start < len(resolved); start += batchSize {
		end := min(start+batchSize, len(resolved))
		if err = s.prebuildBatch(ctx, app.appID, workDate, resolved[start:end], emps, result); err != nil {
			return err
		}
	}
	return nil
}

// prebuildBatch 查一批人的当天排班并调「按人预建」，结果按 daily 的返回分类计数。
func (s *serviceImpl) prebuildBatch(
	ctx context.Context, appID string, workDate time.Time,
	batch []member, emps map[string]Employee, result *PrebuildResult,
) error {
	userIDs := make([]string, 0, len(batch))
	for _, m := range batch {
		userIDs = append(userIDs, m.userID)
	}
	day := dayOf(workDate)
	shifts, err := withRetry(ctx, s.retryDelay, "当天排班", appID, func(ctx context.Context) ([]larkattend.UserDailyShift, error) {
		return s.lark.QueryUserDailyShifts(ctx, appID, userIDs, day, day)
	})
	if err != nil {
		logger.Warningf(ctx, "linapro-attend：应用 %s 查询当天排班失败，本轮跳过这批 %d 人：%v",
			appID, len(batch), err)
		s.notifySkipped(ctx, fmt.Sprintf("应用=%s 查询当天排班失败，跳过 %d 人：%v", appID, len(batch), err))
		return nil
	}
	inputs := planPrebuild(appID, workDate, batch, emps, shifts)
	outcomes, err := s.daily.Prebuild(ctx, inputs)
	if err != nil {
		logger.Errorf(ctx, "linapro-attend：应用 %s 按人预建写入失败：%v", appID, err)
		return err
	}
	countPrebuildOutcomes(outcomes, result)
	return nil
}

// appMembers 枚举一个应用下各考勤组的需打卡成员，跨组按 user_id 去重（保留首次出现的组）。
//
// 单个组的 list_user 重试用尽只跳过该组、不影响其他组，返回被跳过的组数由调用方告警。
func (s *serviceImpl) appMembers(ctx context.Context, app appGroups) (members []member, skippedGroups int) {
	var seen = make(map[string]struct{})
	for _, group := range app.groups {
		userIDs, err := withRetry(ctx, s.retryDelay, "考勤组成员", app.appID, func(ctx context.Context) ([]string, error) {
			return s.lark.ListGroupMembers(ctx, app.appID, group.GroupId, larkattend.MemberClockTypeNeedPunch)
		})
		if err != nil {
			logger.Warningf(ctx, "linapro-attend：读取考勤组 %s（应用 %s）的需打卡成员失败，跳过该组：%v",
				group.GroupId, app.appID, err)
			skippedGroups++
			continue
		}
		for _, userID := range userIDs {
			if userID == "" {
				continue
			}
			if _, dup := seen[userID]; dup {
				continue
			}
			seen[userID] = struct{}{}
			members = append(members, member{appID: app.appID, groupID: group.GroupId, userID: userID})
		}
	}
	return members, skippedGroups
}

// countPrebuildOutcomes 把「按人预建」的结果累加进本轮统计。
func countPrebuildOutcomes(outcomes []daily.PrebuildOutcome, result *PrebuildResult) {
	for _, outcome := range outcomes {
		switch outcome {
		case daily.PrebuildCreated:
			result.Created++
		case daily.PrebuildExists:
			result.Existing++
		default:
			result.Skipped++
		}
	}
}

// notifySkipped 发一条「本轮某部分被跳过」的运维告警；未装配告警出口时只留日志。
func (s *serviceImpl) notifySkipped(ctx context.Context, detail string) {
	if s.alert == nil {
		return
	}
	s.alert.Notify(ctx, opsalert.KindPrebuildSkipped, detail)
}
