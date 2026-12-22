package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// fakeCheckpoints 记下快照与恢复, 提交就是序号.
type fakeCheckpoints struct {
	mu        sync.Mutex
	snapshots []string
	restored  []string
}

func (f *fakeCheckpoints) Enabled(int64) bool { return true }
func (f *fakeCheckpoints) Release(int64)      {}

func (f *fakeCheckpoints) Snapshot(_ context.Context, _ int64, msg string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshots = append(f.snapshots, msg)
	return strings.Repeat(string(rune('a'+len(f.snapshots))), 40), nil
}

func (f *fakeCheckpoints) Restore(_ context.Context, _ int64, commit string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restored = append(f.restored, commit)
	return strings.Repeat("f", 40), nil
}

func (f *fakeCheckpoints) Changed(context.Context, int64, string, string, int) ([]string, error) {
	return []string{"M\ta.txt"}, nil
}

// 分叉带上历史, 原会话不动; 回退到某条人的输入之前只带它之前的; 不是人的输入不能回退; 分叉出来的会话接着对话.
// 每一轮开始时给工作空间打快照, 记在这一轮第一条消息上, 分叉时随历史复制; 恢复文件时工作空间里不能有会话在跑.
func TestForkRewindAndCheckpoints(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var last loop.Request
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		last = req
		mu.Unlock()
		return text("reply"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	cps := &fakeCheckpoints{}
	e.h.checkpts = cps
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Title: "原会话", Input: "first"})
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "second"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	e.waitState(t, s.ID, session.Stopped)

	cp, err := e.h.Checkpoints(ctx, s.ID)
	if err != nil || len(cp) != 2 || cp[0].Seq != 0 || cp[1].Seq != 2 || len(cps.snapshots) != 2 {
		t.Fatalf("每一轮开始一个快照, 记在这一轮第一条消息上: %+v %v (%d)", cp, err, len(cps.snapshots))
	}

	whole, err := e.h.Fork(ctx, s.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Title != "原会话" || whole.ParentSessionID != nil {
		t.Fatalf("分叉出顶层会话: %+v", whole)
	}
	if got := e.historyText(t, whole.ID); got != e.historyText(t, s.ID) {
		t.Fatalf("带上全部历史:\n%s\n---\n%s", got, e.historyText(t, s.ID))
	}

	rewound, err := e.h.Fork(ctx, s.ID, 2) // 回退到 "second" 之前
	if err != nil {
		t.Fatal(err)
	}
	if h := e.historyText(t, rewound.ID); !strings.Contains(h, "first") || strings.Contains(h, "second") {
		t.Fatalf("只带回退点之前的:\n%s", h)
	}
	if cp, _ := e.h.Checkpoints(ctx, rewound.ID); len(cp) != 1 || cp[0].Seq != 0 {
		t.Fatalf("快照随历史复制: %+v", cp)
	}
	if _, err := e.h.Fork(ctx, s.ID, 1); !errors.Is(err, ErrBadForkPoint) {
		t.Fatalf("助手的消息不能回退: %v", err)
	}

	if err := e.h.Send(ctx, rewound.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, rewound.ID, 1)
	mu.Lock()
	texts := userTexts(last)
	mu.Unlock()
	if strings.Join(texts, ",") != "first,again" {
		t.Fatalf("分叉出来的会话在复制的历史上接着对话: %q", texts)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "second") || strings.Contains(h, "again") {
		t.Fatal("原会话不动")
	}

	e.waitState(t, rewound.ID, session.Stopped)
	backup, err := e.h.RestoreFiles(ctx, s.ID, cp[0].Commit)
	if err != nil || backup == "" || len(cps.restored) != 1 {
		t.Fatalf("恢复文件: %q %v", backup, err)
	}
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "busy"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.RestoreFiles(ctx, whole.ID, cp[0].Commit); !errors.Is(err, ErrWorkspaceBusy) {
		t.Fatalf("工作空间里有会话在跑时拒绝: %v", err)
	}
}

// 分叉与改写重发沿用源会话的内部标记: 复制出的历史对其他会话同样不可见, 公开会话复制出来仍公开.
func TestForkAndRewriteKeepTheInternalMark(t *testing.T) {
	for _, internal := range []bool{true, false} {
		t.Run(fmt.Sprintf("internal=%v", internal), func(t *testing.T) {
			m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) { return text("reply"), nil }}
			e, _ := newEnvFull(t, openDB(t), m, Config{}, nil, mkRole("chat"))
			ctx := context.Background()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "first", Internal: internal})
			if err != nil {
				t.Fatal(err)
			}
			e.waitRoundsDone(t, s.ID, 1)
			e.waitState(t, s.ID, session.Stopped)
			forked, err := e.h.Fork(ctx, s.ID, -1)
			if err != nil {
				t.Fatal(err)
			}
			rewritten, err := e.h.Rewrite(ctx, s.ID, RewriteParams{Seq: 0, Text: "again"})
			if err != nil {
				t.Fatal(err)
			}
			for what, id := range map[string]int64{"fork": forked.ID, "rewrite": rewritten.ID} {
				if got, err := e.st.Session(ctx, id); err != nil || got.Internal != internal {
					t.Fatalf("%s: %+v %v", what, got, err)
				}
			}
			e.waitRoundsDone(t, rewritten.ID, 1)
		})
	}
}
