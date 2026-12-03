package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 写进库的错误文本都要清洗. 模型的错误什么内容都可能有 (NUL, 非法 UTF-8, 很长): StopFailure 事件的 reason 进 JSON 载荷,
// 一轮的结果文本进文本列 —— 都按清洗过的写, 这一轮照常收尾.
func TestAnAPIErrorWhoseTextHasNULAndBadUTF8StillEndsTheRound(t *testing.T) {
	db := openDB(t)
	nasty := "up\x00stream \xff\xfe " + strings.Repeat("长", 5000)
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) { return loop.Reply{}, errors.New(nasty) }}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	var evs []session.Event
	waitFor(t, "这一轮收了尾, StopFailure 事件写进了日志", func() bool {
		evs, _ = e.st.Events(ctx, 1000)
		for _, ev := range evs {
			if ev.SessionID == s.ID && ev.Kind == "StopFailure" {
				return true
			}
		}
		return false
	})
	for _, ev := range evs {
		if ev.SessionID == s.ID && ev.Kind == "StopFailure" {
			assertBasicEnd(t, "StopFailure 事件", ev.Payload, func(r string) bool {
				return strings.HasPrefix(r, "up") && !strings.ContainsRune(r, 0) && utf8.ValidString(r) && len(r) <= 2100
			})
		}
	}
	cur, err := e.h.Session(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.EndReason != "api_error" || strings.ContainsRune(e.reply(cur), 0) || !utf8.ValidString(e.reply(cur)) || len(e.reply(cur)) > 2100 {
		t.Fatalf("会话的结果文本要清洗过: end=%q result=%d 字节", cur.EndReason, len(e.reply(cur)))
	}
}

func TestNastyTextFromTheModelDoesNotBreakTheRound(t *testing.T) {
	for name, nasty := range nastyStrings {
		t.Run("回复文本/"+name, func(t *testing.T) {
			e := newNastyEnv(t, okModelWith(func(int) loop.Reply { return text("reply " + nasty) }), Config{}, nil, mkRole("chat"))
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			healthy(t, e, s, 1)
			if h := e.historyText(t, s.ID); !strings.Contains(h, "reply ") {
				t.Fatalf("回复没丢:\n%s", h)
			}
		})
	}
	for name, nasty := range nastyJSONStrings {
		t.Run("工具入参/"+name, func(t *testing.T) {
			input := `{"file_path":"/x","note":"` + nasty + `"}`
			m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
				if step == 0 && lastIsUserText(req, "go") {
					return call("c1", "Read", input), nil
				}
				return text("done"), nil
			}}
			e := newNastyEnv(t, m, Config{}, nil, mkRole("chat", "Read"))
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			healthy(t, e, s, 1)
			if h := e.historyText(t, s.ID); !strings.Contains(h, "file content") {
				t.Fatalf("工具照常跑了:\n%s", h)
			}
		})
	}
	for name, nasty := range nastyStrings {
		t.Run("工具输出/"+name, func(t *testing.T) {
			nastyTool := tool.Def{Name: "Nasty", Description: "n", ReadOnly: true,
				Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("out " + nasty) }}
			m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
				if step == 0 && lastIsUserText(req, "go") {
					return call("c1", "Nasty", `{}`), nil
				}
				return text("done"), nil
			}}
			e := newNastyEnv(t, m, Config{}, []tool.Def{nastyTool}, mkRole("chat", "Nasty"))
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			healthy(t, e, s, 1)
			if h := e.historyText(t, s.ID); !strings.Contains(h, "out ") {
				t.Fatalf("工具输出没丢:\n%s", h)
			}
		})
	}
}

func TestNastyHookTextDoesNotBreakTheRound(t *testing.T) {
	for name, nasty := range nastyStrings {
		// UserPromptSubmit 阻止, reason 带脏文本: 输入被阻止这一轮照常结束, 不会因为收尾事务被拒而反复触发 hook.
		t.Run("UserPromptSubmit的block reason/"+name, func(t *testing.T) {
			e := newNastyEnv(t, okModel("ok"), Config{}, nil, mkRole("chat"))
			var fired int
			e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
				fired++
				if fired == 1 {
					return blockOut("blocked " + nasty), nil
				}
				return hook.Output{}, nil
			}})
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			got := e.waitRoundsDone(t, s.ID, 1)
			if got.EndReason != "input_blocked" {
				t.Fatalf("输入被阻止的一轮正常结束: %+v", got)
			}
			if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "再来一条"}); err != nil {
				t.Fatal(err)
			}
			if got = e.waitRoundsDone(t, s.ID, 2); got.EndReason != "natural" || fired != 2 {
				t.Fatalf("队列继续往下走, hook 只触发了该触发的次数 (2): %+v fired=%d", got, fired)
			}
			dbHasNoNastyContent(t, e, s.ID)
		})
		// Stop hook 阻止自然结束, reason 带脏文本: 它作为继续跑的输入, 这一轮接着跑完.
		t.Run("Stop的block reason/"+name, func(t *testing.T) {
			e := newNastyEnv(t, okModel("ok"), Config{}, nil, mkRole("chat"))
			var fired int
			e.h.RegisterHook(hook.Hook{Name: "stop-block", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
				fired++
				if fired == 1 {
					return blockOut("keep going " + nasty), nil
				}
				return hook.Output{}, nil
			}})
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			healthy(t, e, s, 1)
		})
		for _, ev := range []hook.Event{hook.SessionStart, hook.UserPromptSubmit} {
			t.Run(fmt.Sprintf("%s的附加上下文/%s", ev, name), func(t *testing.T) {
				e := newNastyEnv(t, okModel("ok"), Config{}, nil, mkRole("chat"))
				e.h.RegisterHook(hook.Hook{Name: "ctx", Event: ev, Handle: func(context.Context, hook.Input) (hook.Output, error) {
					return contextOut(ev, "extra "+nasty), nil
				}})
				s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
				healthy(t, e, s, 1)
				if h := e.historyText(t, s.ID); !strings.Contains(h, "extra ") {
					t.Fatalf("附加上下文没丢:\n%s", h)
				}
			})
		}
		t.Run("SubagentStart的附加上下文/"+name, func(t *testing.T) {
			e := newNastyEnv(t, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
			e.h.RegisterHook(hook.Hook{Name: "ctx", Event: hook.SubagentStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
				return contextOut(hook.SubagentStart, "extra "+nasty), nil
			}})
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
			got := e.waitRoundsDone(t, s.ID, 1)
			if got.EndReason != "natural" || !strings.Contains(e.reply(got), "child result") {
				t.Fatalf("子会话照常跑完: %+v\n%s", got, e.historyText(t, s.ID))
			}
			kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
			if len(kids) != 1 || !strings.Contains(e.historyText(t, kids[0].ID), "extra ") {
				t.Fatalf("附加上下文给到了子会话: %d", len(kids))
			}
			dbHasNoNastyContent(t, e, kids[0].ID)
		})
	}
}
