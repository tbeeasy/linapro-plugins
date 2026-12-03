// 本文件实现外勤卡识别与「排除外勤卡」的纯函数（任务 5.4）。
//
// 口径（2026-11-23 确认）：
//   - 外勤卡不影响迟到早退判定：它照常参与飞书的上下班归属，判定照常进行；
//   - 每日记录只保存两端是否外勤（check_in_is_field / check_out_is_field），供后续基于位置的
//     判定使用（例如宵夜补贴要求场内卡）；
//   - 不能依赖经纬度：实测外勤卡经纬度为 0，只有 location_name 地址文字，只能用 is_field 标记。
package daily

import "time"

// Card 是一条已归属的打卡卡片，供基于位置的判定使用。
type Card struct {
	// RecordID 是飞书打卡记录 ID；为空表示该端没有卡。
	RecordID string
	// Time 是打卡时间；nil 表示该端没有卡。
	Time *time.Time
	// Field 表示该卡是否外勤卡。
	Field bool
}

// ExcludeFieldCards 返回一组卡片中排除外勤卡后的场内卡，保持原有顺序。
//
// 入参为空时返回空切片。该函数是纯函数，不读库、不看经纬度，只按 is_field 标记过滤。
func ExcludeFieldCards(cards []Card) []Card {
	kept := make([]Card, 0, len(cards))
	for _, card := range cards {
		if card.Field {
			continue
		}
		kept = append(kept, card)
	}
	return kept
}
