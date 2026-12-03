package harness

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// maxTurns 数的是一轮里的轮次, 挂起续跑不让它重新计数: 每次续跑都新建 loop, 轮次从历史里算 (这一轮的助手消息数), 续跑时接着数.
func TestMaxTurnsKeepsCountingAcrossSuspendedResumes(t *testing.T) {
	for _, limit := range []int{1, 3} {
		t.Run(fmt.Sprintf("MaxTurns=%d", limit), func(t *testing.T) {
			db := openDB(t)
			var calls atomic.Int32
			m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
				if r == "child" {
					return text("child result"), nil
				}
				calls.Add(1)
				return call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"child","run_in_background":false}`), nil
			}}
			parent := &role.Role{Name: "parent", Prompt: "ROLE:parent", Tools: []string{"SessionSpawn(child)"}, MaxTurns: limit}
			e, _ := newEnvFull(t, db, m, Config{}, nil, parent, mkRole("child"))
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
			got := e.waitRoundsDone(t, s.ID, 1)

			if got.EndReason != "max_turns" {
				t.Fatalf("到上限按 max_turns 结束: %+v", got)
			}
			if n := calls.Load(); int(n) != limit {
				t.Fatalf("MaxTurns=%d 的一轮只该调 %d 次模型 (续跑不重新计数): %d 次", limit, limit, n)
			}
		})
	}
}

// 轮次从历史里算, 重启后续跑接着数, 而不是从头.
func TestMaxTurnsKeepsCountingAcrossARestart(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	parent := &role.Role{Name: "parent", Prompt: "ROLE:parent", Tools: []string{"SessionSpawn(child)"}, MaxTurns: 2}
	cat := testCatalog{"parent": parent, "child": mkRole("child")}
	var calls atomic.Int32
	spawn := func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "child" {
			return text("child result"), nil
		}
		calls.Add(1)
		return call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"child","run_in_background":false}`), nil
	}

	started := make(chan struct{})
	var once sync.Once
	h1, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Workspaces: testWorkspaces{},
		Model: &roleBlocking{blockRole: "child", started: started, once: &once, inner: spawn}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, _ := h1.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	waitFor(t, "父会话挂在第一次 SessionSpawn 上", func() bool { cur, _ := h1.Session(ctx, s.ID); return cur.Suspended() })
	h1.Close(ctx)
	if n := calls.Load(); n != 1 {
		t.Fatalf("重启之前调过一次模型: %d", n)
	}

	h2, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: &scriptModel{handler: spawn}, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "max_turns" {
		t.Fatalf("重启后续跑接着数, 第二个轮次之后到上限: %+v", got)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("MaxTurns=2 的一轮一共只该调两次模型 (重启前一次, 重启后一次): %d 次", n)
	}
}

func TestMaxTurnsMinusOneMeansUnlimited(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		roleTurns, defaultTurns int
		maxTurns, wantInfo      int
	}{
		{name: "role", roleTurns: -1, defaultTurns: 1, maxTurns: 1, wantInfo: -1},
		{name: "default", roleTurns: 0, defaultTurns: -1, maxTurns: 1, wantInfo: -1},
		{name: "maximum", roleTurns: 1000, defaultTurns: 1, maxTurns: -1, wantInfo: 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			var calls atomic.Int32
			m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
				if calls.Add(1) < 3 {
					return call("a", "Read", `{}`), nil
				}
				return text("done"), nil
			}}
			parent := &role.Role{Name: "parent", Prompt: "ROLE:parent", Tools: []string{"Read"}, MaxTurns: tc.roleTurns}
			e, _ := newEnvFull(t, db, m, Config{DefaultMaxTurns: tc.defaultTurns, MaxMaxTurns: tc.maxTurns}, nil, parent)
			if got := e.h.RoleInfo(parent).MaxTurns; got != tc.wantInfo {
				t.Fatalf("生效的 maxTurns=%d, 期望 %d", got, tc.wantInfo)
			}
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
			got := e.waitRoundsDone(t, s.ID, 1)
			if got.EndReason != "natural" || calls.Load() != 3 {
				t.Fatalf("-1 应允许三个轮次后自然结束: end=%s calls=%d", got.EndReason, calls.Load())
			}
		})
	}
}

// 并发名额先来先得. 调大时排队的立刻补上; 调小时在跑的照常跑完, 新的等占用降到容量以下; 排队时取消就放弃排队.
func TestConcurrencySlotsQueueInOrderAndResize(t *testing.T) {
	ctx := context.Background()
	s := newSlots(1)
	_ = s.acquire(ctx)
	queued := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.waiters) }
	got := make(chan int, 2)
	for i := 1; i <= 2; i++ {
		go func() { _ = s.acquire(ctx); got <- i }()
		waitFor(t, "排上队", func() bool { return queued() == i })
	}
	none := func(what string) {
		select {
		case i := <-got:
			t.Fatalf("%s, 却有第 %d 个拿到了", what, i)
		case <-time.After(50 * time.Millisecond):
		}
	}
	none("满了")
	s.resize(2)
	if i := <-got; i != 1 {
		t.Fatalf("先来的先拿到, 得到第 %d 个", i)
	}
	s.resize(1)
	s.release()
	none("调小后占用还没降到容量以下")
	s.release()
	if i := <-got; i != 2 {
		t.Fatalf("得到第 %d 个", i)
	}
	cctx, cancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- s.acquire(cctx) }()
	waitFor(t, "排上队", func() bool { return queued() == 1 })
	cancel()
	if err := <-errc; err == nil || queued() != 0 {
		t.Fatalf("取消要放弃排队: %v, 还有 %d 个在排", err, queued())
	}
}
