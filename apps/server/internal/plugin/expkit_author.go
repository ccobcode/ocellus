package plugin

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/expkit"
)

//go:embed expkit-author.md
var expkitAuthorPrompt string

// expkitAuthorRole 定义表单 Role ocellus:expkit-author; 同工作空间允许不同规则 ID 并发编写 (Alone=false), 同 ID 互斥由 public.expkit_intakes 唯一索引保证.
func expkitAuthorRole(r *rt.Registrar, item json.RawMessage, svc *expkit.Service) rt.Role {
	return rt.Role{
		Name:        "expkit-author",
		DisplayName: "Expkit Author",
		Description: "Authors, validates and tests a generalized Expkit v2 rule from an approved intake and delivers an immutable snapshot via FormAdd for human review.",
		Prompt:      expkitAuthorPrompt,
		Tools: []string{
			"Read",
			"Write",
			"Edit",
			"Glob",
			"Grep",
			"Bash",
			"WebFetch",
			r.ToolName("expkit_search"),
			r.ToolName("expkit_info"),
			r.ToolName("expkit_validate"),
			r.ToolName("expkit_dry_run"),
		},
		Form: &rt.Form{
			Item:  item,
			Key:   "id",
			Alone: false,
			Validate: func(ctx context.Context, raw json.RawMessage) error {
				var draft expkit.ExpkitDraft
				if err := json.Unmarshal(raw, &draft); err != nil {
					return fmt.Errorf("invalid rule draft: %w", err)
				}
				_, err := svc.ValidateDraft(ctx, draft)
				return err
			},
		},
	}
}
