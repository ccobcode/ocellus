package harness

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 子会话为带父会话引用的普通 Session, 由 SessionSpawn 派生: 默认后台运行并在轮末通知父会话 (见 childNotifications);
// run_in_background=false 时通过工具挂起等待点 (Pending) 暂停父轮.

type spawnInput struct {
	Description     string `json:"description" jsonschema:"A short (3-5 word) description of the task (used as the child session's title)"`
	Prompt          string `json:"prompt" jsonschema:"The task for the child session to perform"`
	Role            string `json:"role,omitempty" jsonschema:"The Role to bind the child session to"`
	RunInBackground *bool  `json:"run_in_background,omitempty" jsonschema:"Default true: run in the background and be notified when it finishes. Set to false to wait for its result"`
}

func (a spawnInput) wait() bool { return a.RunInBackground != nil && !*a.RunInBackground }

func spawnDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: "SessionSpawn",
		Description: "Launch a child session to handle a task on its own. The child is bound to the given Role, has its own context and cannot see your conversation, so write a complete prompt. " +
			"It runs in the background by default: its task ID (the child's session ID) is returned at once and a task notification with its result arrives when it finishes; " +
			"continue it with SendMessage and stop it with TaskStop. Several SessionSpawn calls in one reply run in parallel. " +
			"With run_in_background=false the call returns only when the child stops, with its final reply as the result.",
		// 允许同批多个 SessionSpawn 并行执行
		Concurrent: true,
		// 不受单工具超时限制, 同步等待由父轮超时兜底
		NoTimeout: true,
	}, spawnCall)
}

func spawnCall(ctx context.Context, env tool.Env, in spawnInput) tool.Result {
	e := env.(*sessionEnv)
	h := e.h
	if strings.TrimSpace(in.Prompt) == "" {
		return tool.Errorf("prompt is empty")
	}
	name := strings.TrimSpace(in.Role)
	if name == "" {
		name = role.BaseName
	}
	refs := role.ParseTools(e.r.Tools)
	if !refs.CanSpawn(name) {
		return tool.Errorf("Role %s may not spawn %q", e.r.Name, name)
	}
	cr, ok := h.catalog.Role(name)
	if !ok {
		return tool.Errorf("No such Role: %s", name)
	}
	if cr.Form != nil {
		return tool.Errorf("Role %s hands a form to the user and is started from the console", name)
	}
	if e.s.Depth+1 > h.cfg().MaxDepth {
		return tool.Errorf("Child sessions may nest at most %d deep", h.cfg().MaxDepth)
	}
	child, err := h.spawn(e, cr, loop.ToolUseIDFrom(ctx), in)
	if err != nil {
		return tool.Errorf("Could not spawn the child session: %v", err)
	}
	// 无论是否等待均立即唤醒子会话; 若子会话先于等待点落库结束, 结果在 resolveWaits 合成时一并消费.
	h.wake(child.ID)
	if !in.wait() {
		return tool.Text(fmt.Sprintf("Child session started in the background with task ID: %s (Role %s). You will be notified when it finishes.", childTask(child.ID), cr.Name))
	}
	// 挂起父轮并由 unit.suspend 落库等待点
	return tool.Result{Pending: &tool.Wait{Kind: waitSessions, IDs: []int64{child.ID}}}
}

// spawn 在单事务内校验父轮仍开放 (roundOpen), 创建子会话, 写入父会话的 SubagentStart 事件并投递首条 prompt (由调用方负责唤醒).
// Role 未声明的模型/思考/强度继承父会话当前轮实际值 (见 requestSpec).
func (h *Harness) spawn(e *sessionEnv, cr *role.Role, toolUseID string, in spawnInput) (*session.Session, error) {
	parent := e.s
	ss := &session.Session{
		WorkspaceID: parent.WorkspaceID, ParentSessionID: &parent.ID, ParentToolUseID: toolUseID,
		Depth: parent.Depth + 1, Role: cr.Name, Title: titleOf(in.Description, in.Prompt),
		Model: undeclared(cr.Model, e.model), Thinking: undeclared(cr.Thinking, e.thinking), Effort: undeclared(cr.Effort, e.effort),
		Status: session.Stopped,
	}
	prompt := &session.Input{Kind: session.InputParent, Text: in.Prompt, Sender: fmt.Sprintf("session:%d", parent.ID)}
	err := h.st.InTx(background(), func(tx *store.Tx) error {
		p, err := tx.Session(background(), parent.ID)
		if err != nil {
			return err
		}
		if !roundOpen(p, parent.Round) {
			return store.ErrStopping
		}
		if err := tx.CreateSession(background(), ss); err != nil {
			return err
		}
		if err := h.appendLifecycle(background(), tx.Store, h.childHookInput(ss, hook.SubagentStart)); err != nil {
			return err
		}
		prompt.SessionID = ss.ID
		return tx.EnqueueInput(background(), prompt)
	})
	if err != nil {
		return nil, err
	}
	return ss, nil
}

// undeclared 在 Role 未声明项时继承父会话值, 已声明时留空以跟随 Role.
func undeclared(declared, inherited string) string {
	if declared != "" {
		return ""
	}
	return inherited
}

// roundOpen 校验已加锁会话行仍在第 round 轮且未进入 stop, 阻止迟到工具调用写入副作用 (派生子会话, 后台 shell).
func roundOpen(locked *session.Session, round int) bool {
	return !locked.Stopping() && locked.InRound() && locked.Round == round
}

// titleOf 取描述或输入的首行作标题, 并将引用转为纯文本 (文件写 @路径, 插件条目写 @键).
func titleOf(description, prompt string) string {
	t := strings.TrimSpace(description)
	if t == "" {
		t = strings.TrimSpace(prompt)
	}
	t = plainMentions(t)
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	return clip.Runes(t, 60)
}

func sendMessageDef() tool.Def {
	type input struct {
		To      tool.ID `json:"to" jsonschema:"Recipient: the session ID of a child session you spawned, or of another top-level session in this workspace (see SessionList)"`
		Summary string  `json:"summary,omitempty" jsonschema:"A 5-10 word summary shown as a one-line preview in the UI. Defaults to the first line of the message"`
		Message string  `json:"message" jsonschema:"Plain text message content"`
	}
	return tool.Typed(tool.Def{
		Name: "SendMessage",
		Description: "Send a message to another session: a child session you spawned, or another top-level session in this workspace (see SessionList). " +
			`{"to": "42", "summary": "ask for the scan results", "message": "Which hosts answered on port 443?"} ` +
			"A running recipient takes the message before its next model call; a stopped one starts a new round on the same history. " +
			"A child's result comes back to you as a task notification when it finishes. A top-level session answers with SendMessage to your top-level session: " +
			"after asking a question, end your round; the answer arrives as a cross-session message. Do not send acknowledgements or thanks.",
	}, func(_ context.Context, env tool.Env, in input) tool.Result {
		e := env.(*sessionEnv)
		target, peer, errRes := e.sendTarget(int64(in.To))
		if errRes != nil {
			return *errRes
		}
		if strings.TrimSpace(in.Message) == "" {
			return tool.Errorf("message must not be empty")
		}
		input := &session.Input{SessionID: target.ID, Kind: session.InputParent, Text: in.Message, Sender: fmt.Sprintf("session:%d", e.s.ID)}
		if peer {
			input.Kind, input.FromSessionID, input.Text = session.InputPeer, e.s.RootSessionID, clip.Runes(in.Message, e.h.cfg().MaxToolOutput)
		}
		var limited error
		sent, err := e.h.st.EnqueueInputActiveWith(background(), input, func(ctx context.Context, tx *store.Store) error {
			if !peer {
				return nil
			}
			n, repeats, err := tx.PeerSends(ctx, input.FromSessionID, target.ID, input.Text, time.Now(), peerWindow, peerRepeatWindow)
			if err != nil {
				return err
			}
			limited = peerLimit(target.ID, n, repeats)
			return limited
		})
		if limited != nil {
			return tool.Errorf("%v", limited)
		}
		if err != nil {
			return tool.Errorf("The message was not sent: %v", err)
		}
		if sent == store.RefusedStopping {
			return tool.Errorf("Session %d is stopping; the message was not sent.", target.ID)
		}
		if sent == store.RefusedReadOnly {
			return tool.Errorf("Session %d is read-only; the message was not sent: %v", target.ID, e.h.readOnlyErr(background(), target.ID))
		}
		e.h.wake(target.ID)
		switch {
		case !peer:
			return tool.Text(fmt.Sprintf("Message sent to child session %d.", target.ID))
		case e.s.ID != e.s.RootSessionID:
			return tool.Text(fmt.Sprintf("Message sent to session %d. It comes from your top-level session %d, so a reply goes there, not to you.", target.ID, e.s.RootSessionID))
		}
		return tool.Text(fmt.Sprintf("Message sent to session %d.", target.ID))
	})
}

// ownChild 校验并返回调用方的直接子会话 (含已停止状态).
func (e *sessionEnv) ownChild(id int64) (*session.Session, *tool.Result) {
	child, err := e.h.st.Session(background(), id)
	if err != nil || child.ParentSessionID == nil || *child.ParentSessionID != e.s.ID {
		r := tool.Errorf("Session %d is not a child session you spawned", id)
		return nil, &r
	}
	return child, nil
}
