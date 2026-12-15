package rule

import (
	"net/netip"
	"testing"
	"time"
)

func TestNormalizeExclusionAutoAndExplicit(t *testing.T) {
	cases := []struct {
		kind     string
		pattern  string
		wantKind string
		wantPat  string
	}{
		{"", "10.0.1.5/8", ExclusionKindCIDR, "10.0.0.0/8"},
		{"", "192.168.1.10", ExclusionKindCIDR, "192.168.1.10/32"},
		{"", "2001:db8::1", ExclusionKindCIDR, "2001:db8::1/128"},
		{"", "10.0.0.1 - 10.0.0.50", ExclusionKindIPRange, "10.0.0.1-10.0.0.50"},
		{"", "*.GOV.CN.", ExclusionKindDomain, "*.gov.cn"},
		{"", ".edu.cn", ExclusionKindDomain, "*.edu.cn"},
		{"", "*.hospital", ExclusionKindDomain, "*.hospital"},
		{"", "https://Admin.Example.com/login", ExclusionKindDomain, "admin.example.com"},
		{ExclusionKindCIDR, "::ffff:10.1.2.3/120", ExclusionKindCIDR, "10.1.2.0/24"},
	}
	for _, tc := range cases {
		k, p, err := NormalizeExclusion(tc.kind, tc.pattern)
		if err != nil {
			t.Fatalf("NormalizeExclusion(%q, %q) err = %v", tc.kind, tc.pattern, err)
		}
		if k != tc.wantKind || p != tc.wantPat {
			t.Fatalf("NormalizeExclusion(%q, %q) = (%q, %q), want (%q, %q)", tc.kind, tc.pattern, k, p, tc.wantKind, tc.wantPat)
		}
	}

	invalid := [][2]string{
		{"", ""},
		{ExclusionKindIPRange, "10.0.0.50-10.0.0.1"},
		{ExclusionKindIPRange, "10.0.0.1-2001:db8::1"},
		{ExclusionKindDomain, "localhost"},
		{ExclusionKindDomain, "1.2.3.4"},
		{ExclusionKindCIDR, "not-a-cidr"},
	}
	for _, tc := range invalid {
		if _, _, err := NormalizeExclusion(tc[0], tc[1]); err == nil {
			t.Fatalf("NormalizeExclusion(%q, %q) expected error", tc[0], tc[1])
		}
	}
}

func TestExclusionSetMatchingAndExpiry(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	set := CompileExclusionSet([]Exclusion{
		{ID: 1, Kind: ExclusionKindDomain, Pattern: "*.gov.cn", Enabled: true, Reason: "gov"},
		{ID: 2, Kind: ExclusionKindDomain, Pattern: "exact.example.com", Enabled: true},
		{ID: 3, Kind: ExclusionKindCIDR, Pattern: "10.20.0.0/16", Enabled: true},
		{ID: 4, Kind: ExclusionKindIPRange, Pattern: "192.168.1.10-192.168.1.20", Enabled: true, ExpiresAt: &future},
		{ID: 5, Kind: ExclusionKindDomain, Pattern: "*.expired.test", Enabled: true, ExpiresAt: &past},
		{ID: 6, Kind: ExclusionKindDomain, Pattern: "*.disabled.test", Enabled: false},
	}, now)

	if set.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", set.Len())
	}

	matches := map[string]int64{
		"www.beijing.gov.cn":          1,
		"https://gov.cn:443/path":     1,
		"exact.example.com:8443":      2,
		"10.20.30.40":                 3,
		"lan:host:9/10.20.1.2":        3,
		"http://192.168.1.15:8080/a":  4,
		"example.gov.cn:8080/admin":   1,
		"www.beijing.gov.cn/admin":    1,
		"office/10.20.1.2":            3,
		"vpc:aliyun:1:cn:v/10.20.1.3": 3,
	}
	for target, wantID := range matches {
		got, ok := set.Match(target, ExclusionActionAll)
		if !ok || got.ID != wantID {
			t.Fatalf("Match(%q) = (%+v, %v), want id=%d", target, got, ok, wantID)
		}
	}

	nonMatches := []string{
		"sub.exact.example.com",
		"mygov.cn",
		"10.21.0.1",
		"192.168.1.21",
		"a.expired.test",
		"a.disabled.test",
	}
	for _, target := range nonMatches {
		if got, ok := set.Match(target, ExclusionActionAll); ok {
			t.Fatalf("Match(%q) unexpectedly matched %+v", target, got)
		}
	}

	if _, ok := set.MatchIP(netip.MustParseAddr("::ffff:10.20.5.6"), ExclusionActionAll); !ok {
		t.Fatalf("expected IPv4-mapped IPv6 address to match IPv4 CIDR")
	}
}

// TestExclusionSetMatchesByAction: 规则只挡自己的动作, 挡全部的规则挡一切动作; 空的动作是任何规则 (命中测试).
func TestExclusionSetMatchesByAction(t *testing.T) {
	set := CompileExclusionSet([]Exclusion{
		{ID: 1, Kind: ExclusionKindDomain, Pattern: "*.aliyuncs.com", Action: ExclusionActionSurvey, Enabled: true},
		{ID: 2, Kind: ExclusionKindDomain, Pattern: "vault.example.com", Action: ExclusionActionProbe, Enabled: true},
		{ID: 3, Kind: ExclusionKindCIDR, Pattern: "10.0.0.0/8", Action: ExclusionActionAll, Enabled: true},
		{ID: 4, Kind: ExclusionKindIPRange, Pattern: "192.0.2.1-192.0.2.9", Action: ExclusionActionSurvey, Enabled: true},
	}, time.Now())
	cases := []struct {
		target, action string
		want           int64
	}{
		{"bucket.oss-cn-hangzhou.aliyuncs.com", ExclusionActionSurvey, 1},
		{"bucket.oss-cn-hangzhou.aliyuncs.com", ExclusionActionProbe, 0},
		{"bucket.oss-cn-hangzhou.aliyuncs.com", ExclusionActionAll, 0},
		{"vault.example.com", ExclusionActionProbe, 2},
		{"vault.example.com", ExclusionActionSurvey, 0},
		{"10.1.2.3", ExclusionActionSurvey, 3},
		{"10.1.2.3", ExclusionActionProbe, 3},
		{"10.1.2.3", ExclusionActionAll, 3},
		{"192.0.2.5", ExclusionActionSurvey, 4},
		{"192.0.2.5", ExclusionActionAll, 0},
	}
	for _, c := range cases {
		got, ok := set.Match(c.target, c.action)
		if (c.want == 0) == ok || (ok && got.ID != c.want) {
			t.Errorf("Match(%q, %q) = (%d, %v), want %d", c.target, c.action, got.ID, ok, c.want)
		}
	}
	for raw, want := range map[string]string{"": ExclusionActionAll, " Survey ": ExclusionActionSurvey, "probe": ExclusionActionProbe} {
		if got, err := NormalizeExclusionAction(raw); err != nil || got != want {
			t.Errorf("NormalizeExclusionAction(%q) = (%q, %v), want %q", raw, got, err, want)
		}
	}
	if _, err := NormalizeExclusionAction("browser"); err == nil {
		t.Error("NormalizeExclusionAction(browser) should fail")
	}
}

func TestExtractExclusionHostPrefersPlaneAddress(t *testing.T) {
	for target, want := range map[string]string{
		"private:123/10.0.0.5":      "10.0.0.5",
		"local:host:1/192.168.1.2":  "192.168.1.2",
		"example.gov.cn:8080/admin": "example.gov.cn",
		"https://a.example/x":       "a.example",
	} {
		if got := ExtractExclusionHost(target); got != want {
			t.Fatalf("ExtractExclusionHost(%q) = %q, want %q", target, got, want)
		}
	}
}
