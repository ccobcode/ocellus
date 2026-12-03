package harness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

func countSessions(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM agent_sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 改写重发最后一条人的输入: 从它之前分叉出新会话 (标题同原会话, 不加后缀), 改过的文字连同原来的附件是新会话的第一条输入, 照常过
// UserPromptSubmit, 带上屏幕, 附件送达时冻结; 原会话归档, 历史不动. 不是最后一条人的输入, 空的输入, 会话在跑时拒绝, 不留下新会话.
func TestRewriteForksBeforeTheLastInputAndArchivesTheOriginal(t *testing.T) {
	work := t.TempDir()
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	for name, data := range map[string]string{"a.png": png, "notes.txt": "notes"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := fsx.New(work)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	m := &mediaModel{scriptModel: scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		if slices.Contains(userTexts(req), "hold") {
			<-release
		}
		return text("reply"), nil
	}}}
	db := openDB(t)
	e, _ := newConsoleEnv(t, db, m, boxWorkspaces{ws: boxWorkspace{root: root}}, mkRole("chat"))
	var mu sync.Mutex
	var prompts []string
	if err := e.h.RegisterHook(hook.Hook{Name: "prompts", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		prompts = append(prompts, fmt.Sprintf("%d:%s", in.SessionID, in.Prompt))
		mu.Unlock()
		return hook.Output{}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Title: "原会话", Input: "first"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "second", Attachments: []string{"notes.txt", "a.png"}}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	e.waitState(t, s.ID, session.Stopped)
	original := e.historyText(t, s.ID)

	for _, c := range []struct {
		p    RewriteParams
		want error
	}{
		{RewriteParams{Seq: 0, Text: "x"}, ErrNotLastInput}, // 人的输入, 但不是最后一条
		{RewriteParams{Seq: 1, Text: "x"}, ErrNotLastInput}, // 助手的消息
		{RewriteParams{Seq: 99, Text: "x"}, ErrNotLastInput},
		{RewriteParams{Seq: 2, Text: "x", Screen: strings.Repeat("s", MaxScreenBytes+1)}, ErrBadScreen},
	} {
		if _, err := e.h.Rewrite(ctx, s.ID, c.p); !errors.Is(err, c.want) {
			t.Fatalf("%+v: %v, want %v", c.p, err, c.want)
		}
	}
	if n := countSessions(t, db); n != 1 {
		t.Fatalf("a refused rewrite leaves no session: %d", n)
	}

	n, err := e.h.Rewrite(ctx, s.ID, RewriteParams{Seq: 2, Text: "second, rewritten", Screen: "the report page"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Title != "原会话" || n.ParentSessionID != nil || n.ID == s.ID || n.Status != session.Running {
		t.Fatalf("a new top-level session with the original title: %+v", n)
	}
	e.waitRoundsDone(t, n.ID, 2)
	if got := e.historyText(t, s.ID); got != original {
		t.Fatalf("the original's history stays:\n%s\n---\n%s", got, original)
	}
	if orig, _ := e.h.Session(ctx, s.ID); orig.ArchivedAt == nil {
		t.Fatal("the original is archived")
	}
	h := e.historyText(t, n.ID)
	if !strings.Contains(h, "[user] first\n") || strings.Contains(h, "[user] second\n") || !strings.Contains(h, "[user] second, rewritten\n") {
		t.Fatalf("the new session forks before the input and starts with the edited text:\n%s", h)
	}
	mu.Lock()
	if want := fmt.Sprintf("%d:second, rewritten", n.ID); !slices.Contains(prompts, want) {
		t.Fatalf("the edited text goes through UserPromptSubmit: %q", prompts)
	}
	mu.Unlock()
	m.mu.Lock()
	req := m.reqs[len(m.reqs)-1]
	m.mu.Unlock()
	input := req.Messages[len(req.Messages)-1]
	var list, screen string
	var media int
	for _, p := range input.Parts {
		switch {
		case strings.Contains(p.Text, "Files the user attached:"):
			list = p.Text
		case strings.Contains(p.Text, "the report page"):
			screen = p.Text
		case p.Type == "media":
			media = len(p.Media)
		}
	}
	if !strings.Contains(list, "- notes.txt (read it with Read)") || !strings.Contains(list, "- a.png (attached to this message)") || media != 1 {
		t.Fatalf("the original attachments come with the edited text: %q, %d media", list, media)
	}
	if screen == "" {
		t.Fatalf("the screen comes with the edited text: %+v", input.Parts)
	}

	// 新会话在跑: 它最后一条人的输入不能改写重发
	if err := e.h.Send(ctx, n.ID, SendParams{Text: "hold"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the round with hold runs", func() bool {
		cur, _ := e.h.Session(ctx, n.ID)
		return cur.InRound()
	})
	last, err := e.st.LastHumanInput(ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Rewrite(ctx, n.ID, RewriteParams{Seq: last, Text: "x"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("a running session is refused: %v", err)
	}
	close(release)
	e.waitRoundsDone(t, n.ID, 3)
	if _, err := e.h.Rewrite(ctx, n.ID, RewriteParams{Seq: last, Text: " "}); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("empty text without attachments is refused: %v", err)
	}
	if c := countSessions(t, db); c != 2 {
		t.Fatalf("refused rewrites leave no session: %d", c)
	}
}

// 建会话, 复制历史, 写输入与归档在一个事务里: 任何一步失败都不留下新会话, 原会话不归档.
func TestRewriteLeavesNothingWhenAStepFails(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("reply"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "first"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	e.waitState(t, s.ID, session.Stopped)
	for _, step := range []string{"INSERT INTO agent_sessions", "INSERT INTO agent_messages", "INSERT INTO agent_inputs", "SET archived_at"} {
		faults.fail(step, 1)
		if _, err := e.h.Rewrite(ctx, s.ID, RewriteParams{Seq: 0, Text: "again"}); !errors.Is(err, errInjected) {
			t.Fatalf("%s fails: %v", step, err)
		}
		if n := countSessions(t, db); n != 1 {
			t.Fatalf("%s fails: no new session remains (%d sessions)", step, n)
		}
		if cur, _ := e.h.Session(ctx, s.ID); cur.ArchivedAt != nil {
			t.Fatalf("%s fails: the original is not archived", step)
		}
	}
	faults.clear()
	n, err := e.h.Rewrite(ctx, s.ID, RewriteParams{Seq: 0, Text: "again"})
	if err != nil {
		t.Fatal(err)
	}
	if done := e.waitRoundsDone(t, n.ID, 1); done.EndReason != "natural" || countSessions(t, db) != 2 {
		t.Fatalf("the rewrite goes through once nothing fails: %+v", done)
	}
}

// 改写重发的结果都在库里: 新会话, 复制的历史, 排着的第一条输入 (连同屏幕), 手工标题与原会话的归档在一个事务里落库; 这一轮还没开出来
// 进程就关了, 重启之后 (同一个库上的新 Harness) 照常开跑, UserPromptSubmit 不再触发.
func TestRewriteRunsAfterARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	var fired atomic.Int32
	submit := hook.Hook{Name: "count", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		fired.Add(1)
		return hook.Output{}, nil
	}}
	cat := testCatalog{"chat": mkRole("chat")}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("reply"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.RegisterHook(submit); err != nil {
		t.Fatal(err)
	}
	e1 := &env{h: first, st: st}
	s, err := first.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	e1.waitRoundsDone(t, s.ID, 1)
	if err := first.Send(ctx, s.ID, SendParams{Text: "second"}); err != nil {
		t.Fatal(err)
	}
	e1.waitRoundsDone(t, s.ID, 2)
	e1.waitState(t, s.ID, session.Stopped)
	if err := first.Rename(ctx, s.ID, "手工标题"); err != nil {
		t.Fatal(err)
	}
	first.seams.beforeBegin = func(int64) { // 过完 hook, 开跑之前进程关闭: 输入留在新会话的队列里
		go first.Close(ctx)
		waitFor(t, "the harness is closing", first.isClosed)
	}
	n, err := first.Rewrite(ctx, s.ID, RewriteParams{Seq: 2, Text: "second again", Screen: "the report page"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first harness stops without beginning the round", func() bool {
		cur, _ := st.Session(ctx, n.ID)
		return first.isClosed() && !first.hasUnit(n.ID) && cur.Round == 1
	})
	if got := fired.Load(); got != 3 {
		t.Fatalf("UserPromptSubmit fired for hello, second and the rewrite: %d", got)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("answered"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.RegisterHook(submit); err != nil {
		t.Fatal(err)
	}
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: second, st: st}
	if done := e2.waitRoundsDone(t, n.ID, 2); done.EndReason != "natural" || e2.reply(done) != "answered" {
		t.Fatalf("the rewritten input runs after the restart: %+v", done)
	}
	if got := fired.Load(); got != 3 {
		t.Fatalf("UserPromptSubmit fires once per input, across restarts: %d", got)
	}
	cur, err := second.Session(ctx, n.ID)
	if err != nil || cur.Title != "手工标题" || !cur.TitleManual {
		t.Fatalf("the original's manual title: %+v %v", cur, err)
	}
	if orig, _ := second.Session(ctx, s.ID); orig.ArchivedAt == nil {
		t.Fatal("the original is archived")
	}
	h := e2.historyText(t, n.ID)
	if !strings.Contains(h, "[user] hello\n") || strings.Contains(h, "[user] second\n") || !strings.Contains(h, "[user] second again\n") ||
		!strings.Contains(h, "the report page") {
		t.Fatalf("the copied history, then the edited text with its screen:\n%s", h)
	}
}
