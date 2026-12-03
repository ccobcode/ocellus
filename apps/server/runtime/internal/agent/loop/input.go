package loop

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// InputSchema 封装编译后的工具入参 JSON Schema; 校验失败时返回 Claude Code 风格的 InputValidationError.
type InputSchema struct {
	root     *jsonschema.Schema
	resolved *jsonschema.Resolved
}

// CompileInputSchema 编译工具入参 schema; 空 schema 不作校验.
func CompileInputSchema(raw json.RawMessage) (*InputSchema, error) {
	if len(raw) == 0 {
		return &InputSchema{}, nil
	}
	var root jsonschema.Schema
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("input schema: %w", err)
	}
	resolved, err := root.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("input schema: %w", err)
	}
	return &InputSchema{root: &root, resolved: resolved}, nil
}

// Check 校验调用入参, 失败时返回 *InputError.
func (s *InputSchema) Check(input json.RawMessage) error {
	if s == nil || s.resolved == nil {
		return nil
	}
	var instance any = map[string]any{}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &instance); err != nil {
			return inputError("The input is not valid JSON: " + err.Error())
		}
	}
	if problems := s.paramProblems(instance); len(problems) > 0 {
		return inputError(problems...)
	}
	if err := s.resolved.Validate(instance); err != nil {
		return inputError("The input is invalid: " + err.Error())
	}
	return nil
}

// paramProblems 检查顶层必填项, 多余属性与参数类型 (错误措辞沿用 Claude Code).
func (s *InputSchema) paramProblems(instance any) []string {
	obj, ok := instance.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("The input type is expected as `object` but provided as `%s`", jsonType(instance))}
	}
	var out []string
	for _, name := range s.root.Required {
		if _, ok := obj[name]; !ok {
			out = append(out, fmt.Sprintf("The required parameter `%s` is missing", name))
		}
	}
	names := make([]string, 0, len(obj))
	for name := range obj {
		names = append(names, name)
	}
	slices.Sort(names)
	closed := forbidsExtra(s.root)
	for _, name := range names {
		prop, known := s.root.Properties[name]
		if !known {
			if closed {
				out = append(out, fmt.Sprintf("An unexpected parameter `%s` was provided", name))
			}
			continue
		}
		if want := schemaTypes(prop); len(want) > 0 && !typeMatches(want, obj[name]) {
			out = append(out, typeProblem(name, want, obj[name]))
			continue
		}
		// 数组元素路径按 name[i] 报告.
		if items, ok := obj[name].([]any); ok {
			if want := schemaTypes(prop.Items); len(want) > 0 {
				for i, v := range items {
					if !typeMatches(want, v) {
						out = append(out, typeProblem(fmt.Sprintf("%s[%d]", name, i), want, v))
					}
				}
			}
		}
	}
	return out
}

func forbidsExtra(s *jsonschema.Schema) bool {
	if s.AdditionalProperties == nil {
		return false
	}
	raw, err := json.Marshal(s.AdditionalProperties)
	return err == nil && string(raw) == "false"
}

func schemaTypes(s *jsonschema.Schema) []string {
	if s == nil {
		return nil
	}
	if s.Type != "" {
		return []string{s.Type}
	}
	return s.Types
}

func typeMatches(want []string, v any) bool {
	got := jsonType(v)
	for _, w := range want {
		if w == got || w == "number" && got == "integer" {
			return true
		}
	}
	return false
}

// jsonType 返回 JSON Schema 类型名 (无小数浮点归为 integer).
func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		if x == math.Trunc(x) && !math.IsInf(x, 0) {
			return "integer"
		}
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

// InputError 封装入参校验问题列表.
type InputError struct{ Problems []string }

func (e *InputError) Error() string { return "InputValidationError: " + strings.Join(e.Problems, "\n") }

// Message 格式化传给模型的 InputValidationError 文本.
func (e *InputError) Message(tool string) string {
	noun := "issue"
	if len(e.Problems) > 1 {
		noun = "issues"
	}
	return fmt.Sprintf("InputValidationError: %s failed due to the following %s:\n%s", tool, noun, strings.Join(e.Problems, "\n"))
}

func inputError(problems ...string) error { return &InputError{Problems: problems} }

func typeProblem(param string, want []string, v any) string {
	return fmt.Sprintf("The parameter `%s` type is expected as `%s` but provided as `%s`", param, strings.Join(want, " | "), jsonType(v))
}
