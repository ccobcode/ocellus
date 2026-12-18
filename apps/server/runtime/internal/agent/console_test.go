package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 控制台的接口真的接在模块上: 单会话换模型, 会话透视, 用量, 文件区, Automator 的开关 (细节见各包的测试).

func TestConsoleEndpointsAreWiredIntoTheModule(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), func(_ context.Context, id int64) (bool, error) { return id == 7, nil })
	defer m.Close(context.Background())
	req := moduleRequester(t, m)
	field := func(raw json.RawMessage, path ...string) any {
		t.Helper()
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		for _, k := range path {
			v = v.(map[string]any)[k]
		}
		return v
	}

	// 供应商里有两个模型 (只解析, 不会真的调用).
	code, _ := req("POST", "/providers", map[string]any{"name": "p", "kind": "openai", "base_url": "http://127.0.0.1:1", "api_key": "k", "status": 1,
		"models": []map[string]any{{"id": "m1", "name": "m1"}, {"id": "m2", "name": "m2"}}})
	if code != 200 {
		t.Fatalf("配供应商: %d", code)
	}
	sid := addSession(t, m, 7)
	target := "/sessions/" + itoa(sid)

	// 换模型.
	if code, data := req("PATCH", target, map[string]string{"model": "m2"}); code != 200 || field(data, "model") != "m2" {
		t.Fatalf("换模型: %d %s", code, data)
	}
	if code, _ := req("PATCH", target, map[string]string{"model": "nope"}); code != 400 {
		t.Fatalf("模型不存在: %d", code)
	}

	// 透视: 系统提示与工具集.
	code, data := req("GET", target+"/meta", nil)
	prompt, _ := field(data, "system_prompt").(string)
	if code != 200 || !strings.Contains(prompt, "You are Agent") || field(data, "usage", "model") != "m2" ||
		field(data, "runtime", "workdir") != m.Workspaces.Dir(7) {
		t.Fatalf("透视: %d %s", code, data)
	}
	var names []string
	for _, tl := range field(data, "tools").([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if joined := strings.Join(names, ","); strings.Contains(joined, "Memory") || !strings.Contains(joined, "Bash") || !strings.Contains(joined, "Edit") {
		t.Fatalf("Base Role 的工具集含文件工具与命令, 没有记忆工具: %v", names)
	}

	// 透视里的上下文: 还没开跑的会话没有来源.
	if code, data := req("GET", target+"/context", nil); code != 200 || string(data) != `{"sources":[]}` {
		t.Fatalf("透视里的上下文: %d %s", code, data)
	}

	// 用量: 汇总与单会话.
	if err := m.Store.RecordUsage(context.Background(), store.Usage{SessionID: sid, WorkspaceID: 7, Role: "agent", Model: "m2", Kind: "turn", Input: 100, Output: 5}); err != nil {
		t.Fatal(err)
	}
	if code, data := req("GET", "/usage?workspace_id=7", nil); code != 200 || field(data, "total", "requests") != float64(1) || field(data, "total", "input_tokens") != float64(100) {
		t.Fatalf("用量汇总: %d %s", code, data)
	}
	if code, data := req("GET", target+"/usage", nil); code != 200 || field(data, "input_tokens") != float64(100) || field(data, "model") != "m2" {
		t.Fatalf("会话用量: %d %s", code, data)
	}

	// 文件区: 只查看不建目录; 写了才有目录; 工作空间不存在是 404. 工作空间用主机模式 (沙箱模式下文件区经容器, 测试里没有 docker).
	local := string(sandbox.ModeLocal)
	m.Workspaces.Overrides.SetWorkspace(7, workspace.EnvironmentOverride{Mode: &local})
	if code, data := req("GET", "/workspaces/7/files", nil); code != 200 || len(field(data).([]any)) != 0 {
		t.Fatalf("列文件: %d %s", code, data)
	}
	if _, err := os.Stat(m.Workspaces.Dir(7)); !os.IsNotExist(err) {
		t.Fatalf("只是查看不该建出目录: %v", err)
	}
	if code, _ := req("PUT", "/workspaces/7/file", map[string]string{"path": "notes/a.txt", "content": "hi"}); code != 200 {
		t.Fatalf("写文件: %d", code)
	}
	if code, data := req("GET", "/workspaces/7/file?path=notes/a.txt", nil); code != 200 || field(data, "content") != "hi" {
		t.Fatalf("读文件: %d %s", code, data)
	}
	if code, _ := req("GET", "/workspaces/99/files", nil); code != 404 {
		t.Fatalf("工作空间不存在: %d", code)
	}
	if _, err := os.Stat(m.Workspaces.Dir(99)); !os.IsNotExist(err) {
		t.Fatalf("工作空间不存在不该建出目录: %v", err)
	}
	// 文件区与文件工具使用同一套路径规则, 登录会话可访问工作空间以外的实际路径.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, data := req("GET", "/workspaces/7/file?path="+url.QueryEscape(outside), nil); code != http.StatusOK || field(data, "content") != "outside" {
		t.Fatalf("工作空间外的文件: %d %s", code, data)
	}

	// 全局团队目录与工作空间团队列表在无插件时为空数组; 工作空间不存在 404.
	if code, data := req("GET", "/teams", nil); code != 200 || string(data) != "[]" {
		t.Fatalf("global team catalog: %d %s", code, data)
	}
	if code, data := req("GET", "/workspaces/7/teams", nil); code != 200 || string(data) != "[]" {
		t.Fatalf("workspace teams: %d %s", code, data)
	}
	if code, _ := req("GET", "/workspaces/99/teams", nil); code != 404 {
		t.Fatalf("工作空间不存在: %d", code)
	}
}

// moduleRequester 返回经模块 Handler 发请求的函数: body 不是 nil 时编成 JSON 请求体; 返回状态码与响应信封里的 data.
func moduleRequester(t *testing.T, m *Module) func(method, target string, body any) (int, json.RawMessage) {
	// Agent 的接口与 editor 的接口 (目录, 执行环境, 文件…) 在同一个 mux 上, 测试不用分两个挂载点.
	h := http.NewServeMux()
	h.Handle("/", m.Handler())
	m.editorAPI.Register(h)
	return func(method, target string, body any) (int, json.RawMessage) {
		t.Helper()
		var rd bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = *bytes.NewReader(raw)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, target, &rd))
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		return w.Code, env.Data
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// 供应商页的批量应用: 模型必须属于这个供应商 (别的供应商的模型 400), 所有顶层会话改成 "<供应商 id>:<模型 id>" 引用, 子会话不动;
// 两个供应商列出同一模型 id 时, 会话记下的是被应用的那一家.
func TestApplyingAProviderModelChangesOnlyTheTopLevelSessions(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	req := moduleRequester(t, m)
	provider := func(name string, models ...string) int64 {
		t.Helper()
		var ms []map[string]any
		for _, id := range models {
			ms = append(ms, map[string]any{"id": id, "name": "名字-" + id})
		}
		code, data := req("POST", "/providers", map[string]any{"name": name, "kind": "openai", "base_url": "http://127.0.0.1:1", "api_key": "k", "status": 1, "models": ms})
		if code != 200 {
			t.Fatalf("配供应商 %s: %d", name, code)
		}
		var p struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(data, &p)
		return p.ID
	}
	a, b := provider("A", "a1", "a2", "dup"), provider("B", "b1", "dup")
	ref := func(provider int64, model string) string { return itoa(provider) + ":" + model }
	ctx := context.Background()
	s1, s2 := addSession(t, m, 7), addSession(t, m, 8)
	child := &session.Session{WorkspaceID: 7, ParentSessionID: &s1, Depth: 1, Role: "agent", Model: "a1", Status: session.Stopped}
	if err := m.Store.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	model := func(id int64) string {
		t.Helper()
		s, err := m.Store.Session(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Model
	}
	target := func(id int64) string { return "/providers/" + itoa(id) + "/apply" }

	for name, c := range map[string]struct {
		id    int64
		model string
		want  int
	}{
		"别的供应商的模型": {a, "b1", 400},
		"空模型":      {a, "", 400},
		"不存在的模型":   {a, "nope", 400},
		"供应商不存在":   {999999, "a1", 404},
	} {
		if code, _ := req("POST", target(c.id), map[string]string{"model": c.model}); code != c.want {
			t.Errorf("%s: status = %d, 想要 %d", name, code, c.want)
		}
	}
	if model(s1) != "" || model(s2) != "" || model(child.ID) != "a1" {
		t.Fatalf("被拒绝的不改会话: %q %q %q", model(s1), model(s2), model(child.ID))
	}
	if code, _ := req("POST", target(a), `x`); code != 400 {
		t.Fatalf("请求体不合法: %d", code)
	}

	code, data := req("POST", target(a), map[string]string{"model": "a2"})
	var out struct {
		Sessions int    `json:"sessions"`
		Model    string `json:"model"`
		Name     string `json:"name"`
	}
	_ = json.Unmarshal(data, &out)
	if code != 200 || out.Sessions != 2 || out.Model != ref(a, "a2") || out.Name != "名字-a2" {
		t.Fatalf("应用: %d %s", code, data)
	}
	if model(s1) != ref(a, "a2") || model(s2) != ref(a, "a2") || model(child.ID) != "a1" {
		t.Fatalf("顶层会话改了, 子会话不动: %q %q %q", model(s1), model(s2), model(child.ID))
	}
	if code, data := req("POST", target(b), map[string]string{"model": "b1"}); code != 200 || !strings.Contains(string(data), `"sessions":2`) {
		t.Fatalf("再应用别的供应商的模型: %d %s", code, data)
	}
	if model(s1) != ref(b, "b1") || model(child.ID) != "a1" {
		t.Fatalf("第二次应用: %q %q", model(s1), model(child.ID))
	}
	for _, p := range []int64{b, a} {
		if code, data := req("POST", target(p), map[string]string{"model": "dup"}); code != 200 || model(s1) != ref(p, "dup") {
			t.Fatalf("同一模型 id 应用自供应商 #%d: %d %s, 会话记下 %q", p, code, data, model(s1))
		}
	}
}

// 故障冷却中的模型随供应商列表报出原因与恢复时间; 手动恢复, 或在会话里选定它, 都解除冷却 (选了就真用它).
func TestAFaultedModelIsListedAndRecoveredByHandOrByPickingIt(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	req := moduleRequester(t, m)
	ctx := context.Background()
	code, data := req("POST", "/providers", map[string]any{"name": "A", "kind": "openai", "base_url": "http://127.0.0.1:1", "api_key": "k",
		"models": []map[string]any{{"id": "a1"}, {"id": "a2"}}})
	var p struct {
		ID int64 `json:"id"`
	}
	if code != 200 || json.Unmarshal(data, &p) != nil {
		t.Fatalf("配供应商: %d %s", code, data)
	}
	fail := func() { // a1 额度不足失败一次, 进入冷却
		m.models.Fallback(ctx, loop.Profile{Provider: p.ID, Model: "a1"}, &loop.FailedRequest{Err: errors.New("quota"), Cause: "billing"}, 0)
	}
	faults := func() map[string]struct {
		Cause string    `json:"cause"`
		Until time.Time `json:"until"`
	} {
		t.Helper()
		code, data := req("GET", "/providers", nil)
		var list []struct {
			Faults map[string]struct {
				Cause string    `json:"cause"`
				Until time.Time `json:"until"`
			} `json:"faults"`
		}
		if code != 200 || json.Unmarshal(data, &list) != nil || len(list) != 1 {
			t.Fatalf("供应商列表: %d %s", code, data)
		}
		return list[0].Faults
	}
	recoverURL := "/providers/" + itoa(p.ID) + "/recover"

	fail()
	if f := faults(); len(f) != 1 || f["a1"].Cause != "billing" || time.Until(f["a1"].Until) <= 0 {
		t.Fatalf("冷却中的 a1 报出原因与恢复时间: %+v", f)
	}
	if code, data := req("POST", recoverURL, map[string]string{"model": "a1"}); code != 200 || len(faults()) != 0 {
		t.Fatalf("手动恢复: %d %s, %+v", code, data, faults())
	}
	fail()
	sid := addSession(t, m, 7)
	if code, data := req("PATCH", "/sessions/"+itoa(sid), map[string]string{"model": itoa(p.ID) + ":a1"}); code != 200 || len(faults()) != 0 {
		t.Fatalf("在会话里选定 a1 即解除冷却: %d %s, %+v", code, data, faults())
	}
}

// 标题, 归档与翻页读历史真的接在模块上: 改标题与归档只限顶层会话, 归档后仍在列表里; 消息缺省取最近的一页.
func TestRenameArchiveAndMessagePagingAreWiredIntoTheModule(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	req := moduleRequester(t, m)
	ctx := context.Background()
	sid := addSession(t, m, 7)
	child := &session.Session{WorkspaceID: 7, ParentSessionID: &sid, Depth: 1, Role: "agent", Title: "子", Status: session.Stopped}
	if err := m.Store.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	target := "/sessions/" + itoa(sid)

	code, data := req("PATCH", target, map[string]string{"title": "  我的会话  "})
	var got session.Session
	_ = json.Unmarshal(data, &got)
	if code != 200 || got.Title != "我的会话" {
		t.Fatalf("改标题: %d %s", code, data)
	}
	if code, _ := req("PATCH", target, map[string]string{"title": " "}); code != 400 {
		t.Fatalf("空标题: %d", code)
	}
	if code, _ := req("PATCH", "/sessions/"+itoa(child.ID), map[string]string{"title": "x"}); code != 400 {
		t.Fatalf("子会话改标题: %d", code)
	}
	if code, _ := req("PATCH", "/sessions/"+itoa(child.ID), map[string]bool{"archived": true}); code != 400 {
		t.Fatalf("子会话归档: %d", code)
	}
	code, data = req("PATCH", target, map[string]bool{"archived": true})
	_ = json.Unmarshal(data, &got)
	if code != 200 || got.ArchivedAt == nil || !strings.Contains(string(data), `"archived_at"`) {
		t.Fatalf("归档: %d %s", code, data)
	}
	code, data = req("GET", "/sessions?workspace_id=7&top_level=true", nil)
	if code != 200 || !strings.Contains(string(data), `"archived_at"`) {
		t.Fatalf("归档的会话仍在列表里: %d %s", code, data)
	}
	code, data = req("PATCH", target, map[string]bool{"archived": false})
	if code != 200 || strings.Contains(string(data), `"archived_at"`) {
		t.Fatalf("取消归档: %d %s", code, data)
	}

	for seq := 0; seq < 30; seq++ {
		role := "user"
		if seq%2 == 1 {
			role = "assistant"
		}
		if err := m.Store.AppendMessage(ctx, &session.Message{SessionID: sid, Seq: seq, Role: role, Parts: json.RawMessage(`[{"type":"text","text":"x"}]`)}); err != nil {
			t.Fatal(err)
		}
	}
	seqs := func(query string) string {
		t.Helper()
		code, data := req("GET", "/sessions/"+itoa(sid)+"/messages"+query, nil)
		var page struct {
			Messages []struct {
				Seq int `json:"seq"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(data, &page)
		var out []string
		for _, x := range page.Messages {
			out = append(out, itoa(int64(x.Seq)))
		}
		if code != 200 {
			return "status " + itoa(int64(code))
		}
		return strings.Join(out, ",")
	}
	if got := seqs("?limit=3"); got != "27,28,29" {
		t.Fatalf("缺省取最近的一页: %s", got)
	}
	if got := seqs("?before=27&limit=3"); got != "24,25,26" {
		t.Fatalf("往前翻页: %s", got)
	}
	if got := seqs("?after=26&limit=2"); got != "27,28" {
		t.Fatalf("after 往后翻页: %s", got)
	}
	if got := seqs("?after=-1&limit=2"); got != "0,1" {
		t.Fatalf("after=-1 从头: %s", got)
	}
	if got := seqs("?before=0"); got != "" {
		t.Fatalf("前面没有了: %q", got)
	}
}
