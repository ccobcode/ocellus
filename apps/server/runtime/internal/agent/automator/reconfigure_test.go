package automator

import (
	"context"
	"testing"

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
