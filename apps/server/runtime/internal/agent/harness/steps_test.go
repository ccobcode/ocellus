package harness

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// StepUpdate 的 addBlocks / addBlockedBy 写双边, 在一个事务里: 本步骤阻塞 2, 2 就被本步骤阻塞; 对方步骤不存在是错误, 不写单边.
func TestStepDependenciesAreWrittenOnBothSidesOrNotAtAll(t *testing.T) {
	db := openDB(t)
	results := map[string]string{}
	var mu sync.Mutex
	script := []string{
		`{"subject":"a","description":"da"}`, `{"subject":"b","description":"db"}`, `{"subject":"c","description":"dc"}`,
	}
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		if step > 0 { // 记下上一次工具调用的结果
			for _, p := range req.Messages[len(req.Messages)-1].Parts {
				if p.Type == "tool_result" {
					results[p.ToolUseID] = p.Output
				}
			}
		}
		mu.Unlock()
		switch step {
		case 0, 1, 2:
			return call("c"+string(rune('0'+step)), "StepCreate", script[step]), nil
		case 3:
			return call("u1", "StepUpdate", `{"stepId":"1","addBlocks":["2"]}`), nil // 1 阻塞 2: 2 被 1 阻塞
		case 4:
			return call("u1b", "StepUpdate", `{"stepId":"1","addBlocks":["2"]}`), nil // 已经有的依赖不重复
		case 5:
			return call("u2", "StepUpdate", `{"stepId":"1","addBlockedBy":["3","99"]}`), nil // 99 不存在: 整个更新失败, 连 3 的那一边也不写
		case 6:
			return call("u3", "StepUpdate", `{"stepId":"3","addBlockedBy":["2"],"subject":"c2"}`), nil // 3 被 2 阻塞, 2 阻塞 3
		}
		return text("done"), nil
	}}
	e := newEnv(t, db, m, mkRole("planner", "StepCreate", "StepUpdate"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "planner", Input: "plan"})
	e.waitRoundsDone(t, s.ID, 1)

	steps, err := e.h.Steps(context.Background(), s.ID)
	if err != nil || len(steps) != 3 {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	a, b, c := steps[0], steps[1], steps[2]
	if !slices.Equal(a.Blocks, []int{2}) || len(a.BlockedBy) != 0 {
		t.Errorf("步骤 1 阻塞 2 (不重复), 没有被谁阻塞 (失败的那次更新不能写进来): blocks=%v blockedBy=%v", a.Blocks, a.BlockedBy)
	}
	if !slices.Equal(b.BlockedBy, []int{1}) || !slices.Equal(b.Blocks, []int{3}) {
		t.Errorf("步骤 2 被 1 阻塞, 又阻塞 3 (对方那一边都写了): blocks=%v blockedBy=%v", b.Blocks, b.BlockedBy)
	}
	if !slices.Equal(c.BlockedBy, []int{2}) || len(c.Blocks) != 0 || c.Subject != "c2" {
		t.Errorf("步骤 3 被 2 阻塞 (失败的那次更新没有给它写上 1): blocks=%v blockedBy=%v subject=%q", c.Blocks, c.BlockedBy, c.Subject)
	}
	mu.Lock()
	defer mu.Unlock()
	if r := results["u2"]; r == "" || r == "Updated step #1 (pending)" {
		t.Errorf("对方步骤不存在应报错: %q", r)
	}
}

// 清单状态不触发催办, 不阻止自然结束, 不增加模型调用; 一轮结束时只有全部 completed 的清单整份删除.
func TestStepStateDoesNotControlTheTurnAndOnlyCompletedListsAreCleared(t *testing.T) {
	for _, status := range []string{session.StepPending, session.StepInProgress, session.StepCompleted} {
		t.Run(status, func(t *testing.T) {
			db := openDB(t)
			var calls atomic.Int32
			var mu sync.Mutex
			var result string
			m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
				calls.Add(1)
				switch step {
				case 0:
					return call("create", "StepCreate", `{"subject":"notes"}`), nil
				case 1:
					return call("update", "StepUpdate", fmt.Sprintf(`{"stepId":"1","status":%q}`, status)), nil
				case 2:
					mu.Lock()
					for _, p := range req.Messages[len(req.Messages)-1].Parts {
						if p.Type == "tool_result" {
							result = p.Output
						}
					}
					mu.Unlock()
				}
				return text("paused"), nil
			}}
			e := newEnv(t, db, m, mkRole("planner", "StepCreate", "StepUpdate"))
			s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "planner", Input: "notes"})
			if err != nil {
				t.Fatal(err)
			}
			e.waitRoundsDone(t, s.ID, 1)
			if got := calls.Load(); got != 3 {
				t.Fatalf("step status caused extra model calls: %d", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if want := fmt.Sprintf("Updated step #1 (%s)", status); result != want {
				t.Errorf("tool result: %q, want %q", result, want)
			}
			steps, err := e.h.Steps(context.Background(), s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == session.StepCompleted {
				if len(steps) != 0 {
					t.Fatalf("completed list was not cleared at round end: %+v", steps)
				}
			} else if len(steps) != 1 || steps[0].Status != status {
				t.Fatalf("unfinished list changed at round end: %+v", steps)
			}
		})
	}
}
