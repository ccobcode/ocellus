package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// hostItem 是测试用的表单项: 一个主机, target 标识它.
var hostItem = json.RawMessage(`{"type":"object","properties":{"target":{"type":"string","minLength":1},"remark":{"type":"string"}},"required":["target"],"additionalProperties":false}`)

func formRole(name string, tools ...string) *role.Role {
	r := mkRole(name, tools...)
	r.Form = &role.Form{Item: hostItem, Key: "target"}
	return r
}

func toolNames(h *Harness, r *role.Role) []string {
	var out []string
	for _, rt := range h.roleTools(r, 1) {
		out = append(out, rt.def.Name)
	}
	return out
}

// FormAdd 与 FormDone 只给表单 Role 的会话: 别的 Role 显式写了也没有, ocellus.* 里也没有; FormAdd 的说明带上表单项的 schema 与 Key.
func TestFormToolsComeOnlyWithAFormRole(t *testing.T) {
	e := newEnv(t, openDB(t), okModel("ok"))
	form := toolNames(e.h, formRole("recon", "Read"))
	if !slices.Contains(form, "FormAdd") || !slices.Contains(form, "FormDone") || !slices.Contains(form, "Read") {
		t.Fatalf("表单 Role 带 FormAdd 与 FormDone: %v", form)
	}
	for _, r := range []*role.Role{mkRole("plain", "Read", "FormAdd", "FormDone"), mkRole("base", role.OcellusGroup)} {
		if names := toolNames(e.h, r); slices.Contains(names, "FormAdd") || slices.Contains(names, "FormDone") {
			t.Fatalf("%s 不是表单 Role, 不该有表单工具: %v", r.Name, names)
		}
	}
	for _, rt := range e.h.roleTools(formRole("recon"), 1) {
		if rt.def.Name == "FormAdd" && (!strings.Contains(rt.desc, `"minLength":1`) || !strings.Contains(rt.desc, "`target`")) {
			t.Fatalf("FormAdd 的说明要带表单项的 schema 与 Key: %s", rt.desc)
		}
	}
}

// 表单会话: FormAdd 逐项校验 (不合格的按下标退回, 其余照收), FormDone 之后这一轮自然结束, 不再调模型, 会话停下.
// 表单是历史里 FormAdd 的折叠: 收下的项按顺序, Key 相同的后一项替换前一项 (留在前一项的位置), 退回的项不在里面.
func TestFormDoneEndsTheSessionAndTheFormFoldsTheAdds(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	results := map[string]loop.Part{}
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		calls.Add(1)
		mu.Lock()
		for _, p := range req.Messages[len(req.Messages)-1].Parts {
			if p.Type == "tool_result" {
				results[p.ToolUseID] = p
			}
		}
		mu.Unlock()
		switch step {
		case 0:
			return call("a1", "FormAdd", `{"items":[{"target":"a.example","remark":"old"},{"target":"b.example"}]}`), nil
		case 1:
			return call("a2", "FormAdd", `{"items":[{"target":"c.example"},{"target":"a.example","remark":"new"},{"target":""},"d.example",{"remark":"no target"}]}`), nil
		case 2:
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "a3", Name: "FormAdd", Input: json.RawMessage(`{"items":[{"target":"e.example","extra":1}]}`)},
				{Type: "tool_call", ToolUseID: "d1", Name: "FormDone", Input: json.RawMessage(`{}`)},
			}}, nil
		}
		return text("a turn after FormDone"), nil
	}}
	e := newEnv(t, openDB(t), m, formRole("recon"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "recon", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 1)
	if n := calls.Load(); n != 3 {
		t.Fatalf("FormDone 之后不再调模型: 调了 %d 次\n%s", n, e.historyText(t, s.ID))
	}
	if got.EndReason != "natural" || got.Status != session.Stopped {
		t.Fatalf("FormDone 让这一轮自然结束, 会话停下: %+v", got)
	}

	mu.Lock()
	second := results["a2"]
	mu.Unlock()
	if !strings.Contains(second.Output, "Accepted 2 of 5") || !strings.Contains(second.Output, "items[2]") ||
		!strings.Contains(second.Output, "items[3]") || !strings.Contains(second.Output, "items[4]") || strings.Contains(second.Output, "items[1]") {
		t.Fatalf("退回的项按下标列出原因, 其余照收: %s", second.Output)
	}
	var shown struct {
		Accepted int `json:"accepted"`
		Rejected []struct {
			Index  int    `json:"index"`
			Reason string `json:"reason"`
		} `json:"rejected"`
	}
	if err := json.Unmarshal(second.Display, &shown); err != nil || shown.Accepted != 2 || len(shown.Rejected) != 3 ||
		shown.Rejected[0].Index != 2 || shown.Rejected[0].Reason == "" {
		t.Fatalf("FormAdd 的 display 记下收下几项与退回的下标: %s (%v)", second.Display, err)
	}

	f, err := e.h.Form(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, it := range f.Items {
		var v struct{ Target, Remark string }
		_ = json.Unmarshal(it, &v)
		targets = append(targets, v.Target+":"+v.Remark)
	}
	if want := []string{"a.example:new", "b.example:", "c.example:"}; !slices.Equal(targets, want) {
		t.Fatalf("表单按顺序折叠, Key 相同的替换前一项, 退回的不算: %v, 想要 %v", targets, want)
	}
	if f.Status != FormStatusDone || f.Key != "target" || string(f.Schema) != string(hostItem) || f.EndedAt == nil || f.Seq < 0 {
		t.Fatalf("FormDone 之后表单是 done, 带 Key, schema, 结束时间与游标: %+v", f)
	}
}

// 不是表单 Role 的会话没有表单.
func TestAPlainSessionHasNoForm(t *testing.T) {
	e := newEnv(t, openDB(t), okModel("ok"), mkRole("plain"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Form(context.Background(), s.ID); err == nil {
		t.Fatal("普通会话没有表单")
	}
}

// Alone: 同一工作空间里同一 Role 已有没停下的顶层会话时不建; 停下的, 别的工作空间的与别的 Role 的不算.
func TestAnAloneSessionRefusesASecondRunningOne(t *testing.T) {
	e := newEnv(t, openDB(t), okModel("ok"), formRole("recon"), mkRole("plain"))
	ctx := context.Background()
	running := &session.Session{WorkspaceID: 1, Role: "recon", Status: session.Running}
	if err := e.st.CreateSession(ctx, running); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "recon", Alone: true}); err == nil {
		t.Fatal("已有运行中的同 Role 会话: 不建")
	}
	for _, p := range []CreateParams{{WorkspaceID: 2, Role: "recon", Alone: true}, {WorkspaceID: 1, Role: "plain", Alone: true}} {
		if _, err := e.h.CreateSession(ctx, p); err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
	}
}

// Form.Validate 回调在 JSON Schema 通过后运行: 返回错误时拒绝该项并把错误原因回给模型, 合法项正常收下.
func TestFormValidateCallbackRejectsInvalidItems(t *testing.T) {
	r := formRole("validated")
	r.Form.Validate = func(_ context.Context, item json.RawMessage) error {
		var v struct {
			Target string `json:"target"`
		}
		if err := json.Unmarshal(item, &v); err != nil {
			return err
		}
		if strings.Contains(v.Target, "bad") {
			return context.DeadlineExceeded
		}
		return nil
	}
	var toolOut string
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		for _, p := range req.Messages[len(req.Messages)-1].Parts {
			if p.Type == "tool_result" && p.ToolUseID == "v1" {
				toolOut = p.Output
			}
		}
		if step == 0 {
			return call("v1", "FormAdd", `{"items":[{"target":"good.example"},{"target":"bad.example"}]}`), nil
		}
		return call("d1", "FormDone", `{}`), nil
	}}
	e := newEnv(t, openDB(t), m, r)
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "validated", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if !strings.Contains(toolOut, "Accepted 1 of 2") || !strings.Contains(toolOut, "items[1]") {
		t.Fatalf("expected custom Validate callback to reject items[1]: %s", toolOut)
	}
	f, err := e.h.Form(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 1 || !strings.Contains(string(f.Items[0]), "good.example") {
		t.Fatalf("expected only good.example kept, got %s", f.Items)
	}
}
