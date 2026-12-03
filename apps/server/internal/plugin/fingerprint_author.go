package plugin

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
)

//go:embed fingerprint-author.md
var fingerprintAuthorPrompt string

// fingerprintAuthorRole 定义表单 Role ocellus:fingerprint-author; 同工作空间允许不同 fingerprint_key 并发编写 (Alone=false), 同键互斥由 public.fingerprint_intakes 唯一索引保证.
func fingerprintAuthorRole(r *rt.Registrar, item json.RawMessage, assets *asset.Service) rt.Role {
	return rt.Role{
		Name:        "fingerprint-author",
		DisplayName: "Fingerprint Author",
		Description: "Authors and validates a generalized Ocellus boolean DSL fingerprint rule from an approved intake and delivers an immutable snapshot via FormAdd for human review.",
		Prompt:      fingerprintAuthorPrompt,
		Tools: []string{
			"WebFetch",
			r.ToolName("fingerprint_search"),
			r.ToolName("fingerprint_validate"),
		},
		Form: &rt.Form{
			Item:  item,
			Key:   "name",
			Alone: false,
			Validate: func(ctx context.Context, raw json.RawMessage) error {
				var draft asset.FingerprintDraft
				if err := json.Unmarshal(raw, &draft); err != nil {
					return fmt.Errorf("invalid fingerprint draft: %w", err)
				}
				_, err := assets.ValidateFingerprintDraft(ctx, draft, false)
				return err
			},
		},
	}
}
