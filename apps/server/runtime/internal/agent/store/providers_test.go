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

// 旧版缺省 models 时存成 JSON null 的行 (升级时没有再改写过的) 读出来也是空列表, 不是 null.
func TestAProviderRowWithNullModelsReadsAsAnEmptyList(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	var id int64
	if err := st.db.QueryRowContext(ctx, `INSERT INTO agent_providers (name, kind, models) VALUES ('old', 'openai', 'null') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	p, err := st.Provider(ctx, id)
	if err != nil || p.Models == nil || len(p.Models) != 0 {
		t.Fatalf("读回的 models: %#v, %v", p.Models, err)
	}
	if all, err := st.Providers(ctx); err != nil || len(all) != 1 || all[0].Models == nil {
		t.Fatalf("列表里也是: %+v, %v", all, err)
	}
}
