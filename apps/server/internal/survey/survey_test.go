package survey

import "testing"

// host.surveyed 随流水报给图谱的一句话是英文 (提示词, 事件与工具结果保持英文).
func TestSurveyTextIsEnglish(t *testing.T) {
	ips, cdn := 3, 1
	for name, c := range map[string]struct {
		s    Survey
		want string
	}{
		"ip":     {Survey{Host: "203.0.113.7", Status: StatusSucceeded, Summary: Summary{Assets: 5}}, "Survey of host 203.0.113.7 finished: assets found: 5."},
		"domain": {Survey{Host: "example.com", Status: StatusSucceeded, Summary: Summary{Assets: 2, IPs: &ips, CDNIPs: &cdn}}, "Survey of host example.com finished: IPs resolved: 3 (on a CDN, not scanned: 1); assets found: 2."},
		"failed": {Survey{Host: "example.com", Status: StatusFailed, Error: "resolve: no such host.", Summary: Summary{Assets: 0}}, "Survey of host example.com failed: resolve: no such host. Assets found so far: 0."},
	} {
		if got := c.s.Text(); got != c.want {
			t.Errorf("%s: Text() = %q, want %q", name, got, c.want)
		}
	}
}
