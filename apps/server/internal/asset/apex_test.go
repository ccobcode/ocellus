package asset

import "testing"

// TestApex: 根域按公共后缀表取可注册域 (两级后缀多取一级), 不在表里的顶级域按一级算, 认不出的是域名本身.
func TestApex(t *testing.T) {
	for in, want := range map[string]string{
		"www.shop.example.co.uk": "example.co.uk",
		"api.example.com":        "example.com",
		"example.com":            "example.com",
		"a.b.erpapp.cn":          "erpapp.cn",
		"oa.6qedu.com.cn":        "6qedu.com.cn",
		"www.g1.test":            "g1.test",
		"localhost":              "localhost",
	} {
		if got := Apex(in); got != want {
			t.Errorf("Apex(%q) = %q, want %q", in, got, want)
		}
	}
}
