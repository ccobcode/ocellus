package rule

import (
	"slices"
	"testing"
	"time"
)

func TestRuleSetBucketsAndTwoStageChaining(t *testing.T) {
	rules := []Rule{
		{Key: "nginx", Name: "Nginx", Category: "server", DSL: `http.header="Server: nginx" || service.banner="nginx"`},
		{Key: "redis", Name: "Redis", Category: "database", DSL: `host.tcp_port=6379 && service.banner="redis_version"`},
		{Key: "spring-on-nginx", Name: "Spring-Behind-Nginx", Category: "framework", DSL: `service.app=="Nginx" && http.body.content="Whitelabel Error Page"`},
		{Key: "corp-tls", Name: "Corp-TLS", Category: "app", DSL: `tls.version="1.3" && cert.san*="*.corp.test"`},
	}
	set := CompileSet(rules)
	if set.Len() != 4 || set.Revision() == "" {
		t.Fatalf("compiled set len=%d rev=%q", set.Len(), set.Revision())
	}
	// Revision 与输入顺序无关.
	rev2 := Revision([]Rule{rules[3], rules[1], rules[0], rules[2]})
	if rev2 != set.Revision() {
		t.Fatalf("revision depends on slice order: %q vs %q", rev2, set.Revision())
	}

	// 1. Redis 命中端口分桶 (6379), HTTP/TLS 规则全部跳过.
	redisSub := &Subject{
		IP:        "192.0.2.10",
		Port:      6379,
		Transport: "tcp",
		RawBanner: "# Server\r\nredis_version:7.2.4\r\n",
	}
	if got := set.Match(redisSub); !slices.Equal(got, []string{"Redis"}) {
		t.Fatalf("redis match = %v, want [Redis]", got)
	}

	// 2. 两阶段联动: 阶段一命中 Nginx, 阶段二依赖 service.app=="Nginx" 命中 Spring-Behind-Nginx, 同时命中 TLS 证书通配.
	code := 500
	webSub := &Subject{
		Hostname:        "api.corp.test",
		IP:              "192.0.2.20",
		Port:            443,
		Security:        "tls",
		TLSVersion:      "TLSv1.3",
		CertificateSANs: []string{"*.corp.test", "corp.test"},
		HTTPStatusCode:  &code,
		HTTPHeaders:     "Content-Type: text/html\r\nServer: nginx/1.26.0",
		HTTPBody:        "<html><title>Error</title><body>Whitelabel Error Page</body></html>",
	}
	got := set.Match(webSub)
	want := []string{"Nginx", "Spring-Behind-Nginx", "Corp-TLS"}
	if !slices.Equal(got, want) {
		t.Fatalf("web match = %v, want %v", got, want)
	}
	if webSub.HTTPTitle != "Error" {
		t.Fatalf("HTTPTitle = %q, want Error", webSub.HTTPTitle)
	}
}

func TestEvalCoversHashesCIDRAndTime(t *testing.T) {
	icon := IconMMH3([]byte("favicon-bytes"))
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	sub := &Subject{
		IP:         "10.20.30.40",
		Port:       8080,
		Transport:  "tcp",
		RawBanner:  "OpenSSH_9.6",
		HTTPBody:   "hello",
		IconHash:   &icon,
		Country:    "cn",
		LastSeenAt: now,
	}
	expr, err := Parse(`host.ip=10.0.0.0/8 && host.country=CN && http.icon.hash=` + stringInt(icon) + ` && http.body.hash!="00" && asset.after=2026-05-01`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !Eval(expr, sub) {
		t.Fatal("expected Eval to match subject")
	}
}

func stringInt(n int64) string {
	return (func() string {
		if n == 0 {
			return "0"
		}
		neg := n < 0
		var u uint64
		if neg {
			u = uint64(-n)
		} else {
			u = uint64(n)
		}
		var buf [24]byte
		i := len(buf)
		for u > 0 {
			i--
			buf[i] = byte('0' + u%10)
			u /= 10
		}
		if neg {
			i--
			buf[i] = '-'
		}
		return string(buf[i:])
	})()
}
