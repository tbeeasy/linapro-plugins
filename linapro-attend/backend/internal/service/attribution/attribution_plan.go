// 本文件是归属 worker 的纯逻辑：标记分组切批、user_tasks 日期区间、实时归属范围判定。
//
// 全部是不碰 Redis、飞书与数据库的纯函数，单元测试直接覆盖。
package attribution

import (
	"sort"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"

	"lina-plugin-linapro-attend/backend/internal/pendingq"
)

// batchSize 是一次 user_tasks 调用的人数上限（design D3「批大小固定为 50 人」）。
//
// 共享库 larkattend 也按 50 人切片；worker 在自己这一层先切好，是为了让「一批」既是一次飞书调用，
// 也是一组日志与失败处理的单位。
const batchSize = 50

// dayLayout 是 user_tasks 日期参数的整数格式 yyyyMMdd。
const dayLayout = "20060102"

// realtimeDays 是实时归属范围覆盖的天数：只含考勤日当天（spec「待归属标记与批量归属」，
// 2026-11-20 用户确认 T+1）。当前时间到了考勤日次日 0 点，失败的标记就不再推迟，交给每日对账；
// 每日对账（任务 8.4）在 0 点之后执行，当天放弃的标记当晚补回。
const realtimeDays = 1

// item 是一条已反解的到期标记。
type item struct {
	// entry 是读取时的原样标记，收尾时按它的分数做条件删除 / 推迟。
	entry pendingq.Entry
	// marker 是反解后的标记。
	marker pendingq.Marker
}

// batch 是一次 user_tasks 调用：同一应用、同一考勤日、≤50 个不重复的飞书 user_id。
type batch struct {
	// appID 是飞书应用 app_id。
	appID string
	// workDate 是考勤日，yyyy-MM-dd。
	workDate string
	// userIDs 是不重复的飞书 user_id，顺序与首次出现的标记一致。
	userIDs []string
	// items 是本批覆盖的标记；同一 user_id 可能对应多条（例如员工映射变化前后各入队一次）。
	items []item
}

// groupKey 是分组键：同一应用、同一考勤日的人可以合成一次调用（日期区间相同）。
type groupKey struct {
	appID    string
	workDate string
}

// planBatches 把到期标记按（应用, 考勤日）分组，组内按人去重后每 50 人切一批。
//
// 组按 app_id、考勤日升序排列，组内保持输入顺序（即分数先后），结果确定、便于测试与排障。
func planBatches(items []item) []batch {
	groups := make(map[groupKey][]item)
	for _, it := range items {
		key := groupKey{appID: it.marker.AppID, workDate: it.marker.WorkDate}
		groups[key] = append(groups[key], it)
	}
	keys := make([]groupKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].appID != keys[j].appID {
			return keys[i].appID < keys[j].appID
		}
		return keys[i].workDate < keys[j].workDate
	})

	batches := make([]batch, 0, len(keys))
	for _, key := range keys {
		batches = append(batches, splitGroup(key, groups[key])...)
	}
	return batches
}

// splitGroup 把同一（应用, 考勤日）的标记按不重复 user_id 每 50 人切一批；
// 同一 user_id 的多条标记总在同一批。
func splitGroup(key groupKey, items []item) []batch {
	var (
		batches   []batch
		batchOfID = make(map[string]int)
	)
	for _, it := range items {
		userID := it.marker.LarkUserID
		index, seen := batchOfID[userID]
		if !seen {
			if len(batches) == 0 || len(batches[len(batches)-1].userIDs) >= batchSize {
				batches = append(batches, batch{appID: key.appID, workDate: key.workDate})
			}
			index = len(batches) - 1
			batchOfID[userID] = index
			batches[index].userIDs = append(batches[index].userIDs, userID)
		}
		batches[index].items = append(batches[index].items, it)
	}
	return batches
}

// queryDateRange 返回 user_tasks 的日期区间：考勤日前一天 ~ 考勤日，均为 yyyyMMdd 整数。
//
// 带上前一天是因为跨天班的卡（例如次日上午的下班卡）会被飞书归到前一天（design D4、S6）。
func queryDateRange(workDate string) (from, to int, err error) {
	day, err := time.Parse(pendingq.WorkDateLayout, workDate)
	if err != nil {
		return 0, 0, gerror.Wrapf(err, "考勤日 %q 不是 yyyy-MM-dd", workDate)
	}
	return dayInt(day.AddDate(0, 0, -1)), dayInt(day), nil
}

// dayInt 把日期格式化为 yyyyMMdd 整数。
func dayInt(day time.Time) int {
	var value int
	for _, ch := range day.Format(dayLayout) {
		value = value*10 + int(ch-'0')
	}
	return value
}

// beyondRealtime 报告 now 是否已超出该考勤日的实时归属范围（只含考勤日当天，次日 0 点起超出）。
//
// 考勤日按 now 所在时区解释，与接入层用打卡时间本地日期算考勤日的口径一致。
// 考勤日无法解析时按已超出处理：这类标记无法再处理，移出比反复推迟更好。
func beyondRealtime(workDate string, now time.Time) bool {
	day, err := time.ParseInLocation(pendingq.WorkDateLayout, workDate, now.Location())
	if err != nil {
		return true
	}
	return !now.Before(day.AddDate(0, 0, realtimeDays))
}
