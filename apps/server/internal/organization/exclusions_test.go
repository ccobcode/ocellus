package organization

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

// TestCachedExclusionSetDropsExpiredRule: 缓存的匹配器在规则到期后重编, 到期的规则不再命中.
func TestCachedExclusionSetDropsExpiredRule(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, nil)
	org, err := svc.Create(ctx, admin, fmt.Sprintf("ExclExpiry-%d", time.Now().UnixNano()), "")
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	defer func() { _ = svc.Delete(context.Background(), admin, org.ID) }()

	exp := time.Now().Add(time.Second)
	if _, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "203.0.113.0/24", ExpiresAt: &exp}); err != nil {
		t.Fatalf("CreateExclusion: %v", err)
	}
	if m, err := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "203.0.113.5"); err != nil || m == nil {
		t.Fatalf("MatchExclusion before expiry = %+v, %v; want a match", m, err)
	}
	time.Sleep(time.Until(exp) + 50*time.Millisecond)
	if m, err := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "203.0.113.5"); err != nil || m != nil {
		t.Fatalf("MatchExclusion after expiry = %+v, %v; want no match", m, err)
	}
}

// TestExcludedErrorIsTheOneRefusal: 命中排除规则的拒绝在每个闸门都是同一个键, 插值点名目标与规则, 403.
func TestExcludedErrorIsTheOneRefusal(t *testing.T) {
	err := Excluded("203.0.113.5", rule.Exclusion{Kind: "cidr", Pattern: "203.0.113.0/24", Reason: "out of scope"})
	var refused ExcludedError
	if !errors.As(fmt.Errorf("open: %w", err), &refused) {
		t.Fatalf("Excluded() = %T, want ExcludedError through wrapping", err)
	}
	key, args := refused.ErrorKey()
	want := map[string]any{"target": "203.0.113.5", "kind": "cidr", "pattern": "203.0.113.0/24", "reason": "out of scope"}
	if key != "exclusion.matched" || !maps.Equal(args, want) || refused.HTTPStatus() != http.StatusForbidden {
		t.Fatalf("refusal = %q %v %d, want exclusion.matched %v 403", key, args, refused.HTTPStatus(), want)
	}
	if msg := err.Error(); msg != "203.0.113.5 is excluded by the cidr rule 203.0.113.0/24 (out of scope)" {
		t.Fatalf("message = %q", msg)
	}
}

// TestExclusionActionGatesOnlyItsAction: 规则挡的动作随新建, 补丁与导入落库, 克隆带着它; 匹配只算挡这个动作的规则, 不认得的动作是 400.
func TestExclusionActionGatesOnlyItsAction(t *testing.T) {
	svc, _, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclusionAction"), "")
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "*.aliyuncs.com", Action: "survey"})
	if err != nil || e.Action != rule.ExclusionActionSurvey {
		t.Fatalf("create a survey-only rule = %+v, %v", e, err)
	}
	target := "bucket.oss-cn-hangzhou.aliyuncs.com"
	for action, want := range map[string]bool{rule.ExclusionActionSurvey: true, rule.ExclusionActionProbe: false, rule.ExclusionActionAll: false} {
		if m, err := svc.MatchExclusion(ctx, org.ID, action, target); err != nil || (m != nil) != want {
			t.Fatalf("match %s for %s = %+v, %v; want a match %v", target, action, m, err, want)
		}
	}
	if res, err := svc.TestExclusion(ctx, org.ID, target); err != nil || !res.Excluded || res.Match.Action != rule.ExclusionActionSurvey {
		t.Fatalf("test %s = %+v, %v", target, res, err)
	}
	probe := rule.ExclusionActionProbe
	if e, err = svc.UpdateExclusion(ctx, admin, e.ID, ExclusionPatch{Action: &probe}); err != nil || e.Action != probe {
		t.Fatalf("patch the action = %+v, %v", e, err)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionSurvey, target); m != nil {
		t.Fatal("the patched rule still stops surveys")
	}
	bad := "browser"
	if _, err := svc.UpdateExclusion(ctx, admin, e.ID, ExclusionPatch{Action: &bad}); !errors.As(err, new(InvalidError)) {
		t.Fatalf("patch an unknown action = %v", err)
	}
	items, err := svc.ImportExclusions(ctx, admin, ExclusionImport{OrganizationID: org.ID, Lines: "198.51.100.0/24\n", Action: "survey"})
	if err != nil || len(items) != 1 || items[0].Exclusion == nil || items[0].Exclusion.Action != rule.ExclusionActionSurvey {
		t.Fatalf("import with an action = %+v, %v", items, err)
	}

	if _, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{Pattern: "probe-only-" + uniqueName("x") + ".example", Action: "probe"}); err != nil {
		t.Fatal(err)
	}
	clone, err := svc.Create(ctx, admin, uniqueName("ExclusionActionClone"), "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListExclusions(ctx, ExclusionFilter{OrganizationID: clone.ID, Action: rule.ExclusionActionProbe, Limit: 200})
	if err != nil || page.Total < 1 {
		t.Fatalf("cloned probe-only rules = %+v, %v; want the global one copied with its action", page, err)
	}
	for _, x := range page.Items {
		if x.Action != rule.ExclusionActionProbe {
			t.Fatalf("filtered by action probe, got %+v", x)
		}
	}
}

// TestBuiltInInfrastructureExclusionsStopSurveysOnly: 内置的公共设施规则 (全局模板, 新建组织克隆一份) 都已规整, 只挡测绘: 云厂商
// 的端点, 国内外厂商的遥测网关与公共 DNS 不测绘, 对它们的探针与登记照常.
func TestBuiltInInfrastructureExclusionsStopSurveysOnly(t *testing.T) {
	svc, _, _ := newService(t, nil)
	ctx := context.Background()
	var all []Exclusion
	for {
		page, err := svc.ListExclusions(ctx, ExclusionFilter{OrganizationID: 0, Category: rule.ExclusionCategoryInfrastructure, Limit: 200, Offset: len(all)})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Items...)
		if len(page.Items) == 0 || len(all) >= page.Total {
			break
		}
	}
	if len(all) < 240 {
		t.Fatalf("built-in infrastructure rules = %d", len(all))
	}
	for _, e := range all {
		kind, pattern, err := rule.NormalizeExclusion(e.Kind, e.Pattern)
		if err != nil || kind != e.Kind || pattern != e.Pattern || e.Action != rule.ExclusionActionSurvey || !e.Enabled || e.Reason == "" {
			t.Errorf("built-in rule %s %s (%s) is not a normalized, enabled survey-only rule with a reason: %s %s, %v", e.Kind, e.Pattern, e.Action, kind, pattern, err)
		}
	}
	org, err := svc.Create(ctx, admin, uniqueName("InfraExclusions"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"bucket.oss-cn-hangzhou.aliyuncs.com", "my-bucket.s3.us-east-1.amazonaws.com", "sni.cloudflaressl.com", "8.8.8.8", "2606:4700:4700::1111",
		"region1.google-analytics.com", "v10.events.data.microsoft.com", "o4501.ingest.us.sentry.io", "hm.baidu.com",
		"otheve.beacon.qq.com", "ulogs.umeng.com", "2620:fe::fe",
	} {
		if m, err := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionSurvey, target); err != nil || m == nil || m.Category != rule.ExclusionCategoryInfrastructure {
			t.Errorf("survey of %s in a new organization = %+v, %v; want stopped by a built-in rule", target, m, err)
		}
		for _, action := range []string{rule.ExclusionActionProbe, rule.ExclusionActionAll} {
			if m, err := svc.MatchExclusion(ctx, org.ID, action, target); err != nil || m != nil {
				t.Errorf("%s of %s = %+v, %v; want allowed", action, target, m, err)
			}
		}
	}
}
