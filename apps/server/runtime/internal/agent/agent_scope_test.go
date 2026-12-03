package agent

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// sessionEnv 是测试里调作用域工具用的会话上下文.
type sessionEnv struct{ session, workspace int64 }

func (e sessionEnv) SessionID() int64                                     { return e.session }
func (e sessionEnv) WorkspaceID() int64                                   { return e.workspace }
func (sessionEnv) OutputLimit() int                                       { return 30_000 }
func (sessionEnv) LastSeen(context.Context, string) (string, bool, error) { return "", false, nil }
func (sessionEnv) PublishOutput(context.Context, string)                  {}
func (e sessionEnv) Workspace() tool.Workspace                            { return nil }

var team = sessionEnv{session: 70, workspace: 7}

// knownWorkspaces 是测试用的工作空间 7, 8, 9 (同 listedWorkspaces).
func knownWorkspaces(_ context.Context, id int64) (WorkspaceInfo, error) {
	return WorkspaceInfo{Exists: id == 7 || id == 8 || id == 9, Description: workspaceDescriptions[id]}, nil
}

// workspaceDescriptions 是测试用工作空间的说明 (8 没有说明).
var workspaceDescriptions = map[int64]string{7: "Supplier due diligence.\n\n- compare the three bids", 9: "  \n"}

// agentModule 装配一个模块 (工作空间见 knownWorkspaces 与 listedWorkspaces), 另给一个和装配时一样的作用域 (直接调工具, 不经模型).
func agentModule(t *testing.T) (*Module, *agentScope) {
	t.Helper()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(context.Background(), Deps{Source: plugin.NewSource([]plugin.Plugin{acmePlugin{}}, nil), DB: openTestDB(t), Config: cfg, LookupWorkspace: knownWorkspaces, WorkspaceIDs: listedWorkspaces})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(context.Background()) })
	a := &agentScope{lookup: knownWorkspaces, figures: &overviewFigures{workspaceIDs: listedWorkspaces, engine: m.Engine, harness: m.Harness}}
	return m, a
}

// callTool 调一个作用域工具, 返回结果与是不是错误.
func callTool(t *testing.T, a *agentScope, name string, env tool.Env, in any) (string, bool) {
	t.Helper()
	for _, def := range agentTools(a) {
		if def.Name == name {
			raw, _ := json.Marshal(in)
			res := def.Call(context.Background(), env, raw)
			return res.Output, res.IsError
		}
	}
	t.Fatalf("没有工具 %s", name)
	return "", true
}

// metaToolsIn 在工作空间里放一个 Agent 会话, 读它的透视: 实际的工具与系统提示.
func metaToolsIn(t *testing.T, m *Module, ws int64) ([]string, string) {
	t.Helper()
	meta, err := m.Harness.SessionMeta(context.Background(), addSession(t, m, ws))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, spec := range meta.Tools {
		names = append(names, spec.Name)
	}
	return names, meta.SystemPrompt
}

// 只有一个 agent 角色: 目录里的 BaseRole 不变; 会话在运行时带上 TeamList 和所在工作空间的说明 (不在系统提示里, 经 workspace 上下文域交付).
// 工作空间不在时这一轮不带作用域, 别的 Role 原样.
func TestAgentGetsItsScopeAtRuntimeWithoutChangingTheRole(t *testing.T) {
	m, a := agentModule(t)
	base, _ := m.Catalog.Role(role.BaseName)
	if !slices.Equal(base.Tools, role.Base.Tools) || base.Prompt != role.Base.Prompt {
		t.Fatalf("目录里的 BaseRole 不变: %v", base.Tools)
	}
	scoped := []string{teamListTool}
	for _, c := range []struct {
		ws      int64
		want    []string
		section string // 上下文的 workspace 领域里的工作空间说明 (不在系统提示里); 没有说明时为空
	}{
		{7, []string{teamListTool}, "Supplier due diligence.\n\n- compare the three bids"},
		{8, []string{teamListTool}, ""},
		{9, []string{teamListTool}, ""},
	} {
		names, prompt := metaToolsIn(t, m, c.ws)
		var got []string
		for _, n := range names {
			if slices.Contains(scoped, n) {
				got = append(got, n)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("工作空间 %d 的 Agent 会话的作用域工具: %v, 想要 %v", c.ws, got, c.want)
		}
		if c.section != "" && strings.Contains(prompt, c.section) {
			t.Errorf("工作空间 %d 的说明不在系统提示里:\n%s", c.ws, prompt)
		}
		described, _ := agentContext(t, a, "workspace", &session.Session{ID: 1, WorkspaceID: c.ws}, base)
		if !strings.HasSuffix(described, c.section) || (c.section == "") != (described == "") {
			t.Errorf("工作空间 %d 的说明想要 %q, 实际: %q", c.ws, c.section, described)
		}
		if strings.Contains(prompt, "作用域") || strings.Contains(prompt, "<插件>__<名字>") {
			t.Errorf("提示里不写作用域 (工作空间 %d):\n%s", c.ws, prompt)
		}
	}
	gone := a.Role(context.Background(), &session.Session{ID: 1, WorkspaceID: 99}, base)
	if !slices.Equal(gone.Tools, base.Tools) || gone.Prompt != base.Prompt {
		t.Fatalf("工作空间不在时这一轮不带作用域: %v", gone.Tools)
	}
	worker := &role.Role{Name: "p:worker", Prompt: "w", Tools: []string{"Read"}}
	if got := a.Role(context.Background(), &session.Session{ID: 2, WorkspaceID: 7}, worker); !slices.Equal(got.Tools, worker.Tools) || got.Prompt != "w" {
		t.Fatalf("别的 Role 原样: %v", got.Tools)
	}
	for _, d := range a.snapshots() {
		if _, ok := d.Snapshot.Now(context.Background(), &harness.Occasion{Session: &session.Session{ID: 2, WorkspaceID: 7}, Role: worker}); ok {
			t.Fatalf("别的 Role 没有 Agent 的上下文: %s", d.Name)
		}
	}
}

// TeamList 只读会话所在的工作空间.
func TestAgentTeamListReadsItsOwnWorkspace(t *testing.T) {
	m, a := agentModule(t)
	teamOf(t, m, 7, "acme:review", "")
	out, isErr := callTool(t, a, teamListTool, team, map[string]any{})
	if isErr || !strings.Contains(out, `"acme:review"`) || !strings.Contains(out, `"workspace_id":7`) {
		t.Fatalf("TeamList in workspace 7: %v %s", isErr, out)
	}
	out, isErr = callTool(t, a, teamListTool, sessionEnv{session: 80, workspace: 8}, map[string]any{})
	if isErr || !strings.Contains(out, `"workspace_id":8`) {
		t.Fatalf("TeamList in workspace 8 reads workspace 8: %v %s", isErr, out)
	}
}

// agentContext 是 Agent 的快照类领域 name 在会话 s 上的基线 (见 agent_context.go); 这个会话不收它时 ok 为 false.
func agentContext(t *testing.T, a *agentScope, name string, s *session.Session, r *role.Role) (string, bool) {
	t.Helper()
	for _, d := range a.snapshots() {
		if d.Name != name {
			continue
		}
		now, ok := d.Snapshot.Now(context.Background(), &harness.Occasion{Session: s, Role: r})
		if !ok {
			return "", false
		}
		c := d.Snapshot.Diff(nil, now)
		if len(c.Parts) == 0 {
			return "", true
		}
		var el struct {
			Text string `xml:",chardata"`
		}
		if err := xml.Unmarshal([]byte(c.Parts[0].Text), &el); err != nil {
			t.Fatal(err)
		}
		return el.Text, true
	}
	t.Fatalf("no context domain %s", name)
	return "", false
}

// 工作空间里的 Agent 会话带上可用团队清单; 工作空间不在, 子会话不带.
func TestAgentContextByPlace(t *testing.T) {
	m, a := agentModule(t)
	base, _ := m.Catalog.Role(role.BaseName)
	teamOf(t, m, 7, "acme:review", "")
	teamsText, ok := agentContext(t, a, "teams", &session.Session{ID: 2, WorkspaceID: 7}, base)
	if !ok || !strings.Contains(teamsText, "客户审查") {
		t.Fatalf("工作空间里的团队清单:\n%s", teamsText)
	}
	if _, ok := agentContext(t, a, "teams", &session.Session{ID: 4, WorkspaceID: 99}, base); ok {
		t.Fatal("工作空间不在时不带")
	}
	parent := int64(2)
	if _, ok := agentContext(t, a, "teams", &session.Session{ID: 5, WorkspaceID: 7, ParentSessionID: &parent}, base); ok {
		t.Fatal("子会话不带")
	}
}
