package asset

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestFingerprintDraftValidation: 草稿校验报出宽泛规则, 组织限定的子句与疑似密钥的告警; 干净的草稿没有告警并带实库命中预览.
func TestFingerprintDraftValidation(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	st := newStore(db)
	name := fmt.Sprintf("DemoApp fp%d", time.Now().UnixNano())

	warnVal, err := st.ValidateFingerprintDraft(ctx, FingerprintDraft{
		Name:        name,
		Category:    "app",
		RuleDSL:     `host.ip="10.0.0.1" && host.port=8080`,
		Description: "contains AKIA1234567890ABCDEF",
	}, false)
	if err != nil {
		t.Fatalf("ValidateFingerprintDraft warnings: %v", err)
	}
	if warnVal.MatchedAssets != nil || len(warnVal.SampleAssets) != 0 {
		t.Fatalf("expected no asset samples when includeSamples=false, got matched=%v samples=%d", warnVal.MatchedAssets, len(warnVal.SampleAssets))
	}
	codes := map[string]bool{}
	for _, w := range warnVal.Warnings {
		codes[w.Code] = true
	}
	for _, want := range []string{"org_scoped_clause", "broad_rule", "possible_secret"} {
		if !codes[want] {
			t.Errorf("expected warning %q, got %+v", want, warnVal.Warnings)
		}
	}

	val, err := st.ValidateFingerprintDraft(ctx, FingerprintDraft{
		Name:        name,
		Category:    "app",
		RuleDSL:     `http.header="X-Demo-App" && http.body.title="DemoApp Console"`,
		Description: "Matches DemoApp header and console title",
	}, true)
	if err != nil {
		t.Fatalf("ValidateFingerprintDraft clean: %v", err)
	}
	if !val.Valid || len(val.Warnings) != 0 || val.Existing != nil || val.MatchedAssets == nil {
		t.Fatalf("unexpected clean validation: %+v", val)
	}
}
