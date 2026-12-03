// 本文件是任务编排的纯逻辑：成员去重、员工身份过滤、排班结果索引与入参装配。
//
// 全部是不碰飞书、数据库与时钟的纯函数，单元测试直接覆盖。排班三态（有班次 / 休息日 / 未排班）
// 不在本组件判断：这里只把飞书返回的 shift_id 原样交给 daily 的预建与刷新，三态口径由
// daily.scheduleOf 统一解释（shift_id="0" 休息日、"-1" 或空表示未排班）。
package daytask

import (
	"time"

	"linapro-lark-sdk/larkattend"

	"lina-plugin-linapro-attend/backend/internal/model/entity"
	"lina-plugin-linapro-attend/backend/internal/pendingq"
	"lina-plugin-linapro-attend/backend/internal/service/attribution"
	"lina-plugin-linapro-attend/backend/internal/service/daily"
)

// member 是一名需打卡成员在某考勤组的归属。
type member struct {
	// appID 是飞书应用 app_id。
	appID string
	// groupID 是飞书考勤组 id，排班结果缺这个人时按它写记录。
	groupID string
	// userID 是飞书 user_id。
	userID string
}

// appGroups 是一个应用下的考勤组集合。
type appGroups struct {
	// appID 是飞书应用 app_id。
	appID string
	// groups 是该应用的考勤组镜像行。
	groups []*entity.Group
}

// groupByApp 按应用分组，应用顺序沿用镜像的 app_id 升序，结果稳定、便于测试与排障。
func groupByApp(groups []*entity.Group) []appGroups {
	var (
		index = make(map[string]int, len(groups))
		out   = make([]appGroups, 0, len(groups))
	)
	for _, group := range groups {
		at, found := index[group.AppId]
		if !found {
			out = append(out, appGroups{appID: group.AppId})
			at = len(out) - 1
			index[group.AppId] = at
		}
		out[at].groups = append(out[at].groups, group)
	}
	return out
}

// resolveMembers 过滤出能解析到员工身份的成员，返回过滤后的成员与解析失败的人数。
//
// 解析不到的人（不在该企业、目录里没有 user_id、工号碰撞）不建记录：每日记录必须带
// EmpID 与租户，猜不出就不写（design D3 身份解析口径）。
func resolveMembers(members []member, emps map[string]Employee) (resolved []member, unresolved int) {
	resolved = make([]member, 0, len(members))
	for _, m := range members {
		if _, ok := emps[m.userID]; !ok {
			unresolved++
			continue
		}
		resolved = append(resolved, m)
	}
	return resolved, unresolved
}

// scheduleKey 是排班结果的定位键：一名成员的一个考勤日。
type scheduleKey struct {
	// userID 是飞书 user_id。
	userID string
	// day 是考勤日，yyyyMMdd 整数。
	day int
}

// scheduleIndex 把排班结果整理成（user_id, 考勤日）→ 排班，同键取第一条。
//
// 飞书对同一人同一天只返回一条；同键多条时按返回顺序取第一条，与窗口关闭结算重拉的口径一致。
// Month 或 DayNo 非法的行无法定位日期，直接忽略。
func scheduleIndex(shifts []larkattend.UserDailyShift) map[scheduleKey]larkattend.UserDailyShift {
	index := make(map[scheduleKey]larkattend.UserDailyShift, len(shifts))
	for _, shift := range shifts {
		day, ok := shiftDay(shift)
		if !ok {
			continue
		}
		key := scheduleKey{userID: shift.UserID, day: day}
		if _, dup := index[key]; dup {
			continue
		}
		index[key] = shift
	}
	return index
}

// shiftDay 把排班行还原成 yyyyMMdd 整数；月份或日号非法时返回 false。
func shiftDay(shift larkattend.UserDailyShift) (int, bool) {
	if shift.Month <= 0 || shift.DayNo <= 0 {
		return 0, false
	}
	return shift.Month/100*10000 + shift.Month%100*100 + shift.DayNo, true
}

// dayOf 把考勤日转成排班接口要求的 yyyyMMdd 整数。
func dayOf(day time.Time) int {
	return day.Year()*10000 + int(day.Month())*100 + day.Day()
}

// dayStart 返回该日期在本地时区的 0 点，与 daily 的考勤日口径一致。
func dayStart(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
}

// scheduleOfMember 返回成员该考勤日的考勤组与班次 id：排班结果没有这个人时按未排班处理。
//
// 排班行带 group_id，成员跨组或中途换组时以飞书返回的为准；没有排班行时才退回成员枚举时的组。
func scheduleOfMember(m member, workDate time.Time, index map[scheduleKey]larkattend.UserDailyShift) (string, string) {
	if shift, found := index[scheduleKey{userID: m.userID, day: dayOf(workDate)}]; found {
		return shift.GroupID, shift.ShiftID
	}
	return m.groupID, ""
}

// planPrebuild 把一批成员与当天排班拼成预建输入；解析不到员工的成员不在入参里。
func planPrebuild(
	appID string, workDate time.Time, members []member, emps map[string]Employee,
	shifts []larkattend.UserDailyShift,
) []daily.PrebuildInput {
	var (
		index  = scheduleIndex(shifts)
		inputs = make([]daily.PrebuildInput, 0, len(members))
	)
	for _, m := range members {
		emp, found := emps[m.userID]
		if !found {
			continue
		}
		groupID, shiftID := scheduleOfMember(m, workDate, index)
		inputs = append(inputs, daily.PrebuildInput{
			AppID:    appID,
			TenantID: emp.TenantID,
			EmpID:    emp.EmpID,
			WorkDate: workDate,
			GroupID:  groupID,
			ShiftID:  shiftID,
		})
	}
	return inputs
}

// planRefresh 把一批成员在一个考勤日的排班拼成刷新快照输入。
//
// 缺记录的人照样进输入：由「刷新排班快照」按行判断，报 Missing 后调用方再决定要不要预建。
// 只刷新下班窗口未关的记录由调用方设置 OnlyIfWindowOpen 表达。
func planRefresh(
	appID string, workDate time.Time, members []member, emps map[string]Employee,
	shifts []larkattend.UserDailyShift,
) []daily.SnapshotInput {
	var (
		index  = scheduleIndex(shifts)
		inputs = make([]daily.SnapshotInput, 0, len(members))
	)
	for _, m := range members {
		emp, found := emps[m.userID]
		if !found {
			continue
		}
		groupID, shiftID := scheduleOfMember(m, workDate, index)
		inputs = append(inputs, daily.SnapshotInput{
			AppID:            appID,
			TenantID:         emp.TenantID,
			EmpID:            emp.EmpID,
			WorkDate:         workDate,
			GroupID:          groupID,
			ShiftID:          shiftID,
			OnlyIfWindowOpen: true,
		})
	}
	return inputs
}

// reconcileItem 是每日对账里一名成员一个考勤日的处理单元。
type reconcileItem struct {
	// userID 是飞书 user_id，刷新归属时按它取 user_tasks 结果并写进标记。
	userID string
	// snapshot 是交给「刷新排班快照」的入参。
	snapshot daily.SnapshotInput
}

// reconcileDays 列出 [from, to] 之间的每个考勤日（含两端，按日期升序）。
func reconcileDays(from, to time.Time) []time.Time {
	days := make([]time.Time, 0, 8)
	for day := dayStart(from); !day.After(to); day = day.AddDate(0, 0, 1) {
		days = append(days, day)
	}
	return days
}

// planReconcile 把一批成员在多个考勤日的排班拼成对账的处理单元，按考勤日、再按成员顺序排列。
//
// 与排班刷新的区别：不设 OnlyIfWindowOpen（对账本来就要覆盖窗口已关的历史记录）。force 为 false 时
// 班次 id 没变就保留原快照（design D5「快照不追溯」）；只有手动重拉勾选强制刷新时传 true。
// 缺记录的人照样进单元，由「刷新排班快照」报 Missing 后再决定补建今天还是跳过过去。
// 解析不到员工的成员不进单元。
func planReconcile(
	appID string, days []time.Time, members []member, emps map[string]Employee,
	shifts []larkattend.UserDailyShift, force bool,
) []reconcileItem {
	var (
		index = scheduleIndex(shifts)
		items = make([]reconcileItem, 0, len(days)*len(members))
	)
	for _, day := range days {
		for _, m := range members {
			emp, found := emps[m.userID]
			if !found {
				continue
			}
			groupID, shiftID := scheduleOfMember(m, day, index)
			items = append(items, reconcileItem{
				userID: m.userID,
				snapshot: daily.SnapshotInput{
					AppID:    appID,
					TenantID: emp.TenantID,
					EmpID:    emp.EmpID,
					WorkDate: day,
					GroupID:  groupID,
					ShiftID:  shiftID,
					Force:    force,
				},
			})
		}
	}
	return items
}

// taskIndex 把 user_tasks 结果整理成（user_id, 考勤日）→ 打卡结果，同键取第一条。
func taskIndex(tasks []larkattend.UserTask) map[scheduleKey]larkattend.UserTask {
	index := make(map[scheduleKey]larkattend.UserTask, len(tasks))
	for _, task := range tasks {
		key := scheduleKey{userID: task.UserID, day: task.Day}
		if _, dup := index[key]; dup {
			continue
		}
		index[key] = task
	}
	return index
}

// planReconcileAttribution 为「有记录且飞书返回了这一天打卡结果」的单元拼出刷新归属的入参。
//
// present 与 items 等长，标明该单元此刻有没有每日记录（原本就有，或今天刚补建）。没有记录的不进入参：
// 过去几天只更新已有记录、不新建（spec「每日对账与手动重拉」）。飞书没返回这一天的不进入参：
// 归属写入会按「没有卡」清空已有的上下班卡，没拿到结果时宁可不动。
// 每个入参只带这一天的打卡结果，刷新归属因此只处理这一天、不顺带改前一天。
func planReconcileAttribution(
	items []reconcileItem, present []bool, tasks map[scheduleKey]larkattend.UserTask,
) []attribution.Subject {
	subjects := make([]attribution.Subject, 0, len(items))
	for i, item := range items {
		if !present[i] {
			continue
		}
		task, found := tasks[scheduleKey{userID: item.userID, day: dayOf(item.snapshot.WorkDate)}]
		if !found {
			continue
		}
		subjects = append(subjects, attribution.Subject{
			Marker: pendingq.Marker{
				AppID:      item.snapshot.AppID,
				TenantID:   item.snapshot.TenantID,
				EmpID:      item.snapshot.EmpID,
				LarkUserID: item.userID,
				WorkDate:   item.snapshot.WorkDate.Format(pendingq.WorkDateLayout),
			},
			Tasks: []larkattend.UserTask{task},
		})
	}
	return subjects
}

// groupFlowUsersByApp 把未解析流水的飞书用户按应用归组，应用顺序与组内顺序都沿用输入顺序。
func groupFlowUsersByApp(users []flowUser) (appIDs []string, byApp map[string][]string) {
	byApp = make(map[string][]string, 2)
	for _, user := range users {
		if _, seen := byApp[user.appID]; !seen {
			appIDs = append(appIDs, user.appID)
		}
		byApp[user.appID] = append(byApp[user.appID], user.larkUserID)
	}
	return appIDs, byApp
}
