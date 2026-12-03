package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// ---- 提示词分层 ----

// layeredPlugin 是登记了提示词分层的测试插件 tp: Role planner 与 ops-planner; planner 的分层插件答不上来.
type layeredPlugin struct{}

func (layeredPlugin) ID() string { return "tp" }
func (layeredPlugin) Register(r *plugin.Registrar) error {
	r.SetPrompt("项目数据说明")
	r.AddRole(role.Role{Name: "planner", Prompt: "p"})
	r.AddRole(role.Role{Name: "ops-planner", Prompt: "p"})
	r.SetRoleLayers(func(_ context.Context, workspaceID int64, template, name string) ([]contrib.PromptLayer, error) {
		if name == "tp:planner" {
			return nil, errors.New("插件挂了")
		}
		text := fmt.Sprintf("%s@%d", name, workspaceID)
		if template != "" {
			text += "|" + template
		}
		return []contrib.PromptLayer{
			{Key: "function", Title: "职能", Source: "prompts/planner.md", Text: text},
			{Key: "expert", Title: "专家领域", Source: "templates/ops/ops-planner.overlay.md", Text: "叠加", Tools: []string{"Read", "tp.*"}},
		}, nil
	})
	return nil
}

// hostPromptHarness 给出宿主的一节.
type hostPromptHarness struct{ harnessAPI }

func (hostPromptHarness) CorePrompt(r *role.Role) string {
	return fmt.Sprintf("# Core\n%s", r.Name)
}

// 提示词分层: 宿主的一节 (core) 在前, 取法同每一轮; 插件的 Role 接上插件那一节里插件给的职能与专家领域, 标题前写上这一节的名字
// (路径里的 Role 名可以编码); 普通会话同样带插件公共说明. Role 不存在, 工作空间不存在 404; 插件答不上来 502.
func TestPromptLayersStackTheHostsAndThePluginsLayers(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), layeredPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Harness: hostPromptHarness{}, Catalog: cat, LookupWorkspace: workspaces(7), Developer: true})
	w := do(h, "GET", "/workspaces/7/roles/tp%3Aops-planner/prompt-layers", "")
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	layers := data[[]contrib.PromptLayer](t, w)
	keys := make([]string, len(layers))
	for i, l := range layers {
		keys[i] = l.Key
	}
	if strings.Join(keys, ",") != "core,common:tp,function,expert" {
		t.Fatalf("公共说明在团队契约之前: %v", keys)
	}
	core, common, fn, expert := layers[0], layers[1], layers[2], layers[3]
	if common.Title != "Plugins.tp" || common.Text != "项目数据说明" || common.Editable || common.Source != "tp:manifest.agent.prompt" || common.EditHint != "" {
		t.Errorf("公共说明: %+v", common)
	}
	if core.Title != "Core" || core.Text != "# Core\ntp:ops-planner" || !core.Editable || core.Source != "" || core.EditHint != "" {
		t.Errorf("宿主一节: %+v", core)
	}
	if fn.Title != "Plugins.tp · 职能" || expert.Title != "Plugins.tp · 专家领域" {
		t.Errorf("插件的层标题前写上插件一节的名字: %q %q", fn.Title, expert.Title)
	}
	if fn.Text != "tp:ops-planner@7" || expert.Text != "叠加" || strings.Join(expert.Tools, ",") != "Read,tp.*" {
		t.Errorf("插件给的两层带着完整的 Role 名与工作空间: %+v %+v", fn, expert)
	}
	if strings.Count(w.Body.String(), `"tools"`) != 1 {
		t.Errorf("没有声明工具的层不写 tools: %s", w.Body.String())
	}

	w = do(h, "GET", "/workspaces/7/roles/agent/prompt-layers", "")
	layers = data[[]contrib.PromptLayer](t, w)
	if w.Code != http.StatusOK || len(layers) != 2 || layers[0].Text != "# Core\nagent" || layers[1].Key != "common:tp" || layers[1].Text != common.Text {
		t.Fatalf("agent 同样带公共说明: %d %s", w.Code, w.Body.String())
	}
	for target, want := range map[string]int{
		"/workspaces/7/roles/tp:nope/prompt-layers":    http.StatusNotFound,
		"/workspaces/8/roles/agent/prompt-layers":      http.StatusNotFound,
		"/workspaces/x/roles/agent/prompt-layers":      http.StatusBadRequest,
		"/workspaces/7/roles/tp:planner/prompt-layers": http.StatusBadGateway,
	} {
		if w := do(h, "GET", target, ""); w.Code != want {
			t.Errorf("%s: %d %s", target, w.Code, w.Body.String())
		}
	}
}

// ---- 团队模板 ----

// apiTeam 是测试用的团队模板端口: err 不为空时调用报它.
type apiTeam struct {
	err error
}

func (f *apiTeam) roster() automator.TeamTemplates {
	return automator.TeamTemplates{
		Functions: []automator.TeamFunction{{ID: "planner", Label: "planner", Hint: "派发"}},
		Templates: []automator.TeamTemplate{
			{ID: "a", Label: "通用团队", Description: "说明", Roles: []automator.TeamRole{{Name: "tp:planner", Function: "planner", Description: "派发任务", Lifecycle: "resident"}}},
			{ID: "b", Label: "运维团队", Roles: []automator.TeamRole{{Name: "tp:ops-planner", Function: "planner", Lifecycle: "resident"}}},
		},
	}
}

func (f *apiTeam) port() *automator.TeamPort {
	return &automator.TeamPort{
		Templates: func(context.Context) (*automator.TeamTemplates, error) {
			out := f.roster()
			return &out, f.err
		},
	}
}

// 团队模板的接口: 全局的 Automator 列表带 team (不要工作空间); 读可选模板. Automator 的完整 id 在路径里可以编码.
// 不支持团队模板或没有这个 Automator 404, 插件答不上来 502.
func TestTeamRoutes(t *testing.T) {
	team := &apiTeam{}
	eng, err := automator.NewEngine(nil, nil,
		automator.Automator{ID: "tp:flow", Name: "Flow", Roles: []string{"tp:planner", "tp:ops-planner"}, Team: team.port()},
		automator.Automator{ID: "tp:plain", Name: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	eng.LookupWorkspace = workspaces(9, 7)
	h := newHandler(t, Deps{Engine: eng})

	w := do(h, "GET", "/automators", "")
	infos := data[[]automator.AutomatorInfo](t, w)
	if w.Code != http.StatusOK || len(infos) != 2 || infos[0].ID != "tp:flow" || !infos[0].Team || infos[1].Team || infos[0].Plugin != "tp" {
		t.Fatalf("Automator 列表: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"team":false`) {
		t.Errorf("不支持团队模板的写 team: false: %s", w.Body.String())
	}

	w = do(h, "GET", "/automators/tp%3Aflow/templates", "")
	tpl := data[automator.TeamTemplates](t, w)
	if w.Code != http.StatusOK || len(tpl.Templates) != 2 || tpl.Templates[0].Roles[0].Lifecycle != "resident" || tpl.Functions[0].Hint != "派发" {
		t.Fatalf("可选的模板: %d %s", w.Code, w.Body.String())
	}

	for _, c := range []struct {
		method, target, body string
		want                 int
		says                 string
	}{
		{"GET", "/automators/tp:plain/templates", "", http.StatusNotFound, `"key":"automator.noTeam"`},
		{"GET", "/automators/tp:nope/templates", "", http.StatusNotFound, `"key":"automator.notFound"`},
	} {
		if w := do(h, c.method, c.target, c.body); w.Code != c.want || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s %s %s: %d %s", c.method, c.target, c.body, w.Code, w.Body.String())
		}
	}
	team.err = errors.New("插件挂了")
	if w := do(h, "GET", "/automators/tp:flow/templates", ""); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "插件挂了") {
		t.Errorf("插件答不上来: %d %s", w.Code, w.Body.String())
	}
}

// ---- 编辑团队模板 ----

// editCall 是编辑模板的一次插件调用: op 与 JSON 编码后的参数.
type editCall struct{ op, params string }

// templateEditor 是测试用的编辑模板端口: 记下每次调用, 回答由 answer 给 (为空时回 {"op": op}).
type templateEditor struct {
	calls  []editCall
	answer func(op string, params map[string]any) (json.RawMessage, error)
}

func (f *templateEditor) edit(_ context.Context, op string, params map[string]any) (json.RawMessage, error) {
	raw, _ := json.Marshal(params)
	f.calls = append(f.calls, editCall{op, string(raw)})
	if f.answer != nil {
		return f.answer(op, params)
	}
	return json.RawMessage(`{"op":"` + op + `"}`), nil
}

// editorHandler 是接着编辑模板端口的 Handler: Automator tp:flow 能编辑模板, tp:fixed 有团队模板但不能编辑, tp:plain 没有团队模板.
func editorHandler(t *testing.T, f *templateEditor, h *Handler) *Handler {
	t.Helper()
	team := &apiTeam{}
	port := team.port()
	port.Edit = f.edit
	eng, err := automator.NewEngine(nil, nil,
		automator.Automator{ID: "tp:flow", Name: "Flow", Team: port},
		automator.Automator{ID: "tp:fixed", Name: "Fixed", Team: team.port()},
		automator.Automator{ID: "tp:plain", Name: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	h.Engine = eng
	h.Developer = true
	return h
}

// 编辑模板的接口把请求转成插件的 team.template.*, 回答原样回给控制台: 读一个 (get), 新建 (请求体带非空的 from 时复制, 否则存为新模板,
// 201), 改 (请求体的 id 换成路径里的), 删. Automator 的完整 id 在路径里可以编码.
func TestTeamTemplateRoutesForwardToThePlugin(t *testing.T) {
	f := &templateEditor{}
	h := editorHandler(t, f, newHandler(t, Deps{}))
	for _, c := range []struct {
		method, target, body string
		want                 int
		call                 editCall
	}{
		{"GET", "/automators/tp%3Aflow/templates/a", "", http.StatusOK, editCall{"get", `{"template":"a"}`}},
		{"POST", "/automators/tp:flow/templates", `{"id": "n", "label": "新团", "roles": []}`, http.StatusCreated,
			editCall{"save", `{"create":true,"template":{"id":"n","label":"新团","roles":[]}}`}},
		{"POST", "/automators/tp:flow/templates", `{"from": "a", "label": "副本"}`, http.StatusCreated, editCall{"copy", `{"from":"a","label":"副本"}`}},
		{"POST", "/automators/tp:flow/templates", `{"from": "a"}`, http.StatusCreated, editCall{"copy", `{"from":"a"}`}},
		{"POST", "/automators/tp:flow/templates", `{"from": "", "label": "L"}`, http.StatusCreated, editCall{"save", `{"create":true,"template":{"from":"","label":"L"}}`}},
		{"PUT", "/automators/tp:flow/templates/a", `{"id": "zzz", "label": "改名"}`, http.StatusOK, editCall{"save", `{"create":false,"template":{"id":"a","label":"改名"}}`}},
		{"PUT", "/automators/tp:flow/templates/a", `{}`, http.StatusOK, editCall{"save", `{"create":false,"template":{"id":"a"}}`}},
		{"DELETE", "/automators/tp:flow/templates/a", "", http.StatusOK, editCall{"delete", `{"template":"a"}`}},
	} {
		f.calls = nil
		w := do(h, c.method, c.target, c.body)
		want := fmt.Sprintf(`{"code":%d,"message":"success","data":{"op":"%s"}}`, c.want, c.call.op)
		if w.Code != c.want || strings.TrimSpace(w.Body.String()) != want || len(f.calls) != 1 || f.calls[0] != c.call {
			t.Errorf("%s %s %s: %d %s, 调了 %+v", c.method, c.target, c.body, w.Code, w.Body.String(), f.calls)
		}
	}
}

// 编辑模板的错误: 插件的错误带着 400, 404, 409 时照它回答, 说明用插件的; 带别的状态码 (如 502) 或没带时 502. Automator 不存在, 没有团队模板,
// 不能编辑模板时 404; 请求体不是 JSON 对象 400, 不调插件.
func TestTeamTemplateRoutesAnswerWithThePluginsStatus(t *testing.T) {
	var pluginErr error
	f := &templateEditor{answer: func(string, map[string]any) (json.RawMessage, error) { return nil, pluginErr }}
	h := editorHandler(t, f, newHandler(t, Deps{}))
	for _, c := range []struct {
		err  error
		want int
		says string
	}{
		{&contrib.CallError{Message: "专家团写错了", Code: 400}, http.StatusBadRequest, `"message":"专家团写错了"`},
		{&contrib.CallError{Message: "没有名为 z 的专家团", Code: 404}, http.StatusNotFound, `"message":"没有名为 z 的专家团"`},
		{&contrib.CallError{Message: "随插件发布, 只读", Code: 409}, http.StatusConflict, `"message":"随插件发布, 只读"`},
		{&contrib.CallError{Message: "起草失败", Code: 502}, http.StatusBadGateway, "起草失败"},
		{&contrib.CallError{Message: "插件挂了"}, http.StatusBadGateway, "插件挂了"},
		{errors.New("插件 tp 已卸载"), http.StatusBadGateway, "已卸载"},
	} {
		pluginErr = c.err
		for _, r := range []struct{ method, target, body string }{
			{"GET", "/automators/tp:flow/templates/z", ""},
			{"POST", "/automators/tp:flow/templates", `{"id": "z"}`},
			{"PUT", "/automators/tp:flow/templates/z", `{}`},
			{"DELETE", "/automators/tp:flow/templates/z", ""},
		} {
			if w := do(h, r.method, r.target, r.body); w.Code != c.want || !strings.Contains(w.Body.String(), c.says) {
				t.Errorf("%v: %s %s: %d %s", c.err, r.method, r.target, w.Code, w.Body.String())
			}
		}
	}
	f.calls = nil
	for _, c := range []struct {
		h                    *Handler
		method, target, body string
		want                 int
	}{
		{h, "GET", "/automators/tp:nope/templates/a", "", http.StatusNotFound},
		{h, "DELETE", "/automators/tp:plain/templates/a", "", http.StatusNotFound},
		{h, "PUT", "/automators/tp:fixed/templates/a", `{}`, http.StatusNotFound},
		{h, "POST", "/automators/tp:flow/templates", `[]`, http.StatusBadRequest},
		{h, "POST", "/automators/tp:flow/templates", `null`, http.StatusBadRequest},
		{h, "PUT", "/automators/tp:flow/templates/a", `{`, http.StatusBadRequest},
	} {
		if w := do(c.h, c.method, c.target, c.body); w.Code != c.want {
			t.Errorf("%s %s %s: %d %s", c.method, c.target, c.body, w.Code, w.Body.String())
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("不合法的请求也调了插件: %+v", f.calls)
	}
}
