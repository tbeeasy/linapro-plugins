// 本文件是判定规则的纯逻辑单测（任务 5.3）：阈值边界、严重迟到、按缺卡计、早退、窗口未关待定，
// 以及晚走晚到的放宽计算。
package daily

import (
	"testing"
	"time"

	"lina-plugin-linapro-attend/backend/internal/service/shiftsync"
)

// judgeWorkDate 是判定测试统一的考勤日。
var judgeWorkDate = time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)

// baseJudgeInput 返回一份标准输入：09:30–18:30，迟到阈值 0、严重迟到 60、按缺卡计 120，
// 早退阈值 0、按缺卡计 120；上班窗口 09:30–11:30、下班窗口 18:30–19:30；判定时刻 20:00。
func baseJudgeInput() judgeInput {
	return judgeInput{
		onTime:            morning(judgeWorkDate, 9, 30),
		offTime:           morning(judgeWorkDate, 18, 30),
		checkinWindowEnd:  morning(judgeWorkDate, 11, 30),
		checkoutWindowEnd: morning(judgeWorkDate, 19, 30),
		thresholds: thresholds{
			lateAsLate:        0,
			lateAsSeriousLate: 60,
			lateAsLack:        120,
			earlyAsEarly:      0,
			earlyAsLack:       120,
		},
		now: morning(judgeWorkDate, 20, 0),
	}
}

// TestJudgeLateBoundary 校验打卡时间截到分钟、阈值严格大于才算（09:30:59 正常，09:31:00 迟到 1 分钟）。
func TestJudgeLateBoundary(t *testing.T) {
	cases := []struct {
		name     string
		lateSec  int
		want     checkStatus
		wantLate int
	}{
		{name: "准点", lateSec: 0, want: statusNormal, wantLate: 0},
		{name: "差 1 秒到整分", lateSec: 59, want: statusNormal, wantLate: 0},
		{name: "整分迟到 1 分钟", lateSec: 60, want: statusLate, wantLate: 1},
		{name: "迟到 59 分钟", lateSec: 59 * 60, want: statusLate, wantLate: 59},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseJudgeInput()
			punch := in.onTime.Add(time.Duration(tc.lateSec) * time.Second)
			in.checkIn = &punch
			verdict := judge(in)
			if verdict.in != tc.want || verdict.lateMinutes != tc.wantLate {
				t.Fatalf("期望 %v / %d 分钟，实际 %v / %d 分钟",
					tc.want, tc.wantLate, verdict.in, verdict.lateMinutes)
			}
		})
	}
}

// TestJudgeSeriousLateAndLack 校验严重迟到与按缺卡计的判定顺序。
func TestJudgeSeriousLateAndLack(t *testing.T) {
	cases := []struct {
		name   string
		late   time.Duration
		adjust func(*judgeInput)
		want   checkStatus
	}{
		{name: "超过严重迟到阈值", late: 61 * time.Minute, want: statusSeriousLate},
		{name: "超过按缺卡计阈值", late: 130 * time.Minute, want: statusLack},
		{
			name:   "严重迟到阈值未启用时退化为迟到",
			late:   61 * time.Minute,
			adjust: func(in *judgeInput) { in.thresholds.lateAsSeriousLate = 0 },
			want:   statusLate,
		},
		{
			name:   "按缺卡计阈值未启用时退化为严重迟到",
			late:   130 * time.Minute,
			adjust: func(in *judgeInput) { in.thresholds.lateAsLack = 0 },
			want:   statusSeriousLate,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseJudgeInput()
			if tc.adjust != nil {
				tc.adjust(&in)
			}
			punch := in.onTime.Add(tc.late)
			in.checkIn = &punch
			if got := judge(in).in; got != tc.want {
				t.Fatalf("期望 %v，实际 %v", tc.want, got)
			}
		})
	}
}

// TestJudgeEarly 校验早退与按缺卡计的早走。
func TestJudgeEarly(t *testing.T) {
	cases := []struct {
		name      string
		early     time.Duration
		want      checkStatus
		wantEarly int
	}{
		{name: "准点下班", early: 0, want: statusNormal, wantEarly: 0},
		// 18:29:59 截到 18:29，按分钟比较就是早走 1 分钟（2026-11-23 用户确认）。
		{name: "早走 1 秒", early: time.Second, want: statusEarly, wantEarly: 1},
		{name: "早走 1 分钟", early: time.Minute, want: statusEarly, wantEarly: 1},
		{name: "早走 130 分钟按缺卡计", early: 130 * time.Minute, want: statusLack, wantEarly: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseJudgeInput()
			punch := in.offTime.Add(-tc.early)
			in.checkOut = &punch
			verdict := judge(in)
			if verdict.out != tc.want || verdict.earlyMinutes != tc.wantEarly {
				t.Fatalf("期望 %v / %d 分钟，实际 %v / %d 分钟",
					tc.want, tc.wantEarly, verdict.out, verdict.earlyMinutes)
			}
		})
	}
}

// TestJudgePendingWhenWindowOpen 校验没有打卡且打卡窗口没关时该端先不判、整体待处理；
// 窗口关闭后才记缺卡（任务 5.3 与决策 14）。
func TestJudgePendingWhenWindowOpen(t *testing.T) {
	// 下班窗口还没关：下班端待定，上班端已按缺卡判定。
	in := baseJudgeInput()
	in.now = morning(judgeWorkDate, 19, 0)
	verdict := judge(in)
	if !verdict.pending || verdict.out != statusUndecided {
		t.Fatalf("下班窗口未关时下班端应待定，实际 %+v", verdict)
	}
	if verdict.in != statusLack {
		t.Fatalf("上班窗口已关时应判缺卡，实际 %v", verdict.in)
	}

	// 上班窗口也没关：两端都待定。
	in = baseJudgeInput()
	in.now = morning(judgeWorkDate, 10, 0)
	verdict = judge(in)
	if !verdict.pending || verdict.in != statusUndecided || verdict.out != statusUndecided {
		t.Fatalf("两端窗口都未关时应都待定，实际 %+v", verdict)
	}

	// 窗口全部关闭：两端都记缺卡。
	in = baseJudgeInput()
	verdict = judge(in)
	if verdict.pending || verdict.in != statusLack || verdict.out != statusLack {
		t.Fatalf("窗口关闭后两端都应记缺卡，实际 %+v", verdict)
	}
}

// TestLateOnAllowance 校验晚走晚到的多档取最大、边界相等与不放宽条件。
func TestLateOnAllowance(t *testing.T) {
	var (
		rules      = []shiftsync.LateOffLateOnRule{{LateOffMinutes: 30, LateOnMinutes: 10}, {LateOffMinutes: 60, LateOnMinutes: 30}}
		shiftOff   = morning(judgeWorkDate, 18, 30)
		shiftOffPt = &shiftOff
	)
	cases := []struct {
		name     string
		laws     []shiftsync.LateOffLateOnRule
		checkout *time.Time
		shiftOff *time.Time
		want     int
	}{
		{name: "达到最高档取最大放宽", laws: rules, checkout: timePtr(morning(judgeWorkDate, 19, 45)), shiftOff: shiftOffPt, want: 30},
		{name: "只达到低档", laws: rules, checkout: timePtr(morning(judgeWorkDate, 19, 10)), shiftOff: shiftOffPt, want: 10},
		{name: "刚好达到档位边界", laws: rules, checkout: timePtr(morning(judgeWorkDate, 18, 30).Add(time.Hour)), shiftOff: shiftOffPt, want: 30},
		{name: "没有晚走", laws: rules, checkout: timePtr(morning(judgeWorkDate, 18, 0)), shiftOff: shiftOffPt, want: 0},
		{name: "前一天没有下班卡", laws: rules, checkout: nil, shiftOff: shiftOffPt, want: 0},
		{name: "前一天休息没有应下班", laws: rules, checkout: timePtr(morning(judgeWorkDate, 19, 45)), shiftOff: nil, want: 0},
		{name: "没有规则", laws: nil, checkout: timePtr(morning(judgeWorkDate, 19, 45)), shiftOff: shiftOffPt, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lateOnAllowance(tc.laws, tc.checkout, tc.shiftOff); got != tc.want {
				t.Fatalf("期望放宽 %d 分钟，实际 %d 分钟", tc.want, got)
			}
		})
	}
}
