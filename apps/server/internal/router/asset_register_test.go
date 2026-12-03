package router

import (
	"net/http"
	"testing"
)

func TestParseRegisterLine(t *testing.T) {
	cases := []struct {
		raw    string
		want   registerLine
		failed bool
	}{
		{raw: "https://www.baidu.com", want: registerLine{host: "www.baidu.com", port: 443, scheme: "https"}},
		{raw: "https://www.baidu.com/index.php", want: registerLine{host: "www.baidu.com", port: 443, scheme: "https", url: "https://www.baidu.com/index.php"}},
		{raw: "1.1.1.1", want: registerLine{host: "1.1.1.1", isIP: true}},
		{raw: "http://1.1.1.1", want: registerLine{host: "1.1.1.1", isIP: true, port: 80, scheme: "http"}},
		{raw: "1.1.1.1:443", want: registerLine{host: "1.1.1.1", isIP: true, port: 443}},
		{raw: " http://1.1.1.1:8080/api/v1 ", want: registerLine{host: "1.1.1.1", isIP: true, port: 8080, scheme: "http", url: "http://1.1.1.1:8080/api/v1"}},
		{raw: "https://www.baidu.com/", want: registerLine{host: "www.baidu.com", port: 443, scheme: "https"}},
		{raw: "10.0.0.0/24", failed: true},
		{raw: "not a target!", failed: true},
		{raw: "1.1.1.1:99999", failed: true},
	}
	for _, c := range cases {
		got, err := parseRegisterLine(c.raw)
		if c.failed {
			if err == nil {
				t.Errorf("parseRegisterLine(%q) = %+v, want an error", c.raw, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("parseRegisterLine(%q) = %+v, %v; want %+v", c.raw, got, err, c.want)
		}
	}
}

// TestRegisterAssets: 每行登记主机, 写明或协议默认的端口成为资产, URL 的路径成为路径; 重复的行只算一次, 坏行单独报错; 再登记一遍
// 什么也不新建.
func TestRegisterAssets(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "bulk-register")
	lines := []string{"https://app.example.com", "https://app.example.com/login", "198.51.100.7", "http://198.51.100.7",
		"198.51.100.7:443", "not a target!", "198.51.100.7"}
	var out struct {
		Items []assetRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/assets/register", map[string]any{"organization_id": org.ID, "targets": lines}, &out); code != http.StatusOK {
		t.Fatalf("register = %d", code)
	}
	if len(out.Items) != 6 {
		t.Fatalf("items = %d, want 6 (the duplicate collapses)", len(out.Items))
	}
	want := []struct {
		asset, path string
		failed      bool
	}{
		{asset: "app.example.com:443"},
		{asset: "app.example.com:443", path: "app.example.com:443/login"},
		{},
		{asset: "198.51.100.7:80"},
		{asset: "198.51.100.7:443"},
		{failed: true},
	}
	for i, w := range want {
		it := out.Items[i]
		if w.failed {
			if it.Error == "" {
				t.Errorf("%s: no error", it.Target)
			}
			continue
		}
		if it.Error != "" || it.Host == nil {
			t.Fatalf("%s: error %q, host %v", it.Target, it.Error, it.Host)
		}
		if got := refLabel(it.Asset); got != w.asset {
			t.Errorf("%s: asset %q, want %q", it.Target, got, w.asset)
		}
		if got := refLabel(it.Path); got != w.path {
			t.Errorf("%s: path %q, want %q", it.Target, got, w.path)
		}
	}
	if !out.Items[0].Asset.Created || out.Items[1].Asset.Created || !out.Items[1].Path.Created {
		t.Errorf("created flags = %+v, %+v, %+v", out.Items[0].Asset, out.Items[1].Asset, out.Items[1].Path)
	}

	if code := e.do(t, "POST", "/api/v1/assets/register", map[string]any{"organization_id": org.ID, "targets": lines}, &out); code != http.StatusOK {
		t.Fatalf("register again = %d", code)
	}
	for _, it := range out.Items {
		if it.Error != "" {
			continue
		}
		if !it.AlreadyRegistered || (it.Asset != nil && it.Asset.Created) || (it.Path != nil && it.Path.Created) {
			t.Errorf("%s registered again created something: %+v", it.Target, it)
		}
	}
	if code := e.do(t, "POST", "/api/v1/assets/register", map[string]any{"targets": lines}, nil); code != http.StatusBadRequest {
		t.Errorf("register without organization = %d, want 400", code)
	}
}

func refLabel(r *registeredRef) string {
	if r == nil {
		return ""
	}
	return r.Label
}
