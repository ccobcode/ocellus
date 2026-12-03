package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// workspaces 是测试用的 LookupWorkspace: 只认得这几个工作空间, 都不是系统工作空间.
func workspaces(ids ...int64) func(context.Context, int64) (automator.WorkspaceInfo, error) {
	return func(_ context.Context, id int64) (automator.WorkspaceInfo, error) {
		return automator.WorkspaceInfo{Exists: slices.Contains(ids, id)}, nil
	}
}

// flowEngine 是声明了 Automator p:flow 的引擎 (没有库: 只走到校验), 工作空间由 lookup 查.
func flowEngine(t *testing.T, lookup func(context.Context, int64) (automator.WorkspaceInfo, error)) *automator.Engine {
	t.Helper()
	eng, err := automator.NewEngine(nil, nil, automator.Automator{ID: "p:flow", Name: "Flow"})
	if err != nil {
		t.Fatal(err)
	}
	eng.LookupWorkspace = lookup
	return eng
}

// 全局目录路由 GET /teams 返回已声明团队; 不存在的工作空间的团队列表 404.
func TestTeamCatalogAndUnknownWorkspace(t *testing.T) {
	lookup := workspaces(1)
	h := newHandler(t, Deps{Engine: flowEngine(t, lookup), LookupWorkspace: lookup})
	if w := do(h, "GET", "/teams", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"automator_id":"p:flow"`) {
		t.Fatalf("全局团队目录: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "GET", "/workspaces/8/teams", ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在的工作空间: %d %s", w.Code, w.Body.String())
	}
}

type createHarness struct {
	harnessAPI
	got harness.CreateParams
}

func (c *createHarness) CreateSession(_ context.Context, p harness.CreateParams) (*session.Session, error) {
	c.got = p
	return &session.Session{ID: 1, WorkspaceID: p.WorkspaceID, Role: p.Role}, nil
}

// 用户新建的会话都是和 Agent 的会话 (BaseRole): 不给 role 时用它;
// 给了插件的 Role 400, 不建会话 (插件 Role 的会话只由 Automator 拉起).
func TestSessionsUsersCreateAreWithAgent(t *testing.T) {
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"workspace_id":9}`, http.StatusCreated},
		{`{"workspace_id":9,"role":"  "}`, http.StatusCreated},
		{`{"workspace_id":1}`, http.StatusCreated},
		{`{"workspace_id":1,"role":"agent"}`, http.StatusCreated},
		{`{"workspace_id":1,"role":"p:planner"}`, http.StatusBadRequest},
		{`{"workspace_id":9,"role":"p:planner"}`, http.StatusBadRequest},
	} {
		hs := &createHarness{}
		h := newHandler(t, Deps{Harness: hs, LookupWorkspace: workspaces(9, 1)})
		w := do(h, "POST", "/sessions", c.body)
		if w.Code != c.code {
			t.Errorf("%s: status = %d, 想要 %d (%s)", c.body, w.Code, c.code, w.Body.String())
			continue
		}
		if c.code == http.StatusCreated && hs.got.Role != "agent" {
			t.Errorf("%s: role = %q, 想要 agent", c.body, hs.got.Role)
		}
		if c.code != http.StatusCreated && hs.got.Role != "" {
			t.Errorf("%s: 拒绝时不建会话, 建了 %q", c.body, hs.got.Role)
		}
	}
}

// 工作空间的团队接口: 工作空间 id 不合法 400; 工作空间不存在 404, 没有团队时是空数组.
func TestWorkspaceAutomatorRoutesValidateTheRequest(t *testing.T) {
	h := newHandler(t, Deps{LookupWorkspace: workspaces(1)})
	if w := do(h, "GET", "/workspaces/x/teams", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("id 不合法: %d", w.Code)
	}
	if w := do(h, "GET", "/workspaces/9/teams", ""); w.Code != http.StatusNotFound {
		t.Fatalf("工作空间不存在: %d", w.Code)
	}
	if w := do(h, "GET", "/workspaces/1/teams", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"code":200,"message":"success","data":[]}` {
		t.Fatalf("没有团队: 空数组: %d %s", w.Code, w.Body.String())
	}
}

// 会话列表与会话详情里, 普通用户会话 team_id, team_name, automator_id, label, pinned 为 null.
func TestSessionsCarryNullAutomatorFieldsWhenNotOwned(t *testing.T) {
	l := &listHarness{items: []*session.Session{{ID: 3, RootSessionID: 3}}, total: 1}
	if w := do(newHandler(t, Deps{Harness: l}), "GET", "/sessions", ""); !strings.Contains(w.Body.String(), `"team_id":null,"team_name":null,"automator_id":null,"label":null,"pinned":null`) {
		t.Fatalf("会话列表: %s", w.Body.String())
	}
	one := &oneHarness{}
	if w := do(newHandler(t, Deps{Harness: one}), "GET", "/sessions/5", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":5`) ||
		!strings.Contains(w.Body.String(), `"team_id":null,"team_name":null,"automator_id":null,"label":null,"pinned":null`) {
		t.Fatalf("会话详情: %d %s", w.Code, w.Body.String())
	}
	if w := do(newHandler(t, Deps{Harness: one}), "GET", "/sessions/404", ""); w.Code != http.StatusNotFound {
		t.Fatalf("会话不存在: %d", w.Code)
	}
}

type oneHarness struct{ harnessAPI }

func (oneHarness) Session(_ context.Context, id int64) (*session.Session, error) {
	if id == 404 {
		return nil, harness.ErrNotFound
	}
	return &session.Session{ID: id, RootSessionID: id}, nil
}

type activityHarness struct {
	harnessAPI
	act      *harness.Activity
	sessions map[int64]*session.Session
}

func (a *activityHarness) Activity(_ context.Context, _ harness.ActivityQuery) (*harness.Activity, error) {
	return a.act, nil
}

func (a *activityHarness) SessionsByID(_ context.Context, ids []int64) (map[int64]*session.Session, error) {
	out := make(map[int64]*session.Session, len(ids))
	for _, id := range ids {
		if s := a.sessions[id]; s != nil {
			out[id] = s
		}
	}
	return out, nil
}

// GET /activity enriches live team sessions with team_id, team_name, label, pinned and the team's pinned planner session.
func TestActivityEnrichesLiveTeamSessionsWithPlanner(t *testing.T) {
	h, st := storeHandler(t)
	ctx := context.Background()
	rs := runstore.New(st)
	tm, err := rs.EnsureTeam(ctx, runstore.EnsureTeamParams{
		WorkspaceID: 7, Name: "Flow Team", AutomatorID: "m:flow",
	})
	if err != nil {
		t.Fatal(err)
	}
	planner := &session.Session{WorkspaceID: 7, Role: "m:planner", Title: "Plan Release v2", Status: session.Stopped}
	worker := &session.Session{WorkspaceID: 7, Role: "m:worker", Title: "Run tests", Status: session.Running}
	chat := &session.Session{WorkspaceID: 7, Role: "agent", Title: "User Chat", Status: session.Running}
	for _, s := range []*session.Session{planner, worker, chat} {
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := rs.AddTeamSession(ctx, tm.ID, planner.ID, "planner", true); err != nil {
		t.Fatal(err)
	}
	if err := rs.AddTeamSession(ctx, tm.ID, worker.ID, "task:1", false); err != nil {
		t.Fatal(err)
	}
	h.Harness = &activityHarness{
		act: &harness.Activity{
			Live: []store.LiveSession{
				{SessionID: worker.ID, WorkspaceID: 7, Title: worker.Title, Role: worker.Role, Status: string(session.Running)},
				{SessionID: chat.ID, WorkspaceID: 7, Title: chat.Title, Role: chat.Role, Status: string(session.Running)},
			},
		},
		sessions: map[int64]*session.Session{planner.ID: planner, worker.ID: worker, chat.ID: chat},
	}
	code, data, _ := apiCall(t, h, "GET", "/activity", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /activity: %d %s", code, data)
	}
	got := dataAs[activityView](t, data)
	if len(got.Live) != 2 {
		t.Fatalf("expected 2 live sessions, got %+v", got.Live)
	}
	wLive, cLive := got.Live[0], got.Live[1]
	if wLive.TeamID == nil || *wLive.TeamID != tm.ID ||
		wLive.TeamName == nil || *wLive.TeamName != "Flow Team" ||
		wLive.Label == nil || *wLive.Label != "task:1" ||
		wLive.Pinned == nil || *wLive.Pinned ||
		wLive.PlannerSessionID == nil || *wLive.PlannerSessionID != planner.ID ||
		wLive.PlannerTitle == nil || *wLive.PlannerTitle != "Plan Release v2" ||
		wLive.PlannerRole == nil || *wLive.PlannerRole != "m:planner" {
		t.Fatalf("unexpected enriched worker live session: %+v", wLive)
	}
	if cLive.TeamID != nil || cLive.PlannerSessionID != nil {
		t.Fatalf("ordinary user session must not have team/planner enrichment: %+v", cLive)
	}
}

// presetEngine 记下交给引擎的团队预设, 团队 3 之外都不存在.
type presetEngine struct {
	noAutomators
	got map[string]automator.RoleOverride
}

func (e *presetEngine) SetRoleOverrides(_ context.Context, _, teamID int64, overrides map[string]automator.RoleOverride) (automator.TeamView, error) {
	if teamID != 3 {
		return automator.TeamView{}, automator.ErrNotFound
	}
	e.got = overrides
	return automator.TeamView{ID: teamID, AutomatorID: "p:flow", Template: "t", RoleOverrides: overrides}, nil
}

// 改团队为各个 Role 预设的模型与推理 (PATCH /workspaces/{id}/teams/{teamID}): 写错的字段与不在的模型 400, 不存在的工作空间与团队 404;
// 模型在的交给引擎 (Role 与推理参数归引擎核对), 回答改后的团队.
func TestUpdateWorkspaceTeamChecksTheBodyAndTheModel(t *testing.T) {
	eng := &presetEngine{}
	h := newHandler(t, Deps{Harness: &choiceHarness{known: map[string]bool{"m2": true}}, Engine: eng, LookupWorkspace: workspaces(1)})
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/workspaces/1/teams/3", `{"role_overrides":{"p:worker":{"modle":"m2"}}}`, http.StatusBadRequest},
		{"/workspaces/1/teams/3", `{"role_overrides":{"p:worker":{"model":"nope"}}}`, http.StatusBadRequest},
		{"/workspaces/9/teams/3", `{"role_overrides":{}}`, http.StatusNotFound},
		{"/workspaces/1/teams/4", `{"role_overrides":{}}`, http.StatusNotFound},
	} {
		if w := do(h, "PATCH", c.path, c.body); w.Code != c.code {
			t.Errorf("%s %s: %d %s, 想要 %d", c.path, c.body, w.Code, w.Body.String(), c.code)
		}
	}
	if eng.got != nil {
		t.Fatalf("校验没过的请求到了引擎: %+v", eng.got)
	}
	w := do(h, "PATCH", "/workspaces/1/teams/3", `{"role_overrides":{"p:worker":{"model":"m2","effort":"high"}}}`)
	if w.Code != http.StatusOK || eng.got["p:worker"] != (automator.RoleOverride{Model: "m2", Effort: "high"}) ||
		!strings.Contains(w.Body.String(), `"role_overrides":{"p:worker":{"model":"m2","effort":"high"}}`) {
		t.Fatalf("存预设: %d %s, 引擎收到 %+v", w.Code, w.Body.String(), eng.got)
	}
}
