package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/mcpclient"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/modelport"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// data 解出成功响应的 data.
func data[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("响应不是 JSON: %v\n%s", err, w.Body.String())
	}
	return dataAs[T](t, env.Data)
}

// dataAs 把信封里的 data 解成 T.
func dataAs[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

// stubCatalog 是插件目录的替身: 嵌着一份装配出的目录 (Role, Skill, 路由照它), 分区, 视图与引用种类由测试直接给
// (分区与视图只能经插件清单声明, 进程内的测试插件写不了它们).
type stubCatalog struct {
	contrib.Catalog
	panes    []contrib.Pane
	views    []contrib.ViewInfo
	mentions []contrib.MentionKind
}

func (c stubCatalog) Panes() []contrib.Pane           { return c.panes }
func (c stubCatalog) Views() []contrib.ViewInfo       { return c.views }
func (c stubCatalog) Mentions() []contrib.MentionKind { return c.mentions }
func (c stubCatalog) Mention(kind string) (contrib.MentionKind, bool) {
	for _, m := range c.mentions {
		if m.Kind == kind {
			return m, true
		}
	}
	return contrib.MentionKind{}, false
}

// emptyCatalog 是没有插件时装配出的目录.
func emptyCatalog(t *testing.T) contrib.Catalog {
	t.Helper()
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// newHandler 是测试用的 Handler: d 里没给的依赖填上替身, 其中 Harness, Models, MCP 与 Memories 的替身一调就 panic
// (用到它们的测试自己给); 引擎没有 Automator, 也不拥有会话; 插件目录是空的; 工作空间都在, 都不是系统工作空间;
// 设置与偏好记在内存里 (见 memConfig); 首页读数全是 0.
func newHandler(t *testing.T, d Deps) *Handler {
	t.Helper()
	if d.Harness == nil {
		d.Harness = struct{ harnessAPI }{}
	}
	if d.Engine == nil {
		d.Engine = noAutomators{}
	}
	if d.Catalog == nil {
		d.Catalog = emptyCatalog(t)
	}
	if d.Memories == nil {
		d.Memories = &memory.Store{}
	}
	if d.SkillsDir == "" {
		d.SkillsDir = filepath.Join(t.TempDir(), "skills")
	}
	if d.Models == nil {
		d.Models = &modelport.Port{}
	}
	if d.MCP == nil {
		d.MCP = mcpclient.New(nil, nil, t.TempDir())
	}
	if d.Closing == nil {
		d.Closing = make(chan struct{})
	}
	if d.LookupWorkspace == nil {
		d.LookupWorkspace = func(context.Context, int64) (automator.WorkspaceInfo, error) {
			return automator.WorkspaceInfo{Exists: true}, nil
		}
	}
	if d.Config == nil {
		d.Config = &memConfig{}
	}
	if d.Overview == nil {
		d.Overview = func(context.Context) (*OverviewCounts, error) { return &OverviewCounts{}, nil }
	}
	return New(d)
}

// memConfig 是记在内存里的运行设置与偏好: 设置从零值起, 改了照收 (不校验); 偏好照记.
type memConfig struct {
	settings config.Settings
	prefs    config.Preferences
}

func (c *memConfig) Settings() (config.Settings, config.Settings) {
	return c.settings, config.Settings{}
}
func (c *memConfig) UpdateSettings(_ context.Context, fn func(*config.Settings) error) error {
	s := c.settings
	if err := fn(&s); err != nil {
		return err
	}
	c.settings = s
	return nil
}
func (c *memConfig) Preferences(context.Context) (config.Preferences, error) { return c.prefs, nil }
func (c *memConfig) SetReplyLanguage(_ context.Context, lang string) error {
	c.prefs.ReplyLanguage = lang
	return nil
}
func (c *memConfig) RememberChoice(_ context.Context, p config.ChoicePatch) error {
	for _, f := range []struct {
		from *string
		to   *string
	}{{p.Model, &c.prefs.Model}, {p.Thinking, &c.prefs.Thinking}, {p.Effort, &c.prefs.Effort}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	return nil
}

// noAutomators 是没有 Automator 的引擎: 列表为空, 会话都不属于团队, 团队操作都报不存在.
type noAutomators struct{}

func (noAutomators) Automators() []automator.AutomatorInfo { return []automator.AutomatorInfo{} }
func (noAutomators) Catalog(context.Context) []automator.CatalogTeam {
	return []automator.CatalogTeam{}
}
func (noAutomators) Teams(context.Context, int64) ([]automator.TeamView, error) {
	return []automator.TeamView{}, nil
}
func (noAutomators) SetRoleOverrides(_ context.Context, _, teamID int64, _ map[string]automator.RoleOverride) (automator.TeamView, error) {
	return automator.TeamView{}, fmt.Errorf("%w: team #%d", automator.ErrNotFound, teamID)
}
func (noAutomators) Owners(context.Context, []int64) (map[int64]automator.Owner, error) {
	return map[int64]automator.Owner{}, nil
}
func (noAutomators) OwnerOf(context.Context, int64) (*automator.Owner, error) { return nil, nil }
func (noAutomators) TeamSessionIDs(context.Context, int64, int64) ([]int64, error) {
	return []int64{}, nil
}
func (noAutomators) PinnedSessions(context.Context, int64) ([]int64, error) { return []int64{}, nil }
func (noAutomators) AutomatorSessions(context.Context, string) ([]int64, error) {
	return []int64{}, nil
}
func (noAutomators) TeamTemplates(_ context.Context, id string) (*automator.TeamTemplates, error) {
	return nil, missingAutomator(id)
}
func (noAutomators) TeamTemplateCall(_ context.Context, id, _ string, _ map[string]any) (json.RawMessage, error) {
	return nil, missingAutomator(id)
}
func (noAutomators) OnSessionInterrupted(int64) harness.OnMark { return nil }
func (noAutomators) OnSessionInput(int64) harness.OnEnqueue    { return nil }

func missingAutomator(id string) error { return fmt.Errorf("%w: %q", automator.ErrNotFound, id) }

// storeHandler opens an isolated test store with an Engine for workspaces 7 & 8 and UserOf = "alice".
func storeHandler(t *testing.T) (*Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := automator.NewEngine(st, nil, automator.Automator{ID: "m:flow", Name: "Flow"})
	if err != nil {
		t.Fatal(err)
	}
	eng.LookupWorkspace = workspaces(7, 8)
	return newHandler(t, Deps{
		Engine:          eng,
		LookupWorkspace: workspaces(7, 8),
		UserOf:          func(context.Context) string { return "alice" },
	}), st
}

// apiCall sends a request and returns HTTP status, envelope data, and message.
func apiCall(t *testing.T, h *Handler, method, path string, body any) (int, json.RawMessage, string) {
	t.Helper()
	raw := ""
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	w := do(h, method, path, raw)
	var env struct {
		Data    json.RawMessage `json:"data"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s %s: 响应不是信封: %s", method, path, w.Body.String())
	}
	return w.Code, env.Data, env.Message
}
