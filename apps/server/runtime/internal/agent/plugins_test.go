package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// 装配进模块的 Plugin (经 Deps.Source; 门面 runtime 给的是插件宿主的来源): 它声明的 Automator 出现在工作空间的团队列表里,
// 唤醒时规则在团队所在的工作空间里起会话.

// acmePlugin 声明一个 Automator: 唤醒时规则按团队所在的工作空间给新会话起标题.
type acmePlugin struct{}

func (acmePlugin) ID() string { return "acme" }

func (p acmePlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "worker", Description: "客户的 assignee", Prompt: "w"})
	r.AddAutomator(automator.Automator{ID: "review", Name: "客户审查", Description: "打开后审查客户工作空间", Roles: []string{r.RoleName("worker")},
		Rules: []automator.Rule{{
			Name: "begin", On: automator.OnWake(),
			Do: func(ctx context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
				return []automator.Action{{Type: automator.ActionStartSession, Label: "review", Role: r.RoleName("worker"), Title: fmt.Sprintf("审查 #%d", s.Team().WorkspaceID), Input: "开始"}}, nil
			},
		}}})
	return nil
}

// 团队与 Automator 接在模块上: GET /automators 列出插件 Automator; GET /teams 返回全局团队目录;
// GET /workspaces/7/teams 自动返回工作空间可用团队; 唤醒后会话列表与详情里带着 automator_id, team_id, label; 不存在的工作空间 404.
func TestARegisteredPluginsAutomatorIsSwitchedOnThroughTheAPI(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(ctx, Deps{
		DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{acmePlugin{}}, nil),
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) { return WorkspaceInfo{Exists: id == 7}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	req := moduleRequester(t, m)

	type catalogItem struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Plugin      string   `json:"plugin"`
		Roles       []string `json:"roles"`
	}
	code, data := req("GET", "/automators", nil)
	var listed []catalogItem
	_ = json.Unmarshal(data, &listed)
	var found *catalogItem
	for i := range listed {
		if listed[i].ID == "acme:review" {
			found = &listed[i]
		}
	}
	if code != http.StatusOK || found == nil || found.Name != "客户审查" || found.Description != "打开后审查客户工作空间" ||
		found.Plugin != "acme" || len(found.Roles) != 1 || found.Roles[0] != "acme:worker" {
		t.Fatalf("插件声明的 Automator 出现在目录列表里: %d %s", code, data)
	}
	if _, ok := m.Catalog.Role("acme:worker"); !ok {
		t.Error("插件声明的 Role 也在目录里")
	}

	if code, data := req("GET", "/teams", nil); code != http.StatusOK || !strings.Contains(string(data), `"key":"acme:review"`) {
		t.Fatalf("global team catalog: %d %s", code, data)
	}

	type teamItem struct {
		ID          int64  `json:"id"`
		Key         string `json:"key"`
		AutomatorID string `json:"automator_id"`
		Name        string `json:"name"`
		Available   bool   `json:"available"`
	}
	code, data = req("GET", "/workspaces/7/teams", nil)
	var wsTeams []teamItem
	_ = json.Unmarshal(data, &wsTeams)
	var acmeTeam *teamItem
	for i := range wsTeams {
		if wsTeams[i].AutomatorID == "acme:review" {
			acmeTeam = &wsTeams[i]
		}
	}
	if code != http.StatusOK || len(wsTeams) != 1 || acmeTeam == nil || acmeTeam.ID == 0 || !acmeTeam.Available || acmeTeam.Key != "acme:review" {
		t.Fatalf("workspace teams: %d %s", code, data)
	}
	if code, data := req("GET", "/workspaces/8/teams", nil); code != http.StatusNotFound {
		t.Errorf("GET 不存在的工作空间团队: %d %s", code, data)
	}

	if err := m.Engine.Wake(ctx, acmeTeam.AutomatorID, 7, acmeTeam.ID); err != nil {
		t.Fatal(err)
	}
	type sessionItem struct {
		ID          int64   `json:"id"`
		Title       string  `json:"title"`
		AutomatorID *string `json:"automator_id"`
		TeamID      *int64  `json:"team_id"`
		Label       *string `json:"label"`
	}
	var created sessionItem
	waitUntil(t, "团队唤醒后规则建了会话, 列表里带着团队归属", func() bool {
		_, data := req("GET", "/sessions?workspace_id=7&top_level=true", nil)
		var page struct {
			Items []sessionItem `json:"items"`
		}
		_ = json.Unmarshal(data, &page)
		for _, s := range page.Items {
			if s.AutomatorID != nil {
				created = s
				return true
			}
		}
		return false
	})
	if *created.AutomatorID != "acme:review" || created.TeamID == nil || *created.TeamID != acmeTeam.ID || *created.Label != "review" || created.Title != "审查 #7" {
		t.Fatalf("规则建了会话并带着团队归属: %+v", created)
	}
	code, data = req("GET", "/sessions/"+itoa(created.ID), nil)
	var detail sessionItem
	_ = json.Unmarshal(data, &detail)
	if code != http.StatusOK || detail.AutomatorID == nil || *detail.AutomatorID != "acme:review" || *detail.Label != "review" {
		t.Fatalf("会话详情带着团队归属: %d %s", code, data)
	}
}

// everyWorkspace 是测试用的 LookupWorkspace: 每个工作空间都在, 都不是系统工作空间.
func everyWorkspace(context.Context, int64) (WorkspaceInfo, error) {
	return WorkspaceInfo{Exists: true}, nil
}

// 插件编辑团队模板之后报告清单变了 (manifest_changed: true): 回答控制台之前, 插件宿主向同一个子进程重读清单并原地重装配模块,
// 新的 Role 与 Automator 名单当场生效; 删掉也一样. 新清单装配不了时现状不动, 回答照常, 另带 refresh_error.
func TestATeamTemplateChangeReassemblesThePlugin(t *testing.T) {
	db := openTestDB(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"kit","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
let extra = [];
for await (const line of rl) {
  const r = JSON.parse(line);
  const p = r.params || {};
  if (r.method === 'plugin.manifest') reply(r.id, {agent:{
    roles:[{name:'worker',prompt:'w'}, ...extra.map((name) => ({name, prompt:'x', tools: name === 'bad' ? ['Nope'] : []}))],
    automators:[{id:'flow',roles:['kit:worker', ...extra.map((name) => 'kit:'+name)],team:true,rules:[{name:'on',on:{wake:true}}]}]}});
  else if (r.method === 'team.template.save') { extra.push(p.template.id); reply(r.id, {template:p.template, manifest_changed:true}); }
  else if (r.method === 'team.template.delete') { extra = extra.filter((name) => name !== p.template); reply(r.id, {deleted:p.template, manifest_changed:true}); }
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	host := plugin.NewManager(plugin.ManagerConfig{Mounted: []string{dir}})
	host.LoadAll(ctx)
	m, err := New(ctx, Deps{DB: db, Config: cfg, Source: host.Source(), Developer: true, LookupWorkspace: everyWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close(context.Background())
	host.Attach(m)
	req := moduleRequester(t, m)
	roles := func() string {
		for _, a := range m.Engine.Automators() {
			if a.ID == "kit:flow" {
				return strings.Join(a.Roles, ",")
			}
		}
		return ""
	}

	code, data := req("POST", "/automators/kit:flow/templates", map[string]string{"id": "x"})
	if code != http.StatusCreated || string(data) != `{"template":{"id":"x"},"manifest_changed":true}` {
		t.Fatalf("存模板: %d %s", code, data)
	}
	if _, found := m.Catalog.Role("kit:x"); !found || roles() != "kit:worker,kit:x" {
		t.Fatalf("回答之前新的名单已生效: %q", roles())
	}
	if code, data := req("DELETE", "/automators/kit:flow/templates/x", nil); code != http.StatusOK || !strings.Contains(string(data), `"deleted":"x"`) {
		t.Fatalf("删模板: %d %s", code, data)
	}
	if _, found := m.Catalog.Role("kit:x"); found || roles() != "kit:worker" {
		t.Fatalf("删掉之后名单里没有它: %q", roles())
	}

	code, data = req("POST", "/automators/kit:flow/templates", map[string]string{"id": "bad"})
	if code != http.StatusCreated || !strings.Contains(string(data), `"manifest_changed":true`) || !strings.Contains(string(data), `"refresh_error":`) ||
		!strings.Contains(string(data), "Nope") {
		t.Fatalf("新清单装配不了时回答照常, 另带 refresh_error: %d %s", code, data)
	}
	if _, found := m.Catalog.Role("kit:bad"); found || roles() != "kit:worker" {
		t.Fatalf("装配不了时现状不动: %q", roles())
	}
	if _, found := m.Catalog.Role("kit:worker"); !found {
		t.Fatal("插件原来的 Role 还在")
	}
}

type invalidReloadPlugin struct{}

func (invalidReloadPlugin) ID() string { return "badreload" }
func (invalidReloadPlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "new", Prompt: "new"})
	r.AddTool("new", tool.Def{Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("new") }})
	r.AddAutomator(automator.Automator{ID: "new", Hooks: []hook.Hook{{Event: hook.Event("invalid"),
		Handle: func(context.Context, hook.Input) (hook.Output, error) { return hook.Output{}, nil },
	}}})
	return nil
}

func TestRejectedReassemblyPreservesCatalogAndPlugins(t *testing.T) {
	m, err := New(context.Background(), Deps{DB: openTestDB(t), Config: &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}, Source: plugin.NewSource([]plugin.Plugin{acmePlugin{}}, nil), LookupWorkspace: everyWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	if err := m.Reassemble(context.Background(), plugin.NewSource([]plugin.Plugin{invalidReloadPlugin{}}, nil)); err == nil {
		t.Fatal("invalid hooks accepted")
	}
	if _, ok := m.Catalog.Role("acme:worker"); !ok {
		t.Fatal("old role removed after rejection")
	}
	if _, ok := m.Catalog.Role("badreload:new"); ok {
		t.Fatal("rejected role leaked into catalog")
	}
	if got := m.Engine.Automators(); len(got) != 1 || got[0].ID != "acme:review" {
		t.Fatalf("active automators changed: %+v", got)
	}
}

func TestCommittedReassemblyRetriesRetirement(t *testing.T) {
	db := openTestDB(t)
	absentContainers(t, db)
	m, err := New(context.Background(), Deps{DB: db, Config: &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}, Source: plugin.NewSource([]plugin.Plugin{acmePlugin{}}, nil), LookupWorkspace: everyWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	s := &session.Session{WorkspaceID: 7, Role: "acme:worker", Status: session.Stopped}
	if err := m.Store.CreateSession(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 配置校验不访问库; 发布后的退役查询会失败.
	if err := m.Reassemble(ctx, plugin.NewSource(nil, nil)); err != nil {
		t.Fatalf("committed configuration reported as rejected: %v", err)
	}
	if got := m.Engine.Automators(); len(got) != 0 {
		t.Fatalf("new plugin set not committed: %+v", got)
	}
	waitUntil(t, "已生效的卸载自动补完会话退役", func() bool {
		got, err := m.Store.Session(context.Background(), s.ID)
		return err == nil && got.ReadOnlyReason != ""
	})
}
