// utils_test.go 验证 utils.go 中的共享工具函数，并提供本包测试共用的写行取值辅助函数 asString。
//
// 测试自包含且顺序无关，不依赖共享状态或网络。
package job

import "testing"

// asString 从写路径的 lark.WriteRow 值（any）取字符串，供测试断言使用：WriteRow 在 typeFields 前
// 承载的是插件构造的字符串值，命中 string 直接取用、其余类型返回空串。
func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// TestJoinContact 验证联系方式按「电话 / 邮箱」拼接，任一侧为空时只取另一侧，两侧都空返回空串。
func TestJoinContact(t *testing.T) {
	cases := []struct {
		phone, email, want string
	}{
		{"138", "a@x.com", "138 / a@x.com"},
		{"138", "", "138"},
		{"", "a@x.com", "a@x.com"},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := joinContact(c.phone, c.email); got != c.want {
			t.Errorf("joinContact(%q, %q) = %q, want %q", c.phone, c.email, got, c.want)
		}
	}
}
