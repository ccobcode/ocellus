package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Input that doesn't match the tool's schema is reported the way Claude Code words InputValidationError.
func TestInputSchemaReportsProblemsLikeClaudeCode(t *testing.T) {
	s, err := CompileInputSchema([]byte(`{"type":"object","properties":{"to":{"type":"string"},"count":{"type":"integer","minimum":0},"tags":{"type":"array","items":{"type":"string"}}},"required":["to"],"additionalProperties":false}`))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		input string
		want  []string
	}{
		{`{"to":"42"}`, nil},
		{`{"to":"42","count":3}`, nil},
		{`{}`, []string{"The required parameter `to` is missing"}},
		{`{"to":"42","prompt":"x"}`, []string{"An unexpected parameter `prompt` was provided"}},
		{`{"to":42}`, []string{"The parameter `to` type is expected as `string` but provided as `integer`"}},
		{`{"to":"42","count":1.5}`, []string{"The parameter `count` type is expected as `integer` but provided as `number`"}},
		{`{"to":"42","tags":["a",1]}`, []string{"The parameter `tags[1]` type is expected as `string` but provided as `integer`"}},
		{`{"to":"42","count":-1}`, []string{"The input is invalid: "}},
		{`[1]`, []string{"The input type is expected as `object` but provided as `array`"}},
	}
	for _, c := range cases {
		err := s.Check([]byte(c.input))
		if c.want == nil {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.input, err)
			}
			continue
		}
		var ie *InputError
		if !errors.As(err, &ie) || !strings.HasPrefix(err.Error(), "InputValidationError: ") {
			t.Errorf("%s: want InputValidationError, got %v", c.input, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q missing from %q", c.input, w, err.Error())
			}
		}
	}
}

// A schema that doesn't close additionalProperties accepts extra parameters; an empty schema accepts anything.
func TestInputSchemaFollowsTheSchema(t *testing.T) {
	open, err := CompileInputSchema([]byte(`{"type":"object","properties":{"a":{"type":"string"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := open.Check([]byte(`{"a":"x","b":1}`)); err != nil {
		t.Fatalf("open schema: %v", err)
	}
	none, err := CompileInputSchema(nil)
	if err != nil || none.Check([]byte(`{"anything":true}`)) != nil {
		t.Fatalf("empty schema: %v", err)
	}
	if _, err := CompileInputSchema([]byte(`{"type":7}`)); err == nil {
		t.Fatal("a broken schema must not compile")
	}
}

// countingHooks 只数 PreToolUse 触发了几次, 其余一律放行.
type countingHooks struct{ pre int }

func (h *countingHooks) PreToolUse(context.Context, ToolCall) ToolHookDecision {
	h.pre++
	return ToolHookDecision{}
}
func (h *countingHooks) PostToolUse(context.Context, ToolCall, ToolResult) ToolHookOutcome {
	return ToolHookOutcome{}
}
func (h *countingHooks) PostToolBatch(context.Context, []BatchCall) BatchHookOutcome {
	return BatchHookOutcome{}
}
func (h *countingHooks) PreCompact(context.Context) string   { return "" }
func (h *countingHooks) PostCompact(context.Context, string) {}

// 入参不合工具 schema 的调用不执行, PreToolUse 不触发, 结果是 Claude Code 的 InputValidationError; 合格的留到执行之前再触发 PreToolUse.
func TestDecideRejectsInputThatBreaksTheToolSchema(t *testing.T) {
	hooks := &countingHooks{}
	tool := &Tool{Name: "Read", Schema: json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}`)}
	l := &loop{spec: Spec{Hooks: hooks}, tools: map[string]*Tool{"Read": tool}}
	batch := l.decide(context.Background(), []ToolCall{
		{ID: "bad", Name: "Read", Input: json.RawMessage(`{"path":"a.go"}`)},
		{ID: "ok", Name: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)},
	})
	want := "InputValidationError: Read failed due to the following issue:\nThe required parameter `file_path` is missing"
	if r := batch[0].Result; r == nil || !r.IsError || r.Output != want {
		t.Fatalf("bad call result = %+v, want %q", r, want)
	}
	if batch[1].Result != nil || batch[1].Decision != DecisionAllow || hooks.pre != 0 {
		t.Fatalf("ok call = %+v, PreToolUse fired %d times before execution", batch[1], hooks.pre)
	}
	if !l.preToolUse(context.Background(), &batch[1]) || hooks.pre != 1 {
		t.Fatalf("PreToolUse fires right before the call runs: %d", hooks.pre)
	}
}
