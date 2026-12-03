package automator_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
)

// subscribeSpy 记下引擎交给 Harness 的生命周期事件订阅 (别的 Harness 方法这里用不到).
type subscribeSpy struct {
	*harness.Harness
	got [][]harness.Subscription
}

func (s *subscribeSpy) SubscribeLifecycle(subs []harness.Subscription) error {
	s.got = append(s.got, subs)
	return nil
}

func (s *subscribeSpy) PrepareHooks([]hook.Hook) (func(), error) { return func() {}, nil }

func (s *subscribeSpy) RegisterHook(hook.Hook) error { return nil }

// 引擎把规则订阅的生命周期事件交给 Harness (Harness 只写这些): 装配期注册时一次, 换配置发布时再一次; tool.completed 带上限定的工具.
// 只有生命周期事件能被规则订阅, 只有 tool.completed 能限定工具.
func TestTheEngineSubscribesTheHarnessToWhatItsRulesWatch(t *testing.T) {
	nop := func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) { return nil, nil }
	spy := &subscribeSpy{}
	flow := automator.Automator{ID: "p:flow", Rules: []automator.Rule{
		{Name: "stop", On: automator.OnHook(string(hook.Stop)), Do: nop},
		{Name: "bash", On: automator.OnHook(harness.ToolCompleted, "Bash"), Do: nop},
		{Name: "goal", On: automator.OnDomain("demo.event"), Do: nop},
	}}
	e, err := automator.NewEngine(nil, spy, flow)
	if err != nil {
		t.Fatal(err)
	}
	if len(spy.got) != 0 {
		t.Fatal("注册之前不订阅")
	}
	if err := e.Register(); err != nil {
		t.Fatal(err)
	}
	want := []harness.Subscription{{Kind: "Stop"}, {Kind: harness.ToolCompleted, Tools: []string{"Bash"}}}
	if len(spy.got) != 1 || !reflect.DeepEqual(spy.got[0], want) {
		t.Fatalf("注册时的订阅: %+v", spy.got)
	}
	publish, err := e.PrepareReconfigure(automator.Automator{ID: "p:flow"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spy.got) != 1 {
		t.Fatal("发布之前不换订阅")
	}
	publish()
	if len(spy.got) != 2 || len(spy.got[1]) != 0 {
		t.Fatalf("发布之后没有规则订阅: %+v", spy.got)
	}
	for _, c := range []struct {
		on  automator.Trigger
		why string
	}{
		{automator.OnHook(string(hook.PreToolUse)), "a rule cannot subscribe to hook event"},
		{automator.OnHook(string(hook.Stop), "Bash"), "subscription can name tools"},
		{automator.OnHook(harness.ToolCompleted, "", "X"), "names an empty tool"},
	} {
		_, err := automator.NewEngine(nil, &subscribeSpy{}, automator.Automator{ID: "p:x", Rules: []automator.Rule{{Name: "r", On: c.on, Do: nop}}})
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%+v: %v, want %q", c.on, err, c.why)
		}
	}
}
