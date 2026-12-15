package automator

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
)

func TestInvalidHookDoesNotPublishAutomatorConfig(t *testing.T) {
	e, err := NewEngine(nil, &harness.Harness{}, Automator{ID: "demo:old"})
	if err != nil {
		t.Fatal(err)
	}
	before := e.cfg()
	_, err = e.PrepareReconfigure(Automator{ID: "demo:new", Hooks: []hook.Hook{{
		Event:  hook.Event("invalid"),
		Handle: func(context.Context, hook.Input) (hook.Output, error) { return hook.Output{}, nil },
	}}})
	if err == nil || e.cfg() != before {
		t.Fatalf("invalid hook changed active config: %v", err)
	}
}

// 缓存的模板目录与交给调用方的那份互不共享切片: 调用方清掉 Role 提示词 (非开发者模式) 不改到缓存.
func TestCachedTemplatesAreNotSharedWithTheCaller(t *testing.T) {
	e, err := NewEngine(nil, &harness.Harness{}, Automator{ID: "demo:team"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	out := &TeamTemplates{Templates: []TeamTemplate{{ID: "a", Roles: []TeamRole{{Name: "r", Prompt: "secret", Tools: []string{"Read"}}}}}}
	e.setCachedTemplates(ctx, "demo:team", out)
	out.Templates[0].Roles[0].Prompt = ""
	out.Templates[0].Roles[0].Tools[0] = "Write"
	got := e.cachedTemplates(ctx, "demo:team")
	if role := got.Templates[0].Roles[0]; role.Prompt != "secret" || role.Tools[0] != "Read" {
		t.Fatalf("cache follows the caller's edits: %+v", role)
	}
}

// 仅因团队被前序滞留事件挡住而留下的事件, 与挡住它的事件同时重试, 不在每一遍都重新路由; 自身超时的按退避.
func TestEventsWaitingBehindAHeldEventShareItsRetryTime(t *testing.T) {
	e := &Engine{}
	blocked := blockers{}
	retry := time.Now().Add(time.Hour)
	blocked.until(7, retry)
	blocked.until(7, retry.Add(time.Minute)) // 取较早的
	waiting := e.hold(2, nil, nil, map[int64]bool{7: true}, nil, false, blocked.earliest(map[int64]bool{7: true}))
	if !waiting.notBefore.Equal(retry) {
		t.Fatalf("waiting event retries at %v, want the blocker's %v", waiting.notBefore, retry)
	}
	own := e.hold(3, nil, nil, map[int64]bool{8: true}, nil, true, time.Time{})
	if own.notBefore.Before(time.Now()) || own.timeouts != 1 {
		t.Fatalf("a timed-out event backs off: %+v", own)
	}
	if got := blocked.earliest(map[int64]bool{9: true}); !got.IsZero() {
		t.Fatalf("an unblocked team has no retry time: %v", got)
	}
}
