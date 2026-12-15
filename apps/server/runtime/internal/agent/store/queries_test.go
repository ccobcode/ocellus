package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 这里的用例把会话生命周期各张表上的每条语句都在库上跑一遍, 并核对结果: 片段的 JSON 查询, 子树与祖先的递归查询, 定时, 后台 shell, 送达, 快照与事件.

type fixture struct {
	t   *testing.T
	st  *Store
	ctx context.Context
}

func newFixture(t *testing.T) fixture {
	return fixture{t: t, st: testStore(t), ctx: context.Background()}
}

func (f fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// session 建一个会话 (parent 为 nil 是顶层会话).
func (f fixture) session(parent *session.Session, role string) *session.Session {
	f.t.Helper()
	s := &session.Session{WorkspaceID: 1, Role: role}
	if parent != nil {
		s.ParentSessionID, s.Depth = &parent.ID, parent.Depth+1
	}
	f.must(f.st.CreateSession(f.ctx, s))
	return s
}

func (f fixture) get(id int64) *session.Session {
	f.t.Helper()
	s, err := f.st.Session(f.ctx, id)
	f.must(err)
	return s
}

func (f fixture) enqueue(id int64, kind, text string) *session.Input {
	f.t.Helper()
	in := &session.Input{SessionID: id, Kind: kind, Text: text}
	f.must(f.st.EnqueueInput(f.ctx, in))
	return in
}

func (f fixture) message(id int64, seq int, role, parts, meta string) {
	f.t.Helper()
	m := &session.Message{SessionID: id, Seq: seq, Role: role, Parts: json.RawMessage(parts)}
	if meta != "" {
		m.Meta = json.RawMessage(meta)
	}
	f.must(f.st.AppendMessage(f.ctx, m))
}

func (f fixture) tx(fn func(tx *Tx) error) {
	f.t.Helper()
	f.must(f.st.InTx(f.ctx, fn))
}

func seqsOf(msgs []session.Message) []int {
	out := []int{}
	for _, m := range msgs {
		out = append(out, m.Seq)
	}
	return out
}

func idsOf(list []*session.Session) []int64 {
	out := []int64{}
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}

// 消息片段上的查询: 片段可以是字符串 (取键是 NULL, 不出错), 按片段的先后取第一段或最后一段.
func TestMessagePartQueries(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	f.message(s.ID, 0, "user", `[{"type":"text","text":"hello WORLD"}]`, `{"input":"user"}`)
	f.message(s.ID, 1, "assistant", `[{"type":"text","text":" \n\t "},{"type":"tool_call","tool_use_id":"c1","name":"Skill","input":{"skill":"pdf"}},{"type":"tool_call","tool_use_id":"c2","name":"Read","input":{"path":"/a"}}]`, "")
	f.message(s.ID, 2, "user", `["plain string","{\"type\":\"text\"}",{"type":"tool_result","tool_use_id":"c1","output":"ok"},{"type":"text","tool_use_id":"c1","text":"skill body"},{"type":"tool_result","tool_use_id":"c2","seen":{"path":"/a","sum":"s1"}}]`, "")
	f.message(s.ID, 3, "assistant", `[{"type":"text","text":"answer"}]`, "")
	f.message(s.ID, 4, "user", `[{"type":"text","text":"skill text","origin":{"source":"skills","state":{"name":"pdf","args":"x y"}}},{"type":"text","text":"typed"}]`, `{"input":"user"}`)
	f.message(s.ID, 5, "user", `[{"type":"compaction","text":"summary"}]`, "")
	f.message(s.ID, 6, "user", `[{"type":"text","text":"go on","origin":{"source":"hooks","state":{"event":"Stop"}}},{"seen":{"path":"/a","sum":"s2"}}]`, "")

	loads, err := st.ToolAttachments(ctx, s.ID, "Skill")
	f.must(err)
	if len(loads) != 1 || string(loads[0].Input) != `{"skill":"pdf"}` || loads[0].Text != "skill body" || loads[0].Seq != 2 {
		t.Fatalf("tool attachments: %+v", loads)
	}
	invoked, err := st.InvokedSkills(ctx, s.ID)
	f.must(err)
	var in struct{ Skill string }
	if len(invoked) != 1 || json.Unmarshal(invoked[0].Input, &in) != nil || in.Skill != "pdf" || invoked[0].Text != "skill text" || invoked[0].Seq != 4 {
		t.Fatalf("invoked skills: %+v", invoked)
	}

	step := &session.Step{SessionID: s.ID, Subject: "do it", Status: session.StepInProgress}
	f.must(st.CreateStep(ctx, step))
	other := f.session(nil, "agent")
	briefs, err := st.SessionBriefs(ctx, []int64{s.ID, other.ID})
	f.must(err)
	if b := briefs[s.ID]; b.StepID != step.ID || b.StepLabel != "do it" || string(b.Reply) != `[{"type":"text","text":"answer"}]` || b.LastTool != "Read" {
		t.Fatalf("brief: %+v (%s)", b, b.Reply)
	}
	if b, ok := briefs[other.ID]; !ok || b.StepID != 0 || b.StepLabel != "" || b.Reply != nil || b.LastTool != "" {
		t.Fatalf("empty brief: %+v %v", b, ok)
	}
	for _, empty := range [][]int64{nil, {}} {
		got, err := st.SessionBriefs(ctx, empty)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty SessionBriefs(%#v): %+v %v", empty, got, err)
		}
	}
	// nil 切片经 cleaningQ 作空数组传, unnest 展开为 0 行, <> ALL 也不会因 NULL 落空.
	var nilRows int
	if err := st.QueryRowContext(ctx, `SELECT count(*) FROM unnest($1::bigint[])`, []int64(nil)).Scan(&nilRows); err != nil || nilRows != 0 {
		t.Fatalf("unnest(nil []int64): rows=%d err=%v", nilRows, err)
	}
	var notIn bool
	if err := st.QueryRowContext(ctx, `SELECT 'a' <> ALL($1)`, []string(nil)).Scan(&notIn); err != nil || !notIn {
		t.Fatalf("<> ALL(nil []string): got=%v err=%v", notIn, err)
	}
	if m, err := st.LastAssistantWithText(ctx, s.ID, 0); err != nil || m == nil || m.Seq != 3 {
		t.Fatalf("last assistant with text: %+v %v", m, err)
	}

	run, err := st.MessagesForRun(ctx, s.ID)
	f.must(err)
	if got := seqsOf(run); !slices.Equal(got, []int{5, 6}) {
		t.Fatalf("messages for the run start at the compaction: %v", got)
	}
	before, err := st.RunMessagesBefore(ctx, s.ID, 5)
	f.must(err)
	if got := seqsOf(before); !slices.Equal(got, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("messages before the compaction: %v", got)
	}
	// 摘要之前的 system / developer 指令照样带上; 再压缩一次, 从最近的那条摘要起.
	inst := f.session(nil, "agent")
	f.message(inst.ID, 0, "developer", `[{"type":"text","text":"rule"}]`, "")
	f.message(inst.ID, 1, "user", `[{"type":"text","text":"old"}]`, "")
	f.message(inst.ID, 2, "user", `[{"type":"compaction","text":"first"}]`, "")
	f.message(inst.ID, 3, "system", `[{"type":"text","text":"note"}]`, "")
	f.message(inst.ID, 4, "user", `[{"type":"compaction","text":"second"}]`, "")
	f.message(inst.ID, 5, "user", `[{"type":"text","text":"new"}]`, "")
	run, err = st.MessagesForRun(ctx, inst.ID)
	f.must(err)
	if got := seqsOf(run); !slices.Equal(got, []int{0, 3, 4, 5}) {
		t.Fatalf("instructions before the latest compaction stay: %v", got)
	}
	calls, err := st.CallMessages(ctx, s.ID)
	f.must(err)
	if got := seqsOf(calls); !slices.Equal(got, []int{5, 3, 1}) {
		t.Fatalf("call messages: %v", got)
	}

	for _, c := range []struct {
		events []string
		want   bool
	}{{[]string{"SubagentStop", "Stop"}, true}, {[]string{"Other"}, false}, {nil, false}} {
		if ok, err := st.HookContinued(ctx, s.ID, 0, "hooks", c.events); err != nil || ok != c.want {
			t.Fatalf("hook continued %v: %v %v", c.events, ok, err)
		}
	}
	for _, c := range []struct {
		id    string
		round int
		want  bool
	}{{"c2", 0, true}, {"c9", 0, false}, {"c2", 1, false}} {
		if ok, err := st.ToolResultExists(ctx, s.ID, c.id, c.round); err != nil || ok != c.want {
			t.Fatalf("tool result %s in round %d: %v %v", c.id, c.round, ok, err)
		}
	}
	if sum, ok, err := st.LastSeen(ctx, s.ID, "/a"); err != nil || !ok || sum != "s2" {
		t.Fatalf("last seen: %q %v %v", sum, ok, err)
	}
	if _, ok, err := st.LastSeen(ctx, s.ID, "/b"); err != nil || ok {
		t.Fatalf("never seen: %v %v", ok, err)
	}

	turns, err := st.MessageTurns(ctx, s.ID)
	f.must(err)
	if len(turns) != 2 || turns[0] != (MessageTurn{0, "hello WORLD"}) || turns[1] != (MessageTurn{4, "/pdf x y"}) {
		t.Fatalf("message turns: %+v", turns)
	}
	if ok, err := st.IsHumanInput(ctx, s.ID, 0); err != nil || !ok {
		t.Fatalf("human input: %v %v", ok, err)
	}
	if ok, err := st.IsHumanInput(ctx, s.ID, 1); err != nil || ok {
		t.Fatalf("assistant message is not human input: %v %v", ok, err)
	}
	if seq, err := st.LastHumanInput(ctx, s.ID); err != nil || seq != 4 {
		t.Fatalf("last human input: %d %v", seq, err)
	}
	hits, err := st.SearchMessages(ctx, s.ID, "world", 10)
	f.must(err)
	if len(hits) != 1 || hits[0].Seq != 0 || hits[0].Text != "hello WORLD" || hits[0].At.IsZero() {
		t.Fatalf("search messages: %+v", hits)
	}

	m, err := st.AppendParts(ctx, s.ID, 6, json.RawMessage(`[{"type":"text","text":"more"},{"type":"text","text":"and more"}]`))
	f.must(err)
	var parts []map[string]any
	if json.Unmarshal(m.Parts, &parts) != nil || len(parts) != 4 || parts[3]["text"] != "and more" || parts[0]["text"] != "go on" {
		t.Fatalf("append parts: %s", m.Parts)
	}
	f.message(s.ID, 7, "user", `[]`, "")
	if m, err := st.AppendParts(ctx, s.ID, 7, json.RawMessage(`[{"type":"text","text":"x"}]`)); err != nil || string(m.Parts) != `[{"type":"text","text":"x"}]` {
		t.Fatalf("append to empty parts: %v %v", m, err)
	}
	if _, err := st.AppendParts(ctx, s.ID, 99, json.RawMessage(`[]`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("append to a missing message: %v", err)
	}

	if n, err := st.NextSeq(ctx, s.ID); err != nil || n != 8 {
		t.Fatalf("next seq: %d %v", n, err)
	}
	if page, err := st.MessagePage(ctx, s.ID, 2, 2); err != nil || !slices.Equal(seqsOf(page), []int{2, 3}) {
		t.Fatalf("message page: %v %v", seqsOf(page), err)
	}
	if page, err := st.MessagesBefore(ctx, s.ID, -1, 2); err != nil || !slices.Equal(seqsOf(page), []int{6, 7}) {
		t.Fatalf("messages before: %v %v", seqsOf(page), err)
	}
	if last, err := st.LastMessage(ctx, s.ID); err != nil || last.Seq != 7 {
		t.Fatalf("last message: %v %v", last, err)
	}
	if at, err := st.MessageAt(ctx, s.ID, 3); err != nil || at.Role != "assistant" || at.CreatedAt.IsZero() {
		t.Fatalf("message at: %v %v", at, err)
	}
}

// 会话树上的查询: 子孙, 祖先, 还没停的依赖, 停止中的根, 只读标记的同步.
func TestSessionTreeQueries(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	root := f.session(nil, "agent")
	child := f.session(root, "worker")
	grand := f.session(child, "helper")

	if d, err := st.Descendants(ctx, root.ID); err != nil || !slices.Equal(idsOf(d), []int64{grand.ID, child.ID}) {
		t.Fatalf("descendants: %v %v", idsOf(d), err)
	}
	if roles, err := st.AncestorRoles(ctx, grand.ID); err != nil || !slices.Equal(roles, []string{"worker", "agent"}) {
		t.Fatalf("ancestor roles: %v %v", roles, err)
	}
	f.enqueue(child.ID, session.InputUser, "go")
	f.enqueue(grand.ID, session.InputUser, "go")
	if live, err := st.LiveChildren(ctx, root.ID); err != nil || len(live) != 1 || live[0].ID != child.ID || live[0].Status != session.Running {
		t.Fatalf("live children: %+v %v", live, err)
	}
	var ok bool
	if err := st.q.QueryRowContext(ctx, `SELECT `+liveDependents, root.ID).Scan(&ok); err != nil || !ok {
		t.Fatalf("root has a live child: %v %v", ok, err)
	}
	if ok, err := st.HasWork(ctx, child.ID); err != nil || !ok {
		t.Fatalf("child has work: %v %v", ok, err)
	}
	if ok, err := st.HasWork(ctx, root.ID); err != nil || ok {
		t.Fatalf("root has no work: %v %v", ok, err)
	}
	if list, err := st.SessionsByStatus(ctx, session.Running, session.Idle); err != nil || !slices.Equal(idsOf(list), []int64{grand.ID, child.ID, root.ID}) {
		t.Fatalf("sessions by status: %v %v", idsOf(list), err)
	}
	if ids, err := st.SessionsWithWork(ctx); err != nil || len(ids) != 2 {
		t.Fatalf("sessions with work: %v %v", ids, err)
	}

	f.must(st.MarkStopping(ctx, []int64{child.ID, grand.ID}, child.ID, session.StopKindInterrupt, "user", nil))
	if c, g := f.get(child.ID), f.get(grand.ID); c.StopKind != session.StopKindInterrupt || c.StopReason != "user" || g.StopKind != session.StopKindStop || g.StopReason != "stop" {
		t.Fatalf("mark stopping: child %s/%s, grandchild %s/%s", c.StopKind, c.StopReason, g.StopKind, g.StopReason)
	}
	if roots, err := st.StoppingRoots(ctx); err != nil || !slices.Equal(roots, []int64{child.ID}) {
		t.Fatalf("stopping roots: %v %v", roots, err)
	}
	f.must(st.UpgradeStop(ctx, child.ID, session.StopKindStop))
	if c := f.get(child.ID); c.StopKind != session.StopKindStop {
		t.Fatalf("upgrade stop: %s", c.StopKind)
	}
	if list, err := st.SessionsOfRoles(ctx, []string{"helper", "agent"}); err != nil || !slices.Equal(idsOf(list), []int64{grand.ID, root.ID}) {
		t.Fatalf("sessions of roles: %v %v", idsOf(list), err)
	}
	if roles, err := st.AllRoles(ctx); err != nil || len(roles) != 3 {
		t.Fatalf("all roles: %v %v", roles, err)
	}
	if ws, err := st.SessionWorkspaceIDs(ctx); err != nil || !slices.Equal(ws, []int64{1}) {
		t.Fatalf("workspace ids: %v %v", ws, err)
	}

	f.must(st.SyncReadOnly(ctx, map[int64]string{root.ID: "orchestrator_gone"}, map[string]string{"helper": "role_gone"}, true))
	if r, c, g := f.get(root.ID), f.get(child.ID), f.get(grand.ID); r.ReadOnlyReason != "orchestrator_gone" || c.ReadOnlyReason != "" || g.ReadOnlyReason != "role_gone" {
		t.Fatalf("read-only marks: %q %q %q", r.ReadOnlyReason, c.ReadOnlyReason, g.ReadOnlyReason)
	}
	if why, err := st.ReadOnlyReason(ctx, child.ID); err != nil || why != "orchestrator_gone" {
		t.Fatalf("inherited read-only reason: %q %v", why, err)
	}
	f.must(st.SyncReadOnly(ctx, nil, nil, true))
	if r, g := f.get(root.ID), f.get(grand.ID); r.ReadOnlyReason != "" || g.ReadOnlyReason != "" {
		t.Fatalf("read-only marks cleared: %q %q", r.ReadOnlyReason, g.ReadOnlyReason)
	}

	f.must(st.SetArchived(ctx, root.ID, true))
	if n, err := st.CountSessions(ctx, ListFilter{Archived: true}); err != nil || n != 1 || f.get(root.ID).ArchivedAt == nil {
		t.Fatalf("archived: %d %v", n, err)
	}
	f.must(st.SetArchived(ctx, root.ID, false))
	if f.get(root.ID).ArchivedAt != nil {
		t.Fatal("unarchived")
	}
	if n, err := st.SetTopLevelModels(ctx, "m9"); err != nil || n != 1 || f.get(root.ID).Model != "m9" || f.get(child.ID).Model != "" {
		t.Fatalf("top-level models: %d %v", n, err)
	}
	f.must(st.SetSessionThinking(ctx, root.ID, "high"))
	f.must(st.SetSessionEffort(ctx, root.ID, "low"))
	if r := f.get(root.ID); r.Thinking != "high" || r.Effort != "low" {
		t.Fatalf("thinking and effort: %q %q", r.Thinking, r.Effort)
	}
	if _, fired, err := st.StartHook(ctx, root.ID); err != nil || fired {
		t.Fatalf("start hook not fired yet: %v %v", fired, err)
	}
	f.must(st.RecordStartHook(ctx, root.ID, "context"))
	f.must(st.RecordStartHook(ctx, root.ID, "other"))
	if text, fired, err := st.StartHook(ctx, root.ID); err != nil || !fired || text != "context" {
		t.Fatalf("start hook: %q %v %v", text, fired, err)
	}

	if _, err := st.DeleteIfIdle(ctx, root.ID, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("delete a busy tree: %v", err)
	}
	quiet := f.session(nil, "agent")
	f.session(quiet, "worker")
	var gone []int64
	ws, err := st.DeleteIfIdle(ctx, quiet.ID, func(tx *Tx, workspaceID int64, ids []int64) error {
		gone = ids
		return nil
	})
	if err != nil || ws != 1 || len(gone) != 2 {
		t.Fatalf("delete an idle tree: %d %v %v", ws, gone, err)
	}
	if _, err := st.Session(ctx, quiet.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted session: %v", err)
	}
}

// 一轮的开始, 挂起 (等用户回答时暂停截止时间, 答完续上剩下的时间), 结束; 提问的增删查.
func TestRoundsAndQuestions(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	f.enqueue(s.ID, session.InputUser, "go")
	f.tx(func(tx *Tx) error {
		round, err := tx.BeginRound(ctx, s.ID, time.Now().Add(time.Hour))
		if err == nil && round != 1 {
			t.Fatalf("round: %d", round)
		}
		return err
	})
	f.message(s.ID, 0, "assistant", `[{"type":"text","text":"hi"}]`, "")
	if n, err := st.RoundTurns(ctx, s.ID); err != nil || n != 1 {
		t.Fatalf("round turns: %d %v", n, err)
	}
	if start, err := st.RoundStart(ctx, s.ID, 1); err != nil || start != 0 {
		t.Fatalf("round start: %d %v", start, err)
	}
	if _, err := st.RoundStart(ctx, s.ID, 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("round without messages: %v", err)
	}
	if rounds, err := st.Rounds(ctx, s.ID, 1, 0); err != nil || len(rounds) != 1 || rounds[0].Kind != RoundRun || rounds[0].EndedAt != nil || rounds[0].StartedAt.IsZero() {
		t.Fatalf("rounds: %+v %v", rounds, err)
	}
	if rounds, err := st.RoundsSince(ctx, s.ID, 0); err != nil || len(rounds) != 1 {
		t.Fatalf("rounds since: %+v %v", rounds, err)
	}

	in := question.Input{Questions: []question.Question{{Question: "Which?", Header: "Pick", Options: []question.Option{
		{Label: "A", Description: "a"}, {Label: "B", Description: "b"}}}}}
	q, err := st.CreateUserQuestion(ctx, s.ID, "call-1", in)
	f.must(err)
	if again, err := st.CreateUserQuestion(ctx, s.ID, "call-1", in); err != nil || again.ID != q.ID {
		t.Fatalf("the same call asks once: %v %v", again, err)
	}
	batch := json.RawMessage(`[{"call":{"id":"t"}}]`)
	f.tx(func(tx *Tx) error { return tx.SetBatch(ctx, s.ID, batch) })
	var remaining *int64
	f.must(st.q.QueryRowContext(ctx, `SELECT question_timeout FROM agent_sessions WHERE id=$1`, s.ID).Scan(&remaining))
	if got := f.get(s.ID); got.DeadlineAt != nil || got.Phase != session.PhaseSuspended || string(got.Batch) != string(batch) ||
		remaining == nil || *remaining < int64(59*time.Minute/time.Microsecond) || *remaining > int64(time.Hour/time.Microsecond) {
		t.Fatalf("waiting for the user pauses the deadline: %v %s %v", got.DeadlineAt, got.Phase, remaining)
	}
	if list, err := st.SuspendedSessions(ctx); err != nil || len(list) != 1 {
		t.Fatalf("suspended sessions: %v %v", idsOf(list), err)
	}
	answered, err := st.AnswerUserQuestion(ctx, q.ID, question.Answers{"Which?": "A"}, "user")
	if err != nil || answered.Status != question.StatusAnswered || answered.AnsweredAt == nil {
		t.Fatalf("answer: %+v %v", answered, err)
	}
	if out, isErr, done, err := st.UserQuestionResult(ctx, q.ID, s.ID); err != nil || isErr || !done || out == "" {
		t.Fatalf("question result: %q %v %v %v", out, isErr, done, err)
	}
	f.tx(func(tx *Tx) error { return tx.ClearBatch(ctx, s.ID) })
	f.tx(func(tx *Tx) error { return tx.SetBatch(ctx, s.ID, batch) })
	if got := f.get(s.ID); got.DeadlineAt == nil || got.DeadlineAt.Before(time.Now().Add(58*time.Minute)) || got.DeadlineAt.After(time.Now().Add(time.Hour)) {
		t.Fatalf("the answer resumes the remaining time: %v", got.DeadlineAt)
	}
	f.must(st.q.QueryRowContext(ctx, `SELECT question_timeout FROM agent_sessions WHERE id=$1`, s.ID).Scan(&remaining))
	if remaining != nil {
		t.Fatalf("question timeout cleared: %v", *remaining)
	}

	if list, err := st.SessionQuestions(ctx, s.ID, ""); err != nil || len(list) != 1 {
		t.Fatalf("session questions: %v %v", list, err)
	}

	var claimed bool
	f.tx(func(tx *Tx) error {
		_, ok, err := tx.EndRound(ctx, s.ID, RoundEnd{Round: 1, Reason: "natural"})
		claimed = ok
		return err
	})
	if !claimed {
		t.Fatal("ending the round claims the Stop hook")
	}
	if err := st.InTx(ctx, func(tx *Tx) error {
		_, _, err := tx.EndRound(ctx, s.ID, RoundEnd{Round: 1, Reason: "natural"})
		return err
	}); !errors.Is(err, ErrRoundEnded) {
		t.Fatalf("ending it again: %v", err)
	}
	if last, err := st.LatestRound(ctx, s.ID); err != nil || len(last) != 1 || last[0].EndedAt == nil || last[0].EndReason != "natural" {
		t.Fatalf("latest round: %+v %v", last, err)
	}
}

// 信箱: 记下 hook 的结果, 改插队, 取消, 作废; 会话忙时只在闲着才收的写入被拒.
func TestInputQueue(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	first := &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "a", NextRound: true}
	f.must(st.EnqueueInput(ctx, first))
	f.must(st.RecordPromptHook(ctx, first.ID, session.PromptHook{Blocked: true, Reason: "no"}))
	if in, err := st.PeekInput(ctx, s.ID); err != nil || in.ID != first.ID || in.PromptHook == nil || !in.PromptHook.Blocked || in.PromptHook.Reason != "no" {
		t.Fatalf("peek: %+v %v", in, err)
	}
	if ok, err := st.CutInInput(ctx, s.ID, first.ID); err != nil || !ok {
		t.Fatalf("cut in: %v %v", ok, err)
	}
	if ok, err := st.CutInInput(ctx, s.ID, first.ID); err != nil || ok {
		t.Fatalf("cut in twice: %v %v", ok, err)
	}
	second := f.enqueue(s.ID, session.InputExternal, "b")
	if ok, err := st.CancelInput(ctx, s.ID, second.ID); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	if ok, err := st.CancelInput(ctx, s.ID, second.ID); err != nil || ok {
		t.Fatalf("cancel twice: %v %v", ok, err)
	}
	f.enqueue(s.ID, session.InputExternal, "c")
	f.must(st.DiscardInputs(ctx, s.ID, true))
	if queued, err := st.QueuedInputs(ctx, s.ID); err != nil || len(queued) != 1 || queued[0].ID != first.ID {
		t.Fatalf("discarding keeps the user's input: %v %v", queued, err)
	}
	if res, err := st.EnqueueWhenIdle(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "/compact"}); err != nil || res != RefusedBusy {
		t.Fatalf("enqueue when idle: %v %v", res, err)
	}
	if res, err := st.WhenIdle(ctx, s.ID, func(context.Context, *Tx) error { return nil }); err != nil || res != RefusedBusy {
		t.Fatalf("when idle: %v %v", res, err)
	}
	var called bool
	if res, err := st.EnqueueInputActiveWith(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "d"},
		func(context.Context, *Store) error { called = true; return nil }); err != nil || res != Enqueued || !called {
		t.Fatalf("enqueue with: %v %v %v", res, called, err)
	}
	var rung int64
	if err := st.InTx(ctx, func(tx *Tx) (err error) { rung, err = tx.RingSession(ctx, s.ID); return err }); err != nil || rung != 1 {
		t.Fatalf("ring: %d %v", rung, err)
	}
	if seq, err := st.EventSeq(ctx, s.ID); err != nil || seq != 1 {
		t.Fatalf("event seq: %d %v", seq, err)
	}
	ack := func() (n int64) {
		f.must(st.q.QueryRowContext(ctx, `SELECT event_ack FROM agent_sessions WHERE id=$1`, s.ID).Scan(&n))
		return n
	}
	f.must(st.AckEvents(ctx, s.ID, 5))
	f.must(st.AckEvents(ctx, s.ID, 2))
	if n := ack(); n != 5 {
		t.Fatalf("acks only move forward: %d", n)
	}
	f.must(st.DiscardEvents(ctx, s.ID))
	if n := ack(); n != 1 {
		t.Fatalf("discard sets the ack to the bell: %d", n)
	}
}

// 子会话与后台 shell 记着的通知: 记, 列, 送达, 清, 作废; 父会话的等待标记.
func TestDeliveries(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	parent := f.session(nil, "agent")
	child := f.session(parent, "worker")
	f.enqueue(child.ID, session.InputParent, "task")
	if ok, err := st.TakeAwaited(ctx, child.ID); err != nil || !ok {
		t.Fatalf("awaited: %v %v", ok, err)
	}
	if ok, err := st.TakeAwaited(ctx, child.ID); err != nil || ok {
		t.Fatalf("awaited twice: %v %v", ok, err)
	}
	owed := func() []Owed {
		list, err := st.ChildNotifications(ctx, parent.ID)
		f.must(err)
		return list
	}
	f.must(st.OweChildNotification(ctx, child.ID, "done", 3))
	if list := owed(); len(list) != 1 || list[0] != (Owed{child.ID, "done", 3}) {
		t.Fatalf("child notifications: %+v", list)
	}
	if ok, err := st.AckChildNotification(ctx, child.ID, "older"); err != nil || ok {
		t.Fatalf("ack another text: %v %v", ok, err)
	}
	if ok, err := st.AckChildNotification(ctx, child.ID, "done"); err != nil || !ok || len(owed()) != 0 {
		t.Fatalf("ack: %v %v", ok, err)
	}
	f.must(st.OweChildNotification(ctx, child.ID, "done", 4))
	f.must(st.ClearChildNotifications(ctx, parent.ID, []int64{child.ID}))
	if len(owed()) != 0 {
		t.Fatal("cleared")
	}
	f.must(st.OweChildNotification(ctx, child.ID, "done", 5))
	f.must(st.DiscardChildNotifications(ctx, parent.ID))
	if len(owed()) != 0 {
		t.Fatal("discarded")
	}

	sh := &session.Shell{SessionID: parent.ID, WorkspaceID: 1, Command: "sleep 1"}
	f.tx(func(tx *Tx) error { return tx.CreateShell(ctx, sh, 5) })
	f.must(st.OweShellNotification(ctx, sh.ID, "ended", 6))
	if list, err := st.ShellNotifications(ctx, parent.ID); err != nil || len(list) != 1 || list[0] != (Owed{sh.ID, "ended", 6}) {
		t.Fatalf("shell notifications: %+v %v", list, err)
	}
	if ok, err := st.AckShellNotification(ctx, sh.ID, "ended"); err != nil || !ok {
		t.Fatalf("ack shell: %v %v", ok, err)
	}
	f.must(st.OweShellNotification(ctx, sh.ID, "ended", 7))
	f.must(st.DiscardShellNotifications(ctx, parent.ID))
	if list, err := st.ShellNotifications(ctx, parent.ID); err != nil || len(list) != 0 {
		t.Fatalf("shell notifications discarded: %+v %v", list, err)
	}
}

// 后台 shell: 上限, 结束 (幂等), 列表, 输出回收.
func TestShells(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	create := func() (*session.Shell, error) {
		sh := &session.Shell{SessionID: s.ID, WorkspaceID: 1, Command: "run"}
		return sh, st.InTx(ctx, func(tx *Tx) error { return tx.CreateShell(ctx, sh, 2) })
	}
	a, err := create()
	f.must(err)
	b, err := create()
	f.must(err)
	if _, err := create(); !errors.Is(err, ErrTooManyShells) {
		t.Fatalf("over the cap: %v", err)
	}
	if got := f.get(s.ID); got.Status != session.Idle {
		t.Fatalf("a running shell keeps the session idle: %s", got.Status)
	}
	zero := 0
	f.tx(func(tx *Tx) error {
		sh, err := tx.EndShell(ctx, a.ID, "natural", &zero)
		if err == nil && (sh == nil || sh.ExitCode == nil || *sh.ExitCode != 0 || sh.EndedAt == nil) {
			t.Fatalf("ended shell: %+v", sh)
		}
		return err
	})
	f.tx(func(tx *Tx) error {
		sh, err := tx.EndShell(ctx, a.ID, "natural", nil)
		if sh != nil {
			t.Fatalf("ending twice: %+v", sh)
		}
		return err
	})
	if sh, err := st.Shell(ctx, a.ID); err != nil || sh.Status != "ended" || sh.EndReason != "natural" {
		t.Fatalf("shell: %+v %v", sh, err)
	}
	if list, err := st.SessionShells(ctx, s.ID); err != nil || len(list) != 2 || list[0].ID != b.ID {
		t.Fatalf("session shells, newest first: %v", err)
	}
	if list, err := st.RunningShells(ctx, s.ID); err != nil || len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("running shells: %v", err)
	}
	if list, err := st.AllRunningShells(ctx); err != nil || len(list) != 1 {
		t.Fatalf("all running shells: %v", err)
	}
	f.tx(func(tx *Tx) error { _, err := tx.EndShell(ctx, b.ID, "stop", nil); return err })
	c, err := create()
	f.must(err)
	f.tx(func(tx *Tx) error { _, err := tx.EndShell(ctx, c.ID, "natural", nil); return err })
	if ids, err := st.ExpiredShellOutputs(ctx, 1, 1); err != nil || !slices.Equal(ids, []int64{b.ID, a.ID}) {
		t.Fatalf("expired outputs: %v %v", ids, err)
	}
	f.must(st.MarkShellOutputsPurged(ctx, []int64{a.ID}))
	if ids, err := st.ExpiredShellOutputs(ctx, 1, 1); err != nil || !slices.Equal(ids, []int64{b.ID}) {
		t.Fatalf("expired outputs after purging: %v %v", ids, err)
	}
	if found, err := st.ExistingShells(ctx, []int64{a.ID, 999}); err != nil || len(found) != 1 || !found[a.ID] {
		t.Fatalf("existing shells: %v %v", found, err)
	}
	if got := f.get(s.ID); got.Status != session.Stopped {
		t.Fatalf("no running shell left: %s", got.Status)
	}
}

// 定时: 上限, 列表, 到点, 触发 (并发的触发只算一次), 删除.
func TestSchedules(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	now := time.Now()
	past := &Schedule{SessionID: s.ID, WorkspaceID: 1, Cron: "* * * * *", Prompt: "tick", Recurring: true, NextAt: now.Add(-time.Minute)}
	later := &Schedule{SessionID: s.ID, WorkspaceID: 1, Prompt: "once", NextAt: now.Add(time.Hour)}
	f.must(st.CreateSchedule(ctx, later, 2))
	f.must(st.CreateSchedule(ctx, past, 2))
	if err := st.CreateSchedule(ctx, &Schedule{SessionID: s.ID, WorkspaceID: 1, Prompt: "x", NextAt: now}, 2); !errors.Is(err, ErrTooManySchedules) {
		t.Fatalf("over the cap: %v", err)
	}
	if list, err := st.Schedules(ctx, s.ID); err != nil || len(list) != 2 || list[0].ID != past.ID || !list[0].Recurring {
		t.Fatalf("schedules by next time: %+v %v", list, err)
	}
	due, err := st.DueSchedules(ctx, now)
	f.must(err)
	if len(due) != 1 || due[0].ID != past.ID {
		t.Fatalf("due: %+v", due)
	}
	next := now.Add(time.Minute)
	if ok, err := st.FireSchedule(ctx, due[0], &next); err != nil || !ok {
		t.Fatalf("fire: %v %v", ok, err)
	}
	if ok, err := st.FireSchedule(ctx, due[0], &next); err != nil || ok {
		t.Fatalf("a second fire of the same due time: %v %v", ok, err)
	}
	if sc, err := st.Schedule(ctx, past.ID); err != nil || sc.Fired != 1 || !sc.NextAt.Equal(next.Truncate(time.Microsecond)) {
		t.Fatalf("fired schedule: %+v %v", sc, err)
	}
	once, err := st.Schedule(ctx, later.ID)
	f.must(err)
	if ok, err := st.FireSchedule(ctx, *once, nil); err != nil || !ok {
		t.Fatalf("fire a one-shot: %v %v", ok, err)
	}
	if _, err := st.Schedule(ctx, later.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a fired one-shot is deleted: %v", err)
	}
	f.must(st.DeleteSchedule(ctx, past.ID))
	if err := st.DeleteSchedule(ctx, past.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

// 快照与分叉: 快照只记一次; 分叉复制消息, 轮, 快照与最近的失败, 没结束的那一轮按停在最后一条复制的消息上记为 stop.
func TestCheckpointsAndCopyHistory(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	from, to := f.session(nil, "agent"), f.session(nil, "agent")
	for _, q := range []string{
		`INSERT INTO agent_rounds (session_id, round, kind, ended_at, end_reason) VALUES ($1, 1, 'run', now(), 'natural')`,
		`INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, 2, 'run')`,
		`INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, 3, 'run')`,
		`INSERT INTO agent_messages (session_id, seq, round, role, parts) VALUES ($1, 0, 1, 'user', '[]')`,
		`INSERT INTO agent_messages (session_id, seq, round, role, parts) VALUES ($1, 1, 2, 'assistant', '[]')`,
		`INSERT INTO agent_messages (session_id, seq, round, role, parts) VALUES ($1, 2, 3, 'assistant', '[]')`,
		`UPDATE agent_sessions SET round = 3 WHERE id = $1`,
	} {
		if _, err := st.q.ExecContext(ctx, q, from.ID); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	f.must(st.RecordCheckpoint(ctx, from.ID, 0, "abc"))
	f.must(st.RecordCheckpoint(ctx, from.ID, 0, "def"))
	f.must(st.RecordCheckpoint(ctx, from.ID, 2, "ghi"))
	if cps, err := st.Checkpoints(ctx, from.ID); err != nil || len(cps) != 2 || cps[0].Commit != "abc" || cps[0].CreatedAt.IsZero() {
		t.Fatalf("checkpoints: %+v %v", cps, err)
	}
	if commits, err := st.CheckpointCommits(ctx, 1); err != nil || len(commits) != 2 {
		t.Fatalf("checkpoint commits: %v %v", commits, err)
	}
	f.must(st.SetRoundError(ctx, from.ID, "boom", "m1"))

	n, err := st.CopyHistory(ctx, from.ID, to.ID, 2)
	if err != nil || n != 2 {
		t.Fatalf("copy history: %d %v", n, err)
	}
	if got := f.get(to.ID); got.Round != 2 {
		t.Fatalf("round of the copy: %d", got.Round)
	}
	rounds, err := st.Rounds(ctx, to.ID, 0, 0)
	f.must(err)
	last, err := st.MessageAt(ctx, to.ID, 1)
	f.must(err)
	if len(rounds) != 2 || rounds[0].EndReason != "natural" || rounds[1].EndReason != "stop" || rounds[1].EndedAt == nil || !rounds[1].EndedAt.Equal(last.CreatedAt) {
		t.Fatalf("copied rounds: %+v (last message at %v)", rounds, last.CreatedAt)
	}
	if cps, err := st.Checkpoints(ctx, to.ID); err != nil || len(cps) != 1 || cps[0].Commit != "abc" {
		t.Fatalf("copied checkpoints: %+v %v", cps, err)
	}
	var message string
	f.must(st.q.QueryRowContext(ctx, `SELECT error FROM agent_sessions WHERE id=$1`, to.ID).Scan(&message))
	if message != "boom" {
		t.Fatalf("copied failure: %q", message)
	}

	if busy, err := st.WorkspaceBusy(ctx, 1); err != nil || busy {
		t.Fatalf("idle workspace: %v %v", busy, err)
	}
	f.tx(func(tx *Tx) error {
		return tx.CreateShell(ctx, &session.Shell{SessionID: to.ID, WorkspaceID: 1, Command: "run"}, 5)
	})
	if busy, err := st.WorkspaceBusy(ctx, 1); err != nil || !busy {
		t.Fatalf("a running shell makes the workspace busy: %v %v", busy, err)
	}
}

// 事件表: 追加, 按工作空间只写一次的事件, 按 id 读, 删除.
func TestEvents(t *testing.T) {
	f := newFixture(t)
	st, ctx := f.st, f.ctx
	s := f.session(nil, "agent")
	e := &session.Event{Source: "test", Kind: "k", SessionID: s.ID, Payload: json.RawMessage(`{"a":1}`)}
	f.must(st.AppendEvent(ctx, e))
	if e.ID == 0 || e.CreatedAt.IsZero() {
		t.Fatalf("appended event: %+v", e)
	}
	for _, c := range []struct {
		ws   int64
		want bool
	}{{7, true}, {7, false}, {8, true}} {
		if ok, err := st.AppendWorkspaceEventOnce(ctx, "test", "workspace.created", c.ws); err != nil || ok != c.want {
			t.Fatalf("event once for workspace %d: %v %v", c.ws, ok, err)
		}
	}
	events, err := st.Events(ctx, 10)
	f.must(err)
	var p struct {
		WorkspaceID int64 `json:"workspace_id"`
	}
	if len(events) != 3 || events[0].SessionID != s.ID || string(events[0].Payload) != `{"a":1}` ||
		json.Unmarshal(events[1].Payload, &p) != nil || p.WorkspaceID != 7 || events[1].SessionID != 0 {
		t.Fatalf("events: %+v", events)
	}
	f.must(st.DeleteEvent(ctx, events[0].ID))
	if events, err := st.Events(ctx, 10); err != nil || len(events) != 2 {
		t.Fatalf("events after delete: %d %v", len(events), err)
	}
}
