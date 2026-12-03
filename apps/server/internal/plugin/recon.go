package plugin

import (
	_ "embed"
	"encoding/json"

	rt "github.com/ccobcode/ocellus/runtime"
)

//go:embed recon.md
var reconPrompt string

// reconRole 定义侦察表单 Role ocellus:recon; item 复用 ocellus__host_register 的 survey.RegisterItem schema.
func reconRole(r *rt.Registrar, item json.RawMessage) rt.Role {
	return rt.Role{
		Name:        "recon",
		DisplayName: "Recon",
		Description: "Collects the organization's domains, IPs and origin relations from public sources into a host registration form that the user reviews.",
		Prompt:      reconPrompt,
		Tools:       []string{"WebFetch", "Bash", r.ToolName("organization_get"), r.ToolName("host_list"), r.ToolName("host_get")},
		Form:        &rt.Form{Item: item, Key: "target", Alone: true},
	}
}
