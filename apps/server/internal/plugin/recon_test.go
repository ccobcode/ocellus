package plugin

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	rt "github.com/ccobcode/ocellus/runtime"
)

// 侦察 Role 是表单 Role: 一项即批量登记的一项 (survey.RegisterItem), 以 target 标识; 工具只读.
func TestReconRoleHandsInRegisterItems(t *testing.T) {
	r := &rt.Registrar{}
	role := reconRole(r, New(Deps{}).hostRegisterTool().Schema)
	if role.Name != "recon" || role.Form == nil || role.Form.Key != "target" {
		t.Fatalf("recon is a form Role keyed by target: %+v", role.Form)
	}
	for _, name := range []string{"Write", "Edit", r.ToolName("host_register"), r.ToolName("asset_upsert")} {
		if slices.Contains(role.Tools, name) {
			t.Errorf("recon has the write tool %s", name)
		}
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(role.Form.Item, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		item  string
		valid bool
	}{
		{`{"target":"203.0.113.7","origin_of":"pay.example.com","remark":"origin: direct TLS on 443"}`, true},
		{`{"target":"www.example.com"}`, true},
		{`{"remark":"no target"}`, false},
		{`{"target":"www.example.com","source":"crt.sh"}`, false},
	} {
		var instance any
		if err := json.Unmarshal([]byte(c.item), &instance); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(instance); (err == nil) != c.valid {
			t.Errorf("%s: valid=%v, got %v", c.item, c.valid, err)
		}
	}
}
