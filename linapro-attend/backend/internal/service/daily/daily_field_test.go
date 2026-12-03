// 本文件覆盖「排除外勤卡」的纯函数（任务 5.4）。
package daily

import (
	"testing"
	"time"
)

// TestExcludeFieldCards 校验只按 is_field 标记过滤，不看经纬度，并保持顺序。
func TestExcludeFieldCards(t *testing.T) {
	var (
		base  = time.Date(2026, 11, 20, 9, 30, 0, 0, time.Local)
		cards = []Card{
			{RecordID: "in-1", Time: timePtr(base), Field: false},
			{RecordID: "in-2", Time: timePtr(base.Add(time.Minute)), Field: true},
			{RecordID: "out-1", Time: nil, Field: false},
		}
	)
	kept := ExcludeFieldCards(cards)
	if len(kept) != 2 {
		t.Fatalf("应排除 1 张外勤卡，实际剩余 %d 张", len(kept))
	}
	if kept[0].RecordID != "in-1" || kept[1].RecordID != "out-1" {
		t.Fatalf("应保持原顺序，实际 %+v", kept)
	}
	if len(ExcludeFieldCards(nil)) != 0 {
		t.Fatal("空入参应返回空切片")
	}
	all := ExcludeFieldCards([]Card{{RecordID: "only", Field: true}})
	if len(all) != 0 {
		t.Fatalf("全是外勤卡时应返回空切片，实际 %+v", all)
	}
}
