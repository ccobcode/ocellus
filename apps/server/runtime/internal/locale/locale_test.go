package locale

import (
	"net/http/httptest"
	"slices"
	"testing"
)

func TestOf(t *testing.T) {
	cases := []struct {
		cookie, accept, want string
	}{
		{"", "zh-CN,zh;q=0.9,en;q=0.8", ZhCN},
		{"", "zh-TW", ZhCN},
		{"", "en-US,en;q=0.9,zh-CN;q=0.8", En},
		{"", "fr-CH, fr;q=0.9", En},
		{"", "en;q=0.5, zh-CN;q=0.9", ZhCN},
		{"", "*, zh-HK;q=0.5", ZhCN},
		{"", "zh-CN;q=0, en", En},
		{"", "", En},
		{"en", "zh-CN", En},
		{"zh-CN", "en-US", ZhCN},
		{"zh", "en-US", En}, // 不是两种写法之一: 不算选过
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/login", nil)
		if c.accept != "" {
			r.Header.Set("Accept-Language", c.accept)
		}
		if c.cookie != "" {
			r.Header.Set("Cookie", Cookie+"="+c.cookie)
		}
		if got := Of(r); got != c.want {
			t.Errorf("cookie %q, Accept-Language %q: %s, 想要 %s", c.cookie, c.accept, got, c.want)
		}
	}
	if got := Preferred("a;q=0.1, b, c;q=0.5, d"); !slices.Equal(got, []string{"b", "d", "c", "a"}) {
		t.Errorf("偏好次序 %v", got)
	}
}
