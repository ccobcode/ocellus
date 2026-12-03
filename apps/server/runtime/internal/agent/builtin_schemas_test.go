package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/agent/webfetch"
)

// builtinSchemas 是装配根注册的全部内置工具 (含 Ocellus 作用域的) 的入参 schema, 按工具名.
func builtinSchemas(t *testing.T) map[string]*jsonschema.Schema {
	t.Helper()
	reg := tool.NewRegistry()
	for _, register := range []func(*tool.Registry) error{harness.RegisterBuiltins, func(r *tool.Registry) error { return fstools.Register(r) },
		func(r *tool.Registry) error { return webfetch.Register(r, nil) }} {
		if err := register(reg); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range agentTools(&agentScope{}) {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	out := map[string]*jsonschema.Schema{}
	for _, name := range reg.Names() {
		d, _ := reg.Get(name)
		var s jsonschema.Schema
		if err := json.Unmarshal(d.Schema, &s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = &s
	}
	return out
}

// idParam 认出写 id 的参数名: id, to, …_id, …_ids, …Id, 以及步骤依赖的 addBlocks 与 addBlockedBy.
var idParam = regexp.MustCompile(`^(id|to|addBlocks|addBlockedBy)$|_ids?$|Id$`)

// 内置工具的 id 参数在 schema 里都是 string (tool.ID), 数组的元素也是.
func TestEveryBuiltinIDParameterIsAString(t *testing.T) {
	ids := 0
	for name, s := range builtinSchemas(t) {
		for param, p := range s.Properties {
			if !idParam.MatchString(param) {
				continue
			}
			ids++
			if p.Items != nil {
				p = p.Items
			}
			if p.Type != "string" {
				t.Errorf("%s.%s 应当是 string, 得到 %q", name, param, p.Type)
			}
		}
	}
	if ids < 8 {
		t.Fatalf("只认出 %d 个 id 参数: 工具或参数名变了, 守卫没有生效", ids)
	}
}

// 内置工具的 schema 同 Claude Code 的写法: 哪一层的类型里都没有 null, 不许多余的参数.
func TestBuiltinSchemasHaveNoNullTypesAndNoExtraParameters(t *testing.T) {
	var walk func(where string, s *jsonschema.Schema)
	walk = func(where string, s *jsonschema.Schema) {
		if s == nil {
			return
		}
		if s.Type == "null" || slices.Contains(s.Types, "null") {
			t.Errorf("%s 的类型里有 null", where)
		}
		for name, p := range s.Properties {
			walk(where+"."+name, p)
		}
		walk(where+"[]", s.Items)
	}
	for name, s := range builtinSchemas(t) {
		walk(name, s)
		if raw, _ := json.Marshal(s.AdditionalProperties); string(raw) != "false" {
			t.Errorf("%s 应当不许多余的参数: additionalProperties = %s", name, raw)
		}
	}
}

// 结构体推断不出的约束 (取值, 条数, 范围, 缺省值) 与必填参数写在 schema 里, loop 执行之前按它校验.
func TestBuiltinSchemasKeepTheirConstraints(t *testing.T) {
	schemas := builtinSchemas(t)
	prop := func(tool, path string) *jsonschema.Schema {
		s := schemas[tool]
		for _, part := range strings.Split(path, ".") {
			if s == nil {
				break
			}
			if part == "[]" {
				s = s.Items
				continue
			}
			s = s.Properties[part]
		}
		if s == nil {
			t.Fatalf("%s 没有 %s", tool, path)
		}
		return s
	}
	num := func(f *float64) string {
		if f == nil {
			return "-"
		}
		return fmt.Sprint(*f)
	}
	count := func(n *int) string {
		if n == nil {
			return "-"
		}
		return fmt.Sprint(*n)
	}
	for _, c := range []struct {
		tool, path, got, want string
	}{
		{"StepUpdate", "status", fmt.Sprint(prop("StepUpdate", "status").Enum), "[pending in_progress completed deleted]"},
		{"BugReportCreate", "category", fmt.Sprint(prop("BugReportCreate", "category").Enum), "[behavior product]"},
		{"AskUserQuestion", "questions", count(prop("AskUserQuestion", "questions").MinItems) + ".." + count(prop("AskUserQuestion", "questions").MaxItems), "1..4"},
		{"AskUserQuestion", "questions.[].options", count(prop("AskUserQuestion", "questions.[].options").MinItems) + ".." + count(prop("AskUserQuestion", "questions.[].options").MaxItems), "2..4"},
		{"AskUserQuestion", "questions.[].multiSelect", string(prop("AskUserQuestion", "questions.[].multiSelect").Default), "false"},
		{"AskUserQuestion", "questions.[] required", strings.Join(prop("AskUserQuestion", "questions.[]").Required, ","), "question,header,options,multiSelect"},
		{"AskUserQuestion", "questions.[].options.[] required", strings.Join(prop("AskUserQuestion", "questions.[].options.[]").Required, ","), "label,description"},
		{"SessionTrace", "offset", num(prop("SessionTrace", "offset").Minimum) + ".." + num(prop("SessionTrace", "offset").Maximum) + " default " + string(prop("SessionTrace", "offset").Default), "0..- default 0"},
		{"SessionTrace", "limit", num(prop("SessionTrace", "limit").Minimum) + ".." + num(prop("SessionTrace", "limit").Maximum) + " default " + string(prop("SessionTrace", "limit").Default), "1..100 default 20"},
		{"Bash", "timeout", num(prop("Bash", "timeout").Minimum) + ".." + num(prop("Bash", "timeout").Maximum), "1..600000"},
		{"Monitor", "timeout_ms", num(prop("Monitor", "timeout_ms").Minimum) + ".." + num(prop("Monitor", "timeout_ms").Maximum) + " default " + string(prop("Monitor", "timeout_ms").Default), "1000..3.6e+06 default 300000"},
	} {
		if c.got != c.want {
			t.Errorf("%s.%s: %s, 想要 %s", c.tool, c.path, c.got, c.want)
		}
	}
	for name, want := range map[string]string{
		"SessionSpawn": "description,prompt", "SendMessage": "to,message", "ScheduleWakeup": "delaySeconds,reason,prompt", "Skill": "skill", "TaskStop": "task_id", "Bash": "command", "Monitor": "command,description",
		"StepCreate": "subject", "StepUpdate": "stepId", "StepGet": "stepId",
		"BugReportCreate": "category,title,what_happened,user_said,repro", "AskUserQuestion": "questions", "SessionTrace": "", "StepList": "", "SessionList": "",
	} {
		if got := strings.Join(schemas[name].Required, ","); got != want {
			t.Errorf("%s 的必填参数: %q, 想要 %q", name, got, want)
		}
	}
}
