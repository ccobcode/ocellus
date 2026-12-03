package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// 选择框的选项按输入现查: Role 按名字或显示名, Automator 按名字或 id (选中项按 ids 取), 都不区分大小写; limit 截断, 超过上限 400;
// 不带参数是全部.
func TestRolesAndAutomatorsAnswerOptionSearches(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	team := &apiTeam{}
	eng, err := automator.NewEngine(nil, nil,
		automator.Automator{ID: "tp:flow", Name: "Flow", Team: team.port()},
		automator.Automator{ID: "tp:plain", Name: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Catalog: cat, Harness: roleHarness{}, Engine: eng})

	type named struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	names := func(path string) []string {
		t.Helper()
		w := do(h, "GET", path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		var out []string
		for _, it := range data[[]named](t, w) {
			out = append(out, it.Name+it.ID)
		}
		return out
	}
	if got := names("/roles?q=WORK"); len(got) != 1 || got[0] != "p:worker" {
		t.Fatalf("Role 按名字现查: %v", got)
	}
	if got := names("/roles?limit=1"); len(got) != 1 {
		t.Fatalf("Role 的 limit: %v", got)
	}
	if got := names("/roles"); len(got) < 2 {
		t.Fatalf("不带参数是全部 Role: %v", got)
	}
	if got := names("/automators?q=pla"); len(got) != 1 || got[0] != "Plaintp:plain" {
		t.Fatalf("Automator 按名字现查: %v", got)
	}
	if got := names("/automators?q=tp:"); len(got) != 2 {
		t.Fatalf("Automator 按 id 现查: %v", got)
	}
	if got := names("/automators?ids=tp:flow"); len(got) != 1 || got[0] != "Flowtp:flow" {
		t.Fatalf("Automator 按 ids 取: %v", got)
	}
	if got := names("/automators?limit=1"); len(got) != 1 {
		t.Fatalf("Automator 的 limit: %v", got)
	}
	if got := names("/automators?team=true"); len(got) != 1 || got[0] != "Flowtp:flow" {
		t.Fatalf("team=true 只要提供团队模板的: %v", got)
	}
	if w := do(h, "GET", "/automators?team=yes", ""); w.Code != http.StatusBadRequest {
		t.Errorf("team 不合法要拒绝: %d", w.Code)
	}
	for _, path := range []string{"/roles", "/automators", "/workspaces/1/teams"} {
		if w := do(h, "GET", fmt.Sprintf("%s?limit=%d", path, maxOptions+1), ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: limit 超过上限要拒绝: %d", path, w.Code)
		}
	}
	if w := do(h, "GET", "/workspaces/1/teams?ids=x", ""); w.Code != http.StatusBadRequest {
		t.Errorf("团队的 ids 不合法要拒绝: %d", w.Code)
	}
}

// 团队按名字或键现查, 按 Automator 与 ids 筛 (都在 filterOptions 与 listWorkspaceTeams 里, 这里查 filterOptions 本身): 次序不变, 截到 limit.
func TestFilterOptionsKeepsOrderAndLimit(t *testing.T) {
	teams := []automator.TeamView{
		{ID: 1, Key: "motive:automator", Name: "Red team"},
		{ID: 2, Key: "motive:automator:blue", Name: "Blue team"},
		{ID: 3, Key: "ops", Name: "Ops"},
	}
	fields := func(t automator.TeamView) []string { return []string{t.Name, t.Key} }
	ids := func(list []automator.TeamView) []int64 {
		out := []int64{}
		for _, it := range list {
			out = append(out, it.ID)
		}
		return out
	}
	for _, c := range []struct {
		f    optionFilter
		want string
	}{
		{optionFilter{}, "[1 2 3]"},
		{optionFilter{text: "team"}, "[1 2]"},
		{optionFilter{text: "motive"}, "[1 2]"},
		{optionFilter{text: "team", limit: 1}, "[1]"},
		{optionFilter{limit: 2}, "[1 2]"},
		{optionFilter{text: "nothing"}, "[]"},
	} {
		if got := fmt.Sprint(ids(filterOptions(teams, c.f, fields))); got != c.want {
			t.Errorf("%+v: %s, want %s", c.f, got, c.want)
		}
	}
}
