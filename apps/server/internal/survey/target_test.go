package survey

import "testing"

func TestParseTarget(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want Target
	}{
		{"192.0.2.10", Target{Host: "192.0.2.10", IsIP: true}},
		{"https://App.Example.com:8443/login", Target{Host: "app.example.com", Port: 8443}},
		{"https://app.example.com/login", Target{Host: "app.example.com"}},
		{"example.com:8080", Target{Host: "example.com", Port: 8080}},
		{"[2001:db8::1]:443", Target{Host: "2001:db8::1", IsIP: true, Port: 443}},
		{"2001:db8::1", Target{Host: "2001:db8::1", IsIP: true}},
		{"::ffff:192.0.2.1", Target{Host: "192.0.2.1", IsIP: true}},
		{"192.0.2.7/32", Target{Host: "192.0.2.7", IsIP: true}},
	} {
		got, err := ParseTarget(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ParseTarget(%q) = %+v, %v; want %+v", tc.raw, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "192.0.2.0/24", "999.1.1.1", "exa mple.com", "https://example.com:0/"} {
		if _, err := ParseTarget(bad); err == nil {
			t.Errorf("ParseTarget(%q) accepted, want an error", bad)
		}
	}
}
