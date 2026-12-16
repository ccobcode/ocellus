package store

import (
	"context"
	"testing"
)

// 缺省 models 的供应商 (新增与更新) 落库为空数组而不是 JSON null, 读回来是空列表.
func TestSaveProviderWithoutModelsStoresAnEmptyArray(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	stored := func(id int64) string {
		t.Helper()
		var raw string
		if err := st.db.QueryRowContext(ctx, `SELECT models::text FROM agent_providers WHERE id = $1`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	p, err := st.SaveProvider(ctx, &LLMProvider{Name: "bare", Kind: "openai"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Models == nil || len(p.Models) != 0 || stored(p.ID) != "[]" {
		t.Fatalf("新增: 读回 %#v, 落库 %q", p.Models, stored(p.ID))
	}
	p.Models = []LLMModel{{ID: "m1"}}
	if p, err = st.SaveProvider(ctx, p, false); err != nil || len(p.Models) != 1 {
		t.Fatalf("先给一个模型: %v", err)
	}
	p.Models = nil
	if p, err = st.SaveProvider(ctx, p, false); err != nil {
		t.Fatal(err)
	}
	if p.Models == nil || len(p.Models) != 0 || stored(p.ID) != "[]" {
		t.Fatalf("更新: 读回 %#v, 落库 %q", p.Models, stored(p.ID))
	}
}
