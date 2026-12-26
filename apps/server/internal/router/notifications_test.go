package router

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/notification"
)

const botToken = "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456"

func channelForm(name string, change map[string]any) map[string]any {
	form := map[string]any{"name": name, "kind": "telegram", "settings": map[string]string{"chat_id": "-1001234567890"}, "secret": botToken,
		"locale": "zh-CN", "enabled": true, "events": notification.Events, "min_severity": "low"}
	for k, v := range change {
		form[k] = v
	}
	return form
}

// 渠道为全局配置：增删改查不带组织，凭据加密落库且从不返回。
func TestNotificationChannelsAreGlobalAndKeepTheirCredential(t *testing.T) {
	e := newE2E(t)
	const path = "/api/v1/notification-channels"
	var c notification.Channel
	code, raw := e.doRaw(t, "POST", path, channelForm("Security team", nil), &c)
	if code != http.StatusCreated || strings.Contains(raw, botToken) || strings.Contains(raw, "secret") {
		t.Fatalf("create answers %d without the credential, got %s", code, raw)
	}
	stored := func() (sealed string) {
		t.Helper()
		if err := e.db.QueryRow(`SELECT secret FROM notification_channels WHERE id = $1`, c.ID).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	sealed := stored()
	if sealed == "" || strings.Contains(sealed, botToken) {
		t.Fatalf("the credential is stored sealed, got %q", sealed)
	}

	one := fmt.Sprintf("%s/%d", path, c.ID)
	if code := e.do(t, "PUT", one, channelForm("On call", map[string]any{"secret": "", "min_severity": "high"}), &c); code != http.StatusOK || c.Name != "On call" || c.MinSeverity != "high" {
		t.Fatalf("update = %d %+v", code, c)
	}
	if stored() != sealed {
		t.Fatal("a blank credential keeps the stored one")
	}
	for name, change := range map[string]map[string]any{
		"notification.nameInvalid":           {"name": " "},
		"notification.kindInvalid":           {"kind": "pager"},
		"notification.telegram.chatInvalid":  {"settings": map[string]string{"chat_id": "nowhere at all"}},
		"notification.telegram.tokenInvalid": {"secret": "hunter2"},
	} {
		if code, raw := e.doRaw(t, "PUT", one, channelForm("On call", change), nil); code != http.StatusBadRequest || !strings.Contains(raw, name) {
			t.Errorf("%s: got %d %s", name, code, raw)
		}
	}
	// 测试消息先过同一套校验，不合格的表单不外发
	if code, raw := e.doRaw(t, "POST", path+"/test", channelForm("On call", map[string]any{"id": c.ID, "settings": map[string]string{}}), nil); code != http.StatusBadRequest {
		t.Errorf("an incomplete form is not sent: got %d %s", code, raw)
	}

	var page struct {
		Items []notification.Channel `json:"items"`
	}
	code, raw = e.doRaw(t, "GET", path, nil, &page)
	if code != http.StatusOK || len(page.Items) != 1 || strings.Contains(raw, sealed) {
		t.Fatalf("list = %d %s", code, raw)
	}
	if code := e.do(t, "DELETE", one, nil, nil); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}
	if code := e.do(t, "DELETE", one, nil, nil); code != http.StatusNotFound {
		t.Fatalf("a second delete = %d", code)
	}
}

// 漏洞的确认与其后的状态变化经流水反应排入各渠道，草稿不通知，等级与事由按渠道的接收范围筛选。
func TestFindingsReachTheChannelsThatWantThem(t *testing.T) {
	e := newE2E(t)
	for name, change := range map[string]map[string]any{
		"all":      nil,
		"critical": {"min_severity": "critical"},
		"goals":    {"events": []string{notification.EventGoalMet}},
	} {
		if code := e.do(t, "POST", "/api/v1/notification-channels", channelForm(name, change), nil); code != http.StatusCreated {
			t.Fatalf("create %s = %d", name, code)
		}
	}
	org := e.org(t, "Notices")
	var f finding.Finding
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{"organization_id": org.ID, "title": "Anonymous bucket", "severity": "high", "category": "broken-access-control", "status": "draft"}, &f); code != http.StatusCreated {
		t.Fatalf("create finding = %d", code)
	}
	e.settle(t)
	queued := func() (out []string) {
		t.Helper()
		rows, err := e.db.Query(`SELECT c.name || ' ' || d.event_key || ' ' || d.title FROM notification_deliveries d JOIN notification_channels c ON c.id = d.channel_id ORDER BY d.id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := queued(); len(got) != 0 {
		t.Fatalf("a draft reaches nobody, got %q", got)
	}

	patch := func(body map[string]any) {
		t.Helper()
		if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/findings/%d", f.ID), body, nil); code != http.StatusOK {
			t.Fatalf("update finding %v = %d %s", body, code, raw)
		}
		e.settle(t)
	}
	patch(map[string]any{"status": "confirmed"})
	got := queued()
	if len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("all finding:%d:confirmed ", f.ID)) || !strings.Contains(got[0], "Anonymous bucket") {
		t.Fatalf("a confirmed high finding reaches the channel for every severity alone, got %q", got)
	}
	patch(map[string]any{"severity": "critical"})
	got = queued()
	if len(got) != 2 || !strings.HasPrefix(got[1], fmt.Sprintf("critical finding:%d:confirmed ", f.ID)) {
		t.Fatalf("a finding raised to critical reaches the channel it now concerns, once each, got %q", got)
	}
	patch(map[string]any{"status": "fixed"})
	got = queued()[2:]
	if len(got) != 2 || slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "goals ") }) {
		t.Fatalf("a fix reaches the two channels that follow findings, got %q", got)
	}

	// 控制台登记的漏洞直接就是已确认，登记时即通知
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{"organization_id": org.ID, "title": "Open relay", "severity": "low"}, &f); code != http.StatusCreated {
		t.Fatalf("create finding = %d", code)
	}
	e.settle(t)
	if got = queued()[4:]; len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("all finding:%d:confirmed ", f.ID)) {
		t.Fatalf("a finding recorded as confirmed is told once, got %q", got)
	}
}
