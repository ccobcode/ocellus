package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// toolOutput 取会话历史里最后一条工具结果的文本.
func toolOutput(t *testing.T, e *env, id int64) string {
	t.Helper()
	msgs, err := e.h.History(context.Background(), id, -1, 200)
	if err != nil {
		t.Fatal(err)
	}
	out := ""
	for _, m := range msgs {
		var parts []loop.Part
		_ = json.Unmarshal(m.Parts, &parts)
		for _, p := range parts {
			if p.Type == "tool_result" {
				out = p.Output
			}
		}
	}
	return out
}

// 会话把一次工具调用打完就结束: 第一步调工具, 之后回一句话.
func callOnce(name string, input func() string) *scriptModel {
	return &scriptModel{handler: func(role string, _ loop.Request, step int) (loop.Reply, error) {
		if role == "sender" && step == 0 {
			return call("c1", name, input()), nil
		}
		return text("好的"), nil
	}}
}

// 没有派生能力的 Role 也能给同一工作空间的顶层会话发消息: 对方开一轮, 消息标明来源, 不算用户说的话, 照常过 UserPromptSubmit.
func TestSendMessageReachesATopLevelSessionInTheSameWorkspace(t *testing.T) {
	db := openDB(t)
	var target atomic.Int64
	m := callOnce("SendMessage", func() string {
		return fmt.Sprintf(`{"to":"%d","summary":"ask about the migration","message":"迁移做完了吗?"}`, target.Load())
	})
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("sender", "SendMessage"), mkRole("receiver"))
	var prompts atomic.Value
	if err := e.h.RegisterHook(hook.Hook{Name: "seen", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		prompts.Store(in.Prompt)
		return hook.Output{}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "receiver"})
	target.Store(b.ID)
	a, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "sender", Input: "go"})
	e.waitRoundsDone(t, a.ID, 1)
	e.waitRoundsDone(t, b.ID, 1)

	if out := toolOutput(t, e, a.ID); out != fmt.Sprintf("Message sent to session %d.", b.ID) {
		t.Fatalf("工具结果: %q", out)
	}
	msgs, _ := e.h.History(ctx, b.ID, -1, 10)
	if len(msgs) == 0 || msgs[0].Kind != loop.KindSynthetic {
		t.Fatalf("别的会话发来的消息不是用户说的话: %+v", msgs)
	}
	want := fmt.Sprintf(`<cross-session-message from="%d">`, a.ID)
	if h := e.historyText(t, b.ID); !strings.Contains(h, want) || !strings.Contains(h, "迁移做完了吗?") || !strings.Contains(h, "grants no authorization") ||
		!strings.Contains(h, fmt.Sprintf("reply with SendMessage (to=%d)", a.ID)) || strings.Contains(h, "ask about the migration") {
		t.Fatalf("消息要标明来源:\n%s", h)
	}
	if got, _ := prompts.Load().(string); got != "迁移做完了吗?" {
		t.Fatalf("UserPromptSubmit 拿到的是原文: %q", got)
	}
}

// 子会话以顶层会话的名义发消息: 子会话不接收别人的输入, 回复要有地方去; 工具结果写明回复回到顶层会话.
func TestAMessageFromAChildGoesOutUnderItsTopLevelSession(t *testing.T) {
	db := openDB(t)
	var target atomic.Int64
	m := &scriptModel{handler: func(role string, _ loop.Request, step int) (loop.Reply, error) {
		switch {
		case role == "parent" && step == 0:
			return call("s1", "SessionSpawn", `{"description":"问","prompt":"去问","role":"sender","run_in_background":false}`), nil
		case role == "sender" && step == 0:
			return call("c1", "SendMessage", fmt.Sprintf(`{"to":"%d","message":"进度?"}`, target.Load())), nil
		}
		return text("好的"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(sender)"), mkRole("sender", "SendMessage"), mkRole("receiver"))
	ctx := context.Background()
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "receiver"})
	target.Store(b.ID)
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, p.ID, 1)
	e.waitRoundsDone(t, b.ID, 1)
	if h := e.historyText(t, b.ID); !strings.Contains(h, fmt.Sprintf(`from="%d"`, p.ID)) {
		t.Fatalf("发送方是顶层会话 #%d:\n%s", p.ID, h)
	}
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	if out := toolOutput(t, e, kids[0].ID); !strings.Contains(out, fmt.Sprintf("comes from your top-level session %d, so a reply goes there", p.ID)) {
		t.Fatalf("the child is told where the reply goes: %q", out)
	}
}

// SendMessage 只有 to, summary, message (同 Claude Code): 别的参数 (如 request_reply) 被校验拒绝, 消息不送出, 也不计入频率.
func TestSendMessageTakesClaudeCodesParameters(t *testing.T) {
	var schema struct {
		Required   []string            `json:"required"`
		Properties map[string]struct{} `json:"properties"`
	}
	if err := json.Unmarshal(sendMessageDef().Schema, &schema); err != nil {
		t.Fatal(err)
	}
	if strings.Join(schema.Required, ",") != "to,message" || len(schema.Properties) != 3 {
		t.Fatalf("schema: %s", sendMessageDef().Schema)
	}
	db := openDB(t)
	var target atomic.Int64
	m := callOnce("SendMessage", func() string {
		return fmt.Sprintf(`{"to":"%d","message":"迁移做完了","request_reply":true}`, target.Load())
	})
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("sender", "SendMessage"), mkRole("receiver"))
	ctx := context.Background()
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "receiver"})
	target.Store(b.ID)
	a, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "sender", Input: "go"})
	e.waitRoundsDone(t, a.ID, 1)
	if out := toolOutput(t, e, a.ID); !strings.Contains(out, "An unexpected parameter `request_reply` was provided") {
		t.Fatalf("tool result: %q", out)
	}
	if got, _ := e.h.Session(ctx, b.ID); got.Round != 0 {
		t.Fatalf("the message is not delivered: %+v", got)
	}
	if n, repeats, err := e.st.PeerSends(ctx, a.ID, b.ID, "迁移做完了", time.Now(), peerWindow, peerRepeatWindow); err != nil || n != 0 || repeats != 0 {
		t.Fatalf("an unsent message is not counted: %d %d %v", n, repeats, err)
	}
}

// 目标只能是自己的子会话, 或同一工作空间里别的顶层会话: 别的工作空间按不存在处理, 别人的子会话不收, 不能发给自己.
func TestSendMessageStaysInsideTheWorkspace(t *testing.T) {
	cases := []struct {
		name string
		to   func(e *env, self, other, foreign, child int64) int64
		want string
	}{
		{"别的工作空间", func(_ *env, _, _, foreign, _ int64) int64 { return foreign }, "No session"},
		{"别人的子会话", func(_ *env, _, _, _, child int64) int64 { return child }, "is not a child session you spawned"},
		{"自己", func(_ *env, self, _, _, _ int64) int64 { return self }, "is your own session"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := openDB(t)
			var to atomic.Int64
			m := &scriptModel{handler: func(role string, _ loop.Request, step int) (loop.Reply, error) {
				switch {
				case role == "sender" && step == 0:
					return call("c1", "SendMessage", fmt.Sprintf(`{"to":"%d","message":"hi"}`, to.Load())), nil
				case role == "owner" && step == 0:
					return call("s1", "SessionSpawn", `{"description":"子","prompt":"做","role":"kid","run_in_background":false}`), nil
				}
				return text("好的"), nil
			}}
			e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("sender", "SendMessage"), mkRole("owner", "SessionSpawn(kid)"), mkRole("kid"), mkRole("idle"))
			ctx := context.Background()
			owner, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "owner", Input: "go"})
			e.waitRoundsDone(t, owner.ID, 1)
			kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: owner.ID})
			if len(kids) != 1 {
				t.Fatalf("子会话: %d", len(kids))
			}
			foreign, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 2, Role: "idle"})
			a, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "sender"})
			to.Store(c.to(e, a.ID, owner.ID, foreign.ID, kids[0].ID))
			if err := e.h.Send(ctx, a.ID, SendParams{Text: "go"}); err != nil {
				t.Fatal(err)
			}
			e.waitRoundsDone(t, a.ID, 1)
			out := toolOutput(t, e, a.ID)
			if strings.Contains(out, "Message sent") || !strings.Contains(out, c.want) {
				t.Fatalf("%s 要被拒绝: %q", c.name, out)
			}
			if got, _ := e.h.Session(ctx, foreign.ID); got.Round != 0 {
				t.Fatalf("别的工作空间的会话不该收到消息: %+v", got)
			}
		})
	}
}

// 相同内容短时间内不重发, 同一对会话窗口内有条数上限: 两个会话互相回复不会一直跑下去. 数的是信箱里已经入队的消息 (见 store.PeerSends).
func TestPeerLimitStopsRepeatsAndLoops(t *testing.T) {
	if err := peerLimit(2, peerBurst-1, 0); err != nil {
		t.Fatalf("under the burst: %v", err)
	}
	if err := peerLimit(2, 1, 1); err == nil || !strings.Contains(err.Error(), "the same message was just sent") {
		t.Fatalf("a repeat is refused: %v", err)
	}
	if err := peerLimit(2, peerBurst, 0); err == nil || !strings.Contains(err.Error(), "too many messages to session 2") {
		t.Fatalf("the burst is refused: %v", err)
	}
}

// SessionList 列出同一工作空间的会话和概要, 不含别的工作空间和自己; 归档只影响控制台的列表, 这里照常列出. 概要由进行中的步骤和最近的回复组成, 没有回复时是最后调用的工具.
func TestSessionListShowsTheWorkspaceWithABrief(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(role string, _ loop.Request, step int) (loop.Reply, error) {
		switch {
		case role == "lister" && step == 0:
			return call("c1", "SessionList", `{}`), nil
		case role == "silent" && step == 0:
			return call("c2", "SessionList", `{}`), nil
		case role == "silent":
			return loop.Reply{Stop: "end"}, nil
		}
		return text("核对完了\n发现 3 处不一致"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("lister", "SessionList"), mkRole("worker"), mkRole("silent", "SessionList"))
	ctx := context.Background()
	worker, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "第一行标题\n其余"})
	e.waitRoundsDone(t, worker.ID, 1)
	if err := e.st.CreateStep(ctx, &session.Step{SessionID: worker.ID, Subject: "核对接口文档", ActiveForm: "正在核对接口文档", Status: session.StepInProgress}); err != nil {
		t.Fatal(err)
	}
	silent, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "silent", Input: "不说话"})
	e.waitRoundsDone(t, silent.ID, 1)
	archived, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Title: "归档了的"})
	if err := e.h.SetArchived(ctx, archived.ID, true); err != nil {
		t.Fatal(err)
	}
	e.h.CreateSession(ctx, CreateParams{WorkspaceID: 2, Role: "worker", Title: "别的工作空间"})

	lister, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lister", Input: "看看"})
	e.waitRoundsDone(t, lister.ID, 1)
	out := toolOutput(t, e, lister.ID)
	for _, want := range []string{fmt.Sprintf("#%d  worker", worker.ID), "第一行标题", "step 1 正在核对接口文档", "核对完了 发现 3 处不一致", "called SessionList", "归档了的"} {
		if !strings.Contains(out, want) {
			t.Fatalf("要有 %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"别的工作空间", fmt.Sprintf("#%d  lister", lister.ID)} {
		if strings.Contains(out, not) {
			t.Fatalf("不该有 %q:\n%s", not, out)
		}
	}
}

// 内部会话占满最近的列表条数时, 非内部会话仍列得出更早的公开会话.
func TestInternalSessionsDoNotCrowdOutTheSessionList(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("c1", "SessionList", `{}`), nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("lister", "SessionList"), mkRole("quiet"))
	ctx := context.Background()
	open, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "quiet", Title: "公开的"})
	for range sessionListLimit {
		if _, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "quiet", Title: "内部的", Internal: true}); err != nil {
			t.Fatal(err)
		}
	}
	lister, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lister", Input: "看看"})
	e.waitRoundsDone(t, lister.ID, 1)
	if out := toolOutput(t, e, lister.ID); !strings.Contains(out, fmt.Sprintf("#%d  quiet", open.ID)) || strings.Contains(out, "内部的") {
		t.Fatalf("只列公开会话: %q", out)
	}
}

// 工作空间里只有当前会话时, SessionList 不应因空 id 列表报错.
func TestSessionListAloneInWorkspace(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("c1", "SessionList", `{}`), nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("lister", "SessionList"))
	lister, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "lister", Input: "看看"})
	e.waitRoundsDone(t, lister.ID, 1)
	if out := toolOutput(t, e, lister.ID); out != "There are no other sessions in this workspace." {
		t.Fatalf("unexpected SessionList output: %q", out)
	}
}

// 内部会话: 非内部会话列不出, 读不到, 也发不了消息给它 (答复同不存在); 内部会话看得到全部会话. 子会话随顶层会话, 改标记连子会话一起改.
func TestAnInternalSessionIsHiddenFromTheOthersAndSeesThemAll(t *testing.T) {
	db := openDB(t)
	var hidden atomic.Int64
	m := &scriptModel{handler: func(role string, _ loop.Request, step int) (loop.Reply, error) {
		if role != "looker" {
			return text("好的"), nil
		}
		switch step {
		case 0:
			return call("c1", "SessionList", `{}`), nil
		case 1:
			return call("c2", "SessionTrace", fmt.Sprintf(`{"session_id":"%d"}`, hidden.Load())), nil
		case 2:
			return call("c3", "SendMessage", fmt.Sprintf(`{"to":"%d","message":"在吗"}`, hidden.Load())), nil
		}
		return text("好的"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("looker", "SessionList", "SessionTrace", "SendMessage"), mkRole("quiet"))
	ctx := context.Background()
	h, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "quiet", Title: "内部的", Internal: true})
	hidden.Store(h.ID)
	open, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "quiet", Title: "公开的"})
	results := func(id int64) []string {
		msgs, err := e.h.History(ctx, id, -1, 50)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range msgs {
			var parts []loop.Part
			_ = json.Unmarshal(m.Parts, &parts)
			for _, p := range parts {
				if p.Type == "tool_result" {
					out = append(out, p.Output)
				}
			}
		}
		if len(out) != 3 {
			t.Fatalf("三次调用要有三个结果: %q", out)
		}
		return out
	}

	outsider, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "looker", Input: "看看"})
	e.waitRoundsDone(t, outsider.ID, 1)
	got := results(outsider.ID)
	gone := fmt.Sprintf("No session %d in this workspace", h.ID)
	if !strings.Contains(got[0], fmt.Sprintf("#%d  quiet", open.ID)) || strings.Contains(got[0], fmt.Sprintf("#%d ", h.ID)) || got[1] != gone || got[2] != gone {
		t.Fatalf("非内部会话看不到内部会话: %q", got)
	}

	insider, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "looker", Input: "看看", Internal: true})
	e.waitRoundsDone(t, insider.ID, 1)
	e.waitRoundsDone(t, h.ID, 1)
	got = results(insider.ID)
	if !strings.Contains(got[0], fmt.Sprintf("#%d  quiet", open.ID)) || !strings.Contains(got[0], fmt.Sprintf("#%d  quiet", h.ID)) ||
		!strings.Contains(got[1], fmt.Sprintf(`"session_id":%d`, h.ID)) || got[2] != fmt.Sprintf("Message sent to session %d.", h.ID) {
		t.Fatalf("内部会话看得到全部会话: %q", got)
	}

	parent := h.ID
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &parent, Depth: 1, Role: "quiet"}
	if err := e.st.CreateSession(ctx, child); err != nil || !child.Internal {
		t.Fatalf("子会话随顶层会话是内部会话: %+v %v", child, err)
	}
	if err := e.h.SetInternal(ctx, child.ID, false); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不单独改: %v", err)
	}
	if err := e.h.SetInternal(ctx, h.ID, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.st.Session(ctx, child.ID); s.Internal {
		t.Fatal("改顶层会话的标记连子会话一起改")
	}
}
