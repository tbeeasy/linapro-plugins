// 本文件覆盖行锁入口的纯逻辑（design D22「行锁」，任务 8.4g）：等锁超时语句与超时错误识别。
//
// 「事务里确实生效」由 daily_lock_pg_test.go 连真实 PostgreSQL 验证；这里只守住常量与错误匹配，
// 避免 5 秒被悄悄改大 / 改小，或 PostgreSQL 换一种报文就让超时识别失效。
package daily

import "testing"

// TestLockTimeoutStatement 校验事务内设置的等锁超时就是设计要求的 5 秒。
func TestLockTimeoutStatement(t *testing.T) {
	if statement := lockTimeoutStatement(); statement != "SET LOCAL lock_timeout = '5s'" {
		t.Fatalf("等锁超时语句不对：%q", statement)
	}
}

// TestIsLockTimeout 校验 PostgreSQL 等锁超时错误（SQLSTATE 55P03）能被识别，普通错误不会误判。
func TestIsLockTimeout(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "空错误", err: nil, want: false},
		{name: "报文含 lock timeout", err: testError("ERROR: canceling statement due to lock timeout (SQLSTATE 55P03)"), want: true},
		{name: "报文含 55P03", err: testError("ERROR: 55P03"), want: true},
		{name: "其他数据库错误", err: testError("ERROR: duplicate key value violates unique constraint"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLockTimeout(tc.err); got != tc.want {
				t.Fatalf("isLockTimeout(%v) = %v，期望 %v", tc.err, got, tc.want)
			}
		})
	}
}

// testError 是只带文本的错误，用来模拟数据库报文。
type testError string

// Error 返回报文原文。
func (e testError) Error() string {
	return string(e)
}
