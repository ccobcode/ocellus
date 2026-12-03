package arch

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// Harness 一层 (harness, loop, session, tool, hook) 不认识编排它的领域: 标识符与 SQL 里不出现 automator, goal, task (import 由
// TestAgentLayering 守着, 这里查语义). 编排方投来的输入是 external, 退役是 retired, 订阅是生命周期事件的种类.
//
// claudeCodeTask 是例外: Claude Code 的后台任务契约 (<task-notification>, <task-id>, <task-type>, TaskStop, task id) 用 task 这个词,
// 指子会话与后台 shell, 不是目标领域的任务.
var claudeCodeTask = map[string]bool{
	"taskNotification": true, "TaskID": true, "TaskType": true, "taskState": true, "ocellusScheduledTask": true,
	"taskRef": true, "parseTaskRef": true, "childTask": true, "shellTask": true, "taskStopDef": true, "stopShellTask": true, "stopChildTask": true,
	"BackgroundTask": true, "BackgroundTasks": true, "backgroundTasks": true, "taskList": true,
}

// orchestrationWords 是 Harness 一层不说的词 (标识符按驼峰拆开后的一个词, 不分大小写, 含复数).
var orchestrationWords = map[string]bool{
	"automator": true, "automators": true, "goal": true, "goals": true, "task": true, "tasks": true, "team": true, "teams": true,
}

// sqlLiteral 认出写着 SQL 的字符串字面量.
var sqlLiteral = regexp.MustCompile(`(?is)\b(select|insert\s+into|update|delete\s+from)\b.*\b(from|values|set|where)\b`)

// identWords 把驼峰 (与下划线) 写的标识符拆成小写的词.
func identWords(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case r == '_':
			flush()
			continue
		case unicode.IsUpper(r) && i > 0 && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))):
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

// orchestrationIn 返回标识符里 Harness 一层不说的词 (没有时为空).
func orchestrationIn(name string) string {
	if claudeCodeTask[name] {
		return ""
	}
	for _, w := range identWords(name) {
		if orchestrationWords[w] {
			return w
		}
	}
	return ""
}

func TestHarnessLayersSpeakNoOrchestrationVocabulary(t *testing.T) {
	for _, pkg := range []string{"harness", "loop", "session", "tool", "hook"} {
		scanned := scanGo(t, filepath.Join("..", "agent", pkg), func(name string, f *ast.File) {
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.Ident:
					if w := orchestrationIn(x.Name); w != "" {
						t.Errorf("%s/%s: 标识符 %s 带着 %q (Harness 一层不认识编排它的领域)", pkg, name, x.Name, w)
					}
				case *ast.BasicLit:
					if x.Kind != token.STRING || !sqlLiteral.MatchString(x.Value) {
						return true
					}
					for _, w := range regexp.MustCompile(`[a-z]+`).FindAllString(strings.ToLower(x.Value), -1) {
						if orchestrationWords[w] || strings.Contains(w, "automator") {
							t.Errorf("%s/%s: SQL 里出现 %q: %.80s", pkg, name, w, x.Value)
							break
						}
					}
				}
				return true
			})
		})
		if scanned == 0 {
			t.Fatalf("agent/%s 一个源文件都没扫到: 目录布局变了", pkg)
		}
	}
}

// 守卫本身: 驼峰拆词认得出带这些词的标识符, 只按整词认 (goalkeeper 不算), 放过 Claude Code 的后台任务契约; SQL 字面量认得出, 英文说明不算.
func TestOrchestrationVocabularyDetection(t *testing.T) {
	for name, want := range map[string]string{
		"InputAutomator": "automator", "EndAutomatorGone": "automator", "UsageGoalDraft": "goal", "GoalID": "goal", "taskID": "task",
		"ToolCallOrigin": "", "taskNotification": "", "goalkeeper": "", "HTTPTask": "task", "ReadOnlyOrchestratorGone": "",
	} {
		if got := orchestrationIn(name); got != want {
			t.Errorf("orchestrationIn(%q) = %q, want %q", name, got, want)
		}
	}
	if !sqlLiteral.MatchString("`SELECT id FROM agent_tasks WHERE x`") || !sqlLiteral.MatchString("`UPDATE a SET b`") || sqlLiteral.MatchString(`"Load a Skill when the task matches"`) {
		t.Error("SQL 字面量的认法")
	}
}
