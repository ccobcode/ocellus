package survey

import (
	"testing"

	"github.com/ccobcode/ocellus/internal/journal"
)

// Settings 的派生门控是纯函数: auto_scope 决定收不收, public 只收公网 IP 与域名, max_depth 覆盖深度上限.
func TestSettingsDerivationGate(t *testing.T) {
	cases := []struct {
		name    string
		scope   string
		isIP    bool
		addr    string
		allowed bool
	}{
		{"off blocks domains", AutoScopeOff, false, "sub.example.com", false},
		{"off blocks public ip", AutoScopeOff, true, "203.0.113.4", false},
		{"public allows domain", AutoScopePublic, false, "sub.example.com", true},
		{"public allows public ip", AutoScopePublic, true, "203.0.113.4", true},
		{"public blocks private ip", AutoScopePublic, true, "10.1.2.3", false},
		{"public blocks loopback", AutoScopePublic, true, "127.0.0.1", false},
		{"public blocks unparseable ip", AutoScopePublic, true, "not-an-ip", false},
		{"all allows private ip", AutoScopeAll, true, "192.168.1.1", true},
		{"all allows domain", AutoScopeAll, false, "intranet.corp", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Settings{AutoScope: c.scope}.AllowsDerived(c.isIP, c.addr)
			if got != c.allowed {
				t.Fatalf("AllowsDerived(%q, ip=%v, %q) = %v, want %v", c.scope, c.isIP, c.addr, got, c.allowed)
			}
		})
	}

	if cap := (Settings{}).DepthCap(); cap != MaxAutoDepth {
		t.Fatalf("zero max_depth DepthCap = %d, want engine default %d", cap, MaxAutoDepth)
	}
	if cap := (Settings{MaxDepth: 5}).DepthCap(); cap != 5 {
		t.Fatalf("custom max_depth DepthCap = %d, want 5", cap)
	}
}

func TestNormalizeSettingsInput(t *testing.T) {
	if _, err := normalizeSettingsInput(SettingsInput{AutoScope: "nope"}); err == nil {
		t.Fatal("unknown auto_scope must be rejected")
	}
	in, err := normalizeSettingsInput(SettingsInput{AutoScope: "", MaxDepth: -3})
	if err != nil {
		t.Fatalf("empty scope should default, got %v", err)
	}
	if in.AutoScope != AutoScopeAll || in.MaxDepth != 0 {
		t.Fatalf("normalized = %+v, want scope=all depth clamped to 0", in)
	}
}

// SaveSettings 保存与现值不同的配置时记一条 survey_derivation.updated, 相同时不记; ResetSettings 删掉覆盖记一条 deleted.
func TestSurveyDerivationRecordOnlyChanges(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	admin := journal.User("admin")

	// 组织默认沿用全局 (all, 深度默认).
	view, err := e.svc.GetOrganizationSettings(e.ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Inherited || view.Effective.AutoScope != AutoScopeAll {
		t.Fatalf("new org should inherit global all, got %+v", view)
	}

	// 首次写组织覆盖: 记一条 updated.
	if _, err := e.svc.SaveSettings(e.ctx, admin, org, SettingsInput{AutoScope: AutoScopePublic, MaxDepth: 3}); err != nil {
		t.Fatal(err)
	}
	if got := ops(e.entries(journal.KindSurveyDerivation, org)); len(got) != 1 || got[0] != journal.OpUpdated {
		t.Fatalf("after first save, ops = %v, want [updated]", got)
	}

	// 相同配置再写: 空操作, 不新增流水.
	if _, err := e.svc.SaveSettings(e.ctx, admin, org, SettingsInput{AutoScope: AutoScopePublic, MaxDepth: 3}); err != nil {
		t.Fatal(err)
	}
	if got := ops(e.entries(journal.KindSurveyDerivation, org)); len(got) != 1 {
		t.Fatalf("re-saving the same config must be a no-op, ops = %v", got)
	}

	// 恢复沿用全局: 删掉覆盖, 记一条 deleted.
	reset, err := e.svc.ResetSettings(e.ctx, admin, org)
	if err != nil {
		t.Fatal(err)
	}
	if !reset.Inherited {
		t.Fatalf("after reset the org should inherit again, got %+v", reset)
	}
	if got := ops(e.entries(journal.KindSurveyDerivation, org)); len(got) != 2 || got[1] != journal.OpDeleted {
		t.Fatalf("after reset, ops = %v, want [updated deleted]", got)
	}
}
