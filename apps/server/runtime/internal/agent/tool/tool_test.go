package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// ID 在 JSON 里是十进制的字符串, 认前导 # (工具输出里写成 #42); 数字, 空串, 非正数与别的字都不认.
func TestIDIsADecimalStringWithAnOptionalHash(t *testing.T) {
	for raw, want := range map[string]ID{`"42"`: 42, `"#42"`: 42, `" #7 "`: 7} {
		var id ID
		if err := json.Unmarshal([]byte(raw), &id); err != nil || id != want {
			t.Errorf("%s: %d, %v", raw, id, err)
		}
	}
	for _, raw := range []string{`42`, `""`, `"#"`, `"0"`, `"-3"`, `"b7"`, `"4.2"`} {
		var id ID
		if err := json.Unmarshal([]byte(raw), &id); err == nil {
			t.Errorf("%s 应当不认, 得到 %d", raw, id)
		}
	}
	if out, _ := json.Marshal(struct {
		ID ID `json:"id"`
	}{42}); string(out) != `{"id":"42"}` {
		t.Errorf("写出的 id: %s", out)
	}
}

// Typed 由入参结构体推断 schema: ID 与 []ID 是 string, 没有 omitempty 的必填, 不许多余的参数; 解码失败是错误结果, 不调 fn.
func TestTypedInfersTheSchemaAndDecodesTheInput(t *testing.T) {
	type input struct {
		SessionID ID     `json:"session_id" jsonschema:"The session"`
		Others    []ID   `json:"others,omitempty"`
		Note      string `json:"note,omitempty"`
	}
	var got input
	calls := 0
	d := Typed(Def{Name: "Probe", Description: "probe", ReadOnly: true}, func(_ context.Context, _ Env, in input) Result {
		calls++
		got = in
		return Text("ok")
	})
	var schema struct {
		Properties map[string]struct {
			Type        any    `json:"type"`
			Description string `json:"description"`
			Items       *struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
		Required             []string `json:"required"`
		AdditionalProperties *bool    `json:"additionalProperties"`
	}
	if err := json.Unmarshal(d.Schema, &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if p["session_id"].Type != "string" || p["session_id"].Description != "The session" || p["others"].Items == nil || p["others"].Items.Type != "string" ||
		strings.Join(schema.Required, ",") != "session_id" || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		t.Fatalf("schema: %s", d.Schema)
	}
	if !d.ReadOnly || d.Name != "Probe" {
		t.Fatalf("属性丢了: %+v", d)
	}
	if res := d.Call(context.Background(), nil, json.RawMessage(`{"session_id":"#42","others":["7"]}`)); res.IsError || got.SessionID != 42 || len(got.Others) != 1 || got.Others[0] != 7 {
		t.Fatalf("解码: %+v %+v", res, got)
	}
	if res := d.Call(context.Background(), nil, json.RawMessage(`{"session_id":"abc"}`)); !res.IsError || !strings.HasPrefix(res.Output, "Invalid input") || calls != 1 {
		t.Fatalf("解不出的入参: %+v, 调了 %d 次", res, calls)
	}
}

type refined struct {
	Kind  string    `json:"kind"`
	Count *int      `json:"count,omitempty"`
	Tags  []string  `json:"tags,omitempty"`
	Pairs [][]ID    `json:"pairs,omitempty"`
	Extra *struct{} `json:"extra,omitempty"`
}

func (refined) RefineSchema(s *jsonschema.Schema) {
	s.Properties["kind"].Enum = []any{"a", "b"}
	s.Properties["tags"].MaxItems = jsonschema.Ptr(3)
}

// 推断出的 schema 同 Claude Code 的写法: 类型里没有 null (切片是 array, 指针是它指向的类型, 可选只是不进 required);
// 入参类型实现 SchemaRefiner 时由它补上约束.
func TestInferredSchemasHaveNoNullAndTakeTheRefinements(t *testing.T) {
	raw := schemaOf[refined]()
	if strings.Contains(string(raw), "null") {
		t.Fatalf("schema 里有 null: %s", raw)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	p := s.Properties
	if p["count"].Type != "integer" || p["tags"].Type != "array" || p["pairs"].Type != "array" || p["pairs"].Items.Type != "array" ||
		p["pairs"].Items.Items.Type != "string" || p["extra"].Type != "object" || strings.Join(s.Required, ",") != "kind" {
		t.Fatalf("类型: %s", raw)
	}
	if len(p["kind"].Enum) != 2 || p["tags"].MaxItems == nil || *p["tags"].MaxItems != 3 {
		t.Fatalf("约束没补上: %s", raw)
	}
}
