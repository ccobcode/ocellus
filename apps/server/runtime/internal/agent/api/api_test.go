package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/agent/webfetch"
	"github.com/ccobcode/ocellus/runtime/internal/locale"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// builtinRegistry 是登记了内置工具, 文件工具与 WebFetch 的工具表.
func builtinRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	reg := tool.NewRegistry()
	if err := harness.RegisterBuiltins(reg); err != nil {
		t.Fatal(err)
	}
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	if err := webfetch.Register(reg, nil); err != nil {
		t.Fatal(err)
	}
	return reg
}

func do(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, req)
	return w
}

// Content-Type 必须在写状态码之前设置, 否则带状态码的成功响应 (201, 202) 没有 Content-Type.
func TestSuccessResponsesCarryContentType(t *testing.T) {
	w := httptest.NewRecorder()
	httpx.Status(w, http.StatusCreated, map[string]int{"id": 1})
	res := w.Result()
	if res.StatusCode != http.StatusCreated || res.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("status = %d, Content-Type = %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
}

// 会话 id 不合法: 400, 带说明.
func TestSendInputRejectsABadSessionID(t *testing.T) {
	h := newHandler(t, Deps{})
	for _, id := range []string{"abc", "0", "-3"} {
		w := do(h, "POST", "/sessions/"+id+"/input", `{"text":"x"}`)
		if w.Code != http.StatusBadRequest || w.Body.Len() == 0 {
			t.Fatalf("id %q: status = %d, body = %q", id, w.Code, w.Body.String())
		}
	}
}

type sendHarness struct {
	harnessAPI
	got harness.SendParams
}

func (s *sendHarness) Send(_ context.Context, _ int64, p harness.SendParams) error {
	s.got = p
	return nil
}

// 输入的 role 原样交给 Harness (开发者模式发 developer), 不给是空串 (user); 控制台带的屏幕也原样交给 Harness.
func TestSendInputPassesTheRole(t *testing.T) {
	for body, want := range map[string]string{`{"text":"x","role":"developer"}`: "developer", `{"text":"x"}`: ""} {
		s := &sendHarness{}
		if w := do(newHandler(t, Deps{Harness: s, Developer: true}), "POST", "/sessions/1/input", body); w.Code != http.StatusAccepted || s.got.Role != want {
			t.Errorf("%s: status = %d, role = %q", body, w.Code, s.got.Role)
		}
	}
	s := &sendHarness{}
	if w := do(newHandler(t, Deps{Harness: s}), "POST", "/sessions/1/input", `{"text":"x","screen":"工作空间 @{workspace:1}"}`); w.Code != http.StatusAccepted || s.got.Screen != "工作空间 @{workspace:1}" {
		t.Errorf("屏幕原样交给 Harness: status = %d, screen = %q", w.Code, s.got.Screen)
	}
}

func TestCreateSessionChecksTheWorkspaceExists(t *testing.T) {
	h := newHandler(t, Deps{LookupWorkspace: workspaces(1)})
	if w := do(h, "POST", "/sessions", `{"workspace_id":99,"role":"x"}`); w.Code != http.StatusNotFound {
		t.Fatalf("工作空间不存在: status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/sessions", `{"role":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("缺工作空间: status = %d", w.Code)
	}
}

// 会话列表的响应是 {items, total}: total 是满足过滤条件的总数 (分页用), root_session_id 过滤交给 Harness; 没有会话时 items 是空数组, 不是 null.
type listHarness struct {
	harnessAPI
	items  []*session.Session
	total  int
	filter harness.ListFilter
}

func (l *listHarness) Sessions(_ context.Context, f harness.ListFilter) ([]*session.Session, error) {
	l.filter = f
	return l.items, nil
}
func (l *listHarness) CountSessions(context.Context, harness.ListFilter) (int, error) {
	return l.total, nil
}

func TestListSessionsReturnsItemsAndTotalAndPassesRootFilter(t *testing.T) {
	l := &listHarness{items: []*session.Session{{ID: 3, RootSessionID: 5}, {ID: 4, RootSessionID: 5, ParentToolUseID: "toolu_1"}}, total: 9}
	h := newHandler(t, Deps{Harness: l})
	w := do(h, "GET", "/sessions?root_session_id=5&limit=2&offset=2&workspace_id=7", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if l.filter.RootSessionID != 5 || l.filter.Limit != 2 || l.filter.Offset != 2 || l.filter.WorkspaceID != 7 {
		t.Fatalf("过滤条件: %+v", l.filter)
	}
	var out struct {
		Data struct {
			Items []struct {
				ID              int64  `json:"id"`
				ParentToolUseID string `json:"parent_tool_use_id"`
			} `json:"items"`
			Total int `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Data.Items) != 2 || out.Data.Total != 9 || out.Data.Items[1].ParentToolUseID != "toolu_1" {
		t.Fatalf("响应: %s (%v)", w.Body.String(), err)
	}
	empty := &listHarness{}
	if w := do(newHandler(t, Deps{Harness: empty}), "GET", "/sessions", ""); !strings.Contains(w.Body.String(), `"items":[]`) || !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatalf("没有会话: %s", w.Body.String())
	}
}

// 列表参数给了就必须合法 (不合法是 400, limit 超过上限也是): root_session_id 非法时过滤被忽略的话会返回所有工作空间的会话; offset 为负进 SQL 是 500.
func TestListSessionsRejectsBadParameters(t *testing.T) {
	l := &listHarness{}
	h := newHandler(t, Deps{Harness: l})
	for _, q := range []string{
		"root_session_id=abc", "root_session_id=-1", "root_session_id=0", "parent_session_id=x", "workspace_id=-3",
		"offset=-1", "offset=x", "limit=-5", "limit=abc", "limit=501", "status=bogus", "status=running,bogus", "failed=yes",
		"archived=yes", "deleted=1", "pinned=yes", "order=bogus",
	} {
		w := do(h, "GET", "/sessions?"+q, "")
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, body = %s", q, w.Code, w.Body.String())
		}
	}
	if l.filter.RootSessionID != 0 {
		t.Fatalf("不合法的请求不该走到 Harness: %+v", l.filter)
	}
	// 合法的照常; limit 至多 500.
	w := do(h, "GET", "/sessions?root_session_id=5&offset=0&limit=500&status=running,idle&failed=false", "")
	if w.Code != http.StatusOK || l.filter.RootSessionID != 5 || l.filter.Limit != 500 || len(l.filter.Statuses) != 2 || l.filter.Failed {
		t.Fatalf("合法参数: status = %d, filter = %+v", w.Code, l.filter)
	}
	// 失败的会话: 跨工作空间 (不给 workspace_id), 交给存储层按最近一轮的结束原因筛.
	w = do(h, "GET", "/sessions?failed=true&top_level=true", "")
	if w.Code != http.StatusOK || !l.filter.Failed || !l.filter.TopLevel || l.filter.WorkspaceID != 0 {
		t.Fatalf("failed=true: status = %d, filter = %+v", w.Code, l.filter)
	}
	// 回收站与归档了的: 同样跨工作空间; 不给 deleted 时回收站里的不列 (交给存储层).
	w = do(h, "GET", "/sessions?deleted=true&top_level=true", "")
	if w.Code != http.StatusOK || !l.filter.Deleted || !l.filter.TopLevel || l.filter.Archived || l.filter.WithDeleted {
		t.Fatalf("deleted=true: status = %d, filter = %+v", w.Code, l.filter)
	}
	w = do(h, "GET", "/sessions?archived=true", "")
	if w.Code != http.StatusOK || !l.filter.Archived || l.filter.Deleted || l.filter.WithDeleted {
		t.Fatalf("archived=true: status = %d, filter = %+v", w.Code, l.filter)
	}
	// pinned=true: 没有 Automator 时没有置顶的会话, 圈成空的一批 (不是不限)
	w = do(h, "GET", "/sessions?pinned=true&top_level=true", "")
	if w.Code != http.StatusOK || l.filter.IDs == nil || len(l.filter.IDs) != 0 || !l.filter.TopLevel {
		t.Fatalf("pinned=true: status = %d, filter = %+v", w.Code, l.filter)
	}
	w = do(h, "GET", "/sessions?top_level=true", "")
	if w.Code != http.StatusOK || l.filter.IDs != nil {
		t.Fatalf("不给 pinned 时不圈: status = %d, filter = %+v", w.Code, l.filter)
	}
}

// oneSkillDir 是只有一个 Skill 的目录 (skills/<name>/SKILL.md).
func oneSkillDir(name string) fstest.MapFS {
	return fstest.MapFS{"skills/" + name + "/SKILL.md": &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: 描述\n---\n正文 " + name)}}
}

type skillPlugin struct{}

func (skillPlugin) ID() string { return "p" }
func (skillPlugin) Register(r *plugin.Registrar) error {
	r.AddSkills(oneSkillDir("listed"))
	r.AddRole(role.Role{Name: "worker", Prompt: "I work", Icon: "telescope", Skills: []string{"p:listed"}})
	return nil
}

// 控制台读 Skill 目录, 也读每个 Role 看得到哪些 (全局的外部 Skill 和它列出的).
func TestRolesAndSkillsAreListed(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{ExternalSkills: oneSkillDir("everyone")}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Catalog: cat, Harness: roleHarness{}, Developer: true})

	var skills struct {
		Data []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
			Body  string `json:"body"`
		} `json:"data"`
	}
	if err := json.Unmarshal(do(h, "GET", "/skills", "").Body.Bytes(), &skills); err != nil {
		t.Fatal(err)
	}
	if len(skills.Data) != 2 || skills.Data[0].Name != "everyone" || skills.Data[0].Scope != "global" || skills.Data[1].Scope != "plugin" || skills.Data[1].Body != "正文 listed" {
		t.Fatalf("skills = %+v", skills.Data)
	}

	var roles struct {
		Data []struct {
			Name           string   `json:"name"`
			Icon           string   `json:"icon"`
			Prompt         string   `json:"prompt"`
			Tools          []string `json:"tools"`
			Skills         []string `json:"skills"`
			MaxTurns       int      `json:"max_turns"`
			RoundTimeoutMs int64    `json:"round_timeout_ms"`
		} `json:"data"`
	}
	if err := json.Unmarshal(do(h, "GET", "/roles", "").Body.Bytes(), &roles); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range roles.Data {
		got[r.Name] = strings.Join(r.Skills, ",")
		// 工具集与限额取 Harness 算出的实际生效值, 提示取声明
		if strings.Join(r.Tools, ",") != "Read,Skill" || r.MaxTurns != 60 || r.RoundTimeoutMs != 1_800_000 {
			t.Errorf("%s: tools %v, max_turns %d, round_timeout_ms %d", r.Name, r.Tools, r.MaxTurns, r.RoundTimeoutMs)
		}
	}
	if got[role.BaseName] != "everyone" || got["p:worker"] != "everyone,p:listed" {
		t.Fatalf("roles = %+v", got)
	}
	for _, r := range roles.Data {
		if r.Name == "p:worker" && r.Prompt != "I work" {
			t.Errorf("Role 的提示要返回")
		}
		// 图标原样转交 (宿主不认识这个键), 没声明的是空串
		if want := map[string]string{"p:worker": "telescope", role.BaseName: ""}[r.Name]; r.Icon != want {
			t.Errorf("%s: icon = %q, want %q", r.Name, r.Icon, want)
		}
	}
}

// 控制台读插件的视图列表 (GET /plugin-views): 每项 {plugin, key, label}, 各实例共用一个标签的带 shared_tab; 没有目录时是空数组.
func TestPluginViewsAreListed(t *testing.T) {
	cat := stubCatalog{Catalog: emptyCatalog(t), views: []contrib.ViewInfo{
		{Plugin: "kit", Key: "node", Label: contrib.TextOf("节点详情"), SharedTab: true},
		{Plugin: "kit", Key: "submit", Label: contrib.TextOf("提交信息")},
	}}
	var views struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(do(newHandler(t, Deps{Catalog: cat}), "GET", "/plugin-views", "").Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	want := "[map[key:node label:节点详情 plugin:kit shared_tab:true] map[key:submit label:提交信息 plugin:kit]]"
	if got := fmt.Sprint(views.Data); got != want {
		t.Fatalf("视图列表 = %s", got)
	}
	if w := do(newHandler(t, Deps{}), "GET", "/plugin-views", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Fatalf("没有目录时: %d %s", w.Code, w.Body.String())
	}
}

// 分区列表: 名字按请求的界面语言取, 编出来是字符串.
func TestPanesAreListedInTheRequestLocale(t *testing.T) {
	both := contrib.Text{En: "Findings", Zh: "发现", Object: true}
	h := newHandler(t, Deps{Catalog: stubCatalog{Catalog: emptyCatalog(t),
		panes: []contrib.Pane{{Plugin: "kit", Key: "graph", Label: contrib.TextOf("Graph")}, {Plugin: "kit", Key: "findings", Label: both}},
	}})
	get := func(path, lang string) string {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set(locale.Header, lang)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		return w.Body.String()
	}
	if got := get("/plugins", "en"); !strings.Contains(got, `[{"plugin":"kit","key":"graph","label":"Graph"},{"plugin":"kit","key":"findings","label":"Findings"}]`) {
		t.Fatalf("英文的分区列表 = %s", got)
	}
	if got := get("/plugins", "zh-CN"); !strings.Contains(got, `"label":"发现"}`) {
		t.Fatalf("简体中文的分区列表 = %s", got)
	}
}

// roleHarness 回答 Role 实际生效的工具集与限额.
type roleHarness struct{ harnessAPI }

func (roleHarness) RoleInfo(*role.Role) harness.RoleInfo {
	return harness.RoleInfo{Tools: []string{"Read", "Skill"}, MaxTurns: 60, RoundTimeout: 30 * time.Minute}
}

// 后台 shell 的接口: 路由到 Harness API, 错误按种类映射.
type shellHarness struct {
	harnessAPI
	moved   int
	moveErr error
	stopped int64
	stopErr error
}

func (s *shellHarness) MoveToBackground(context.Context, int64) (int, error) {
	return s.moved, s.moveErr
}
func (s *shellHarness) StopShell(_ context.Context, id int64) error {
	s.stopped = id
	return s.stopErr
}

func TestShellRoutes(t *testing.T) {
	sh := &shellHarness{moved: 2}
	h := newHandler(t, Deps{Harness: sh})
	if w := do(h, "POST", "/sessions/3/background", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"moved":2`) {
		t.Fatalf("转后台: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/shells/9/stop", ""); w.Code != http.StatusOK || sh.stopped != 9 {
		t.Fatalf("停止: %d, %d", w.Code, sh.stopped)
	}
	if w := do(h, "POST", "/shells/x/stop", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("id 不合法: %d", w.Code)
	}
	sh.moveErr, sh.stopErr = harness.ErrTooManyShells, harness.ErrNotFound
	if w := do(h, "POST", "/sessions/3/background", ""); w.Code != http.StatusConflict {
		t.Fatalf("到上限: %d", w.Code)
	}
	sh.moveErr = harness.ErrNoForegroundShell
	if w := do(h, "POST", "/sessions/3/background", ""); w.Code != http.StatusConflict {
		t.Fatalf("没有前台命令: %d", w.Code)
	}
	if w := do(h, "POST", "/shells/9/stop", ""); w.Code != http.StatusNotFound {
		t.Fatalf("记录不存在: %d", w.Code)
	}
}

// 重试这一轮的接口: 路由到 Harness API, 受理 202; 正在运行或最近一轮没有失败 409, 子会话 400, 会话不存在 404, id 不合法 400.
type retryHarness struct {
	harnessAPI
	retried int64
	err     error
}

func (r *retryHarness) Retry(_ context.Context, id int64, _ harness.OnEnqueue) error {
	r.retried = id
	return r.err
}

func TestRetryRoute(t *testing.T) {
	rh := &retryHarness{}
	h := newHandler(t, Deps{Harness: rh})
	if w := do(h, "POST", "/sessions/3/retry", ""); w.Code != http.StatusAccepted || rh.retried != 3 {
		t.Fatalf("受理: %d %s, 重试了 #%d", w.Code, w.Body, rh.retried)
	}
	for _, c := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("%w: 最近一轮没有失败", harness.ErrNotRetryable), http.StatusConflict},
		{harness.ErrNotTopLevel, http.StatusBadRequest},
		{harness.ErrNotFound, http.StatusNotFound},
		{harness.ErrStopping, http.StatusConflict},
	} {
		rh.err = c.err
		if w := do(h, "POST", "/sessions/3/retry", ""); w.Code != c.want {
			t.Errorf("%v: %d, 想要 %d", c.err, w.Code, c.want)
		}
	}
	if w := do(h, "POST", "/sessions/x/retry", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("id 不合法: %d", w.Code)
	}
}

// PUT /providers/{id} 改的是路径里那一个供应商: id 不合法 400, 不会落成新建.
func TestProviderUpdateRejectsAnInvalidID(t *testing.T) {
	h := newHandler(t, Deps{})
	for _, id := range []string{"abc", "0", "-3"} {
		if w := do(h, "PUT", "/providers/"+id, `{"name":"p","kind":"openai"}`); w.Code != http.StatusBadRequest {
			t.Errorf("PUT /providers/%s: %d %s", id, w.Code, w.Body.String())
		}
	}
}
