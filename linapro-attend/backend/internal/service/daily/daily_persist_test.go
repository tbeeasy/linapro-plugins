// 本文件覆盖每日记录批量写入的列清单约束（任务 5.6）：冲突更新必须覆盖表里除自增主键与自动时间列
// 以外的全部列，否则重算时上一轮有值、这一轮没值的列会残留旧值。
package daily

import (
	"reflect"
	"strings"
	"testing"

	"lina-plugin-linapro-attend/backend/internal/dao"
)

// dailySetExcludedColumns 是允许不出现在冲突更新里的列：自增主键与 GoFrame 自动维护的时间列。
var dailySetExcludedColumns = map[string]struct{}{
	"id":         {},
	"created_at": {},
	"updated_at": {},
}

// TestUpsertSetCoversEveryColumn 校验 dailyUpsertSet 与 dao.Daily.Columns() 完全一致。
//
// 少一列 → 该列重算时残留旧值；多一列 → 说明列清单里有表结构里不存在的名字，SQL 会直接报错。
func TestUpsertSetCoversEveryColumn(t *testing.T) {
	columns := tableColumns(t)

	// 方向一：表里的每一列（除主键与自动时间列）都要出现在更新列表里。
	for _, column := range columns {
		if _, skip := dailySetExcludedColumns[column]; skip {
			continue
		}
		want := `"` + column + `"=EXCLUDED."` + column + `"`
		if !strings.Contains(dailyUpsertSet, want) {
			t.Errorf("冲突更新列表缺少列 %s", column)
		}
	}

	// 方向二：更新列表里的每一项都必须是表里真实存在的列。
	known := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		known[column] = struct{}{}
	}
	for _, assignment := range strings.Split(dailyUpsertSet, ", ") {
		name := strings.Trim(strings.SplitN(assignment, `"=EXCLUDED."`, 2)[0], `"`)
		if _, ok := known[name]; !ok {
			t.Errorf("冲突更新列表出现表里不存在的列 %q", name)
		}
	}
}

// tableColumns 取 dao.Daily.Columns() 里的全部列名。
func tableColumns(t *testing.T) []string {
	t.Helper()
	value := reflect.ValueOf(dao.Daily.Columns())
	columns := make([]string, 0, value.NumField())
	for i := 0; i < value.NumField(); i++ {
		columns = append(columns, value.Field(i).String())
	}
	if len(columns) == 0 {
		t.Fatal("列清单为空，DAO 生成结果异常")
	}
	return columns
}

// TestWritePathsCoverEveryColumn 校验三条写入路径的列清单合起来覆盖整张业务列（design D22「谁可以改哪些列」）。
//
// 归属与刷新快照各写一部分，剩下的列由整行覆盖（审批后重算）兜住。少一列就说明新增的列没人写，
// 那样它永远只会是表默认值；反过来某一列出现在不该出现的路径里，就等于某条路径能改它不该改的列——
// 这一条由 TestAttributionSetExcludesSnapshotColumns 单独守。
func TestWritePathsCoverEveryColumn(t *testing.T) {
	columns := tableColumns(t)
	for _, column := range columns {
		if _, skip := dailySetExcludedColumns[column]; skip {
			continue
		}
		want := `"` + column + `"=EXCLUDED."` + column + `"`
		if !strings.Contains(dailyAttributionSet, want) &&
			!strings.Contains(dailySnapshotSet, want) &&
			!strings.Contains(dailyUpsertSet, want) {
			t.Errorf("列 %s 不在任何一条写入路径的更新列表里", column)
		}
	}
}

// TestAttributionSetExcludesSnapshotColumns 校验「刷新归属」的列清单里没有任何排班相关列。
//
// 这是任务 8.4f 的核心约束：worker 只能改卡与判定，改不到班次快照、班次 id 与应上下班时间。
func TestAttributionSetExcludesSnapshotColumns(t *testing.T) {
	columns := dao.Daily.Columns()
	for _, column := range []string{
		columns.ScheduleStatus,
		columns.GroupId,
		columns.ShiftId,
		columns.ShiftName,
		columns.ShiftOnTime,
		columns.ShiftOffTime,
		columns.CheckinWindowStart,
		columns.CheckinWindowEnd,
		columns.CheckoutWindowStart,
		columns.CheckoutWindowEnd,
		columns.RestSegments,
		columns.LateMinutesAsLate,
		columns.LateMinutesAsSeriousLate,
		columns.LateMinutesAsLack,
		columns.EarlyMinutesAsEarly,
		columns.EarlyMinutesAsLack,
		columns.IsFlexible,
		columns.FlexibleMinutes,
		columns.LateOffLateOnRule,
	} {
		if strings.Contains(dailyAttributionSet, `"`+column+`"`) {
			t.Errorf("刷新归属不得写排班列 %s", column)
		}
	}
}
