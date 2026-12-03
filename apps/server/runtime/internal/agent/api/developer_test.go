package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// 开发者模式关着时, 专门看或改提示词的接口回 403: 会话透视 (连同它的上下文与账本), Role 的提示词分层, 模板的读, 存与复制, 以及开发者指令.
// 删模板不带出提示词, 照常转给插件. 开着时这些接口照常 (各自的行为见对应接口的测试).
func TestPromptEndpointsNeedDeveloperMode(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), layeredPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	layers := newHandler(t, Deps{Harness: hostPromptHarness{}, Catalog: cat, LookupWorkspace: workspaces(7)})
	editor := editorHandler(t, &templateEditor{}, newHandler(t, Deps{}))
	editor.Developer = false
	for _, c := range []struct {
		h                  *Handler
		method, path, body string
	}{
		{newHandler(t, Deps{}), "GET", "/sessions/1/meta", ""},
		{newHandler(t, Deps{}), "GET", "/sessions/1/context", ""},
		{layers, "GET", "/workspaces/7/roles/agent/prompt-layers", ""},
		{editor, "GET", "/automators/tp:flow/templates/a", ""},
		{editor, "POST", "/automators/tp:flow/templates", `{"from": "a"}`},
		{editor, "PUT", "/automators/tp:flow/templates/a", `{"label": "x"}`},
		{newHandler(t, Deps{Harness: &sendHarness{}}), "POST", "/sessions/1/input", `{"text": "x", "role": "developer"}`},
		{newHandler(t, Deps{Harness: &sendHarness{}}), "POST", "/sessions/1/input", `{"text": "x", "role": "system"}`},
	} {
		w := do(c.h, c.method, c.path, c.body)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"key":"developer.to`) {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	if w := do(editor, "DELETE", "/automators/tp:flow/templates/a", ""); w.Code != http.StatusOK {
		t.Errorf("删模板: %d %s", w.Code, w.Body.String())
	}
	s := &sendHarness{}
	if w := do(newHandler(t, Deps{Harness: s}), "POST", "/sessions/1/input", `{"text": "x"}`); w.Code != http.StatusAccepted || s.got.Text != "x" {
		t.Errorf("人的输入: %d %s", w.Code, w.Body.String())
	}
	layers.Developer = true
	if w := do(layers, "GET", "/workspaces/7/roles/agent/prompt-layers", ""); w.Code != http.StatusOK {
		t.Errorf("开发者模式下的提示词分层: %d %s", w.Code, w.Body.String())
	}
}

// promptTeam 是专家带着叠加提示词的团队端口.
func promptTeam() *automator.TeamPort {
	roster := func() automator.TeamTemplates {
		return automator.TeamTemplates{
			Functions: []automator.TeamFunction{{ID: "planner", Label: "planner"}},
			Templates: []automator.TeamTemplate{{ID: "a", Label: "通用团队", Roles: []automator.TeamRole{
				{Name: "tp:planner", Function: "planner", Description: "派发任务", Lifecycle: "resident", Prompt: "SECRET-EXPERT-PROMPT"},
			}}},
		}
	}
	return &automator.TeamPort{
		Templates: func(context.Context) (*automator.TeamTemplates, error) {
			out := roster()
			return &out, nil
		},
	}
}

// failedRequestHarness 给出一条带请求原文 (里面有系统提示词) 的失败请求.
type failedRequestHarness struct{ harnessAPI }

func (failedRequestHarness) FailedRequest(context.Context, int64) (*harness.FailedRequest, error) {
	return &harness.FailedRequest{ID: 1, RequestBody: `{"system":"SECRET-SYSTEM-PROMPT"}`, ResponseBody: `{"error":"overloaded"}`}, nil
}

// 顺带返回提示词的接口照常回答, 开发者模式关着时去掉提示词原文: Role 列表的 prompt, 模板与工作空间团队里专家的叠加提示词,
// 失败请求的请求原文; 开着时照原样给.
func TestSharedEndpointsDropPromptsOutsideDeveloperMode(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := automator.NewEngine(nil, nil, automator.Automator{ID: "tp:flow", Name: "Flow", Team: promptTeam()})
	if err != nil {
		t.Fatal(err)
	}
	for _, developer := range []bool{false, true} {
		h := newHandler(t, Deps{Catalog: cat, Harness: roleHarness{}, Engine: eng, LookupWorkspace: workspaces(7), Developer: developer})
		f := newHandler(t, Deps{Harness: failedRequestHarness{}, Developer: developer})
		for _, c := range []struct {
			h      *Handler
			path   string
			secret string
		}{
			{h, "/roles", "I work"},
			{h, "/automators/tp:flow/templates", "SECRET-EXPERT-PROMPT"},
			{f, "/failed-requests/1", "SECRET-SYSTEM-PROMPT"},
		} {
			w := do(c.h, "GET", c.path, "")
			if w.Code != http.StatusOK {
				t.Fatalf("developer=%v %s: %d %s", developer, c.path, w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), c.secret) != developer {
				t.Errorf("developer=%v %s: %s", developer, c.path, w.Body.String())
			}
		}
		if w := do(f, "GET", "/failed-requests/1", ""); !strings.Contains(w.Body.String(), "overloaded") {
			t.Errorf("developer=%v: 响应原文照给: %s", developer, w.Body.String())
		}
	}
}
