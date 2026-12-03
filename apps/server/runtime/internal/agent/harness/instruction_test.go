package harness

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 插件 (经 Automator) 发来的 system / developer 输入按原 role 写进历史, 交给模型的请求里也是那个 role;
// 它们不是人的提问, 不过 UserPromptSubmit (这里的 hook 挡下一切人的输入).
func TestInstructionInputsKeepTheirRole(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var last []loop.Message
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		last = req.Messages
		mu.Unlock()
		return text("ok"), nil
	}}
	e := newEnv(t, db, m, mkRole("chat"))
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit,
		Handle: func(context.Context, hook.Input) (hook.Output, error) { return blockOut("不许"), nil }})
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "只在 demo.local 范围内工作", Kind: session.InputExternal, Sender: "flow", Role: "system"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "回答用中文", Kind: session.InputExternal, Sender: "flow", Role: "developer"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)

	msgs, err := e.h.History(ctx, s.ID, -1, 100)
	if err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, msg := range msgs {
		roles = append(roles, msg.Role+"/"+msg.Kind)
	}
	if want := "system/input assistant/ developer/input assistant/"; strings.Join(roles, " ") != want {
		t.Fatalf("历史 = %v, 想要 %s", roles, want)
	}
	// 输入的消息在历史里记输入的种类与投递方的标记 (控制台按它画成推送), 模型回复不记
	for _, msg := range msgs {
		external := strings.Contains(strings.ReplaceAll(string(msg.Meta), " ", ""), `"input":"external","sender":"flow"`)
		if external != (msg.Role != "assistant") {
			t.Fatalf("%s 的 meta = %s", msg.Role, msg.Meta)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(last) != 3 || last[0].Role != "system" || last[2].Role != "developer" || last[2].Parts[0].Text != "回答用中文" {
		t.Fatalf("请求里的指令保持原 role: %+v", last)
	}
}

// role 只能是 user, system, developer; 指令只有文字, 不带附件, 不能为空.
func TestSendRejectsBadInstructionInputs(t *testing.T) {
	db := openDB(t)
	e := newEnv(t, db, okModel("ok"), mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "x", Role: "tool"}); !errors.Is(err, ErrBadRole) {
		t.Fatalf("未知 role: %v", err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "x", Role: "system", Attachments: []string{"a.png"}}); !errors.Is(err, ErrBadRole) {
		t.Fatalf("指令带附件: %v", err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "  ", Role: "developer"}); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("空指令: %v", err)
	}
}
