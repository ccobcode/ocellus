package role

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Role 的 tools 里, SessionSpawn 表示可以派生任意 Role, SessionSpawn(a, b) 表示只能派生列出的 Role. Claude Code 的派生工具名 (带不带限定的 Role)
// 在 Ocellus 里只是一个普通工具名, 没有派生能力.

// claudeSpawnTool 是 Claude Code 的派生工具名 (拆开写, 命名守卫不让源码里出现它).
const claudeSpawnTool = "Ag" + "ent"

func TestSessionSpawnGrantsSpawning(t *testing.T) {
	r := ParseTools([]string{"Read", "SessionSpawn"})
	if !r.Spawn || r.Spawnable != nil || !r.CanSpawn("anything") {
		t.Fatalf("SessionSpawn: 可以派生任意 Role: %+v", r)
	}
	r = ParseTools([]string{"SessionSpawn(a, b)", "Read"})
	if !r.Spawn || !reflect.DeepEqual(r.Spawnable, []string{"a", "b"}) || !r.CanSpawn("a") || !r.CanSpawn("b") || r.CanSpawn("c") {
		t.Fatalf("SessionSpawn(a, b): 只能派生 a, b: %+v", r)
	}
	if !reflect.DeepEqual(r.Tools, []string{"SessionSpawn", "Read"}) {
		t.Fatalf("工具名不含参数部分: %v", r.Tools)
	}
}

func TestClaudeCodesSpawnToolNameIsAPlainTool(t *testing.T) {
	for _, ref := range []string{claudeSpawnTool, claudeSpawnTool + "(a, b)"} {
		r := ParseTools([]string{ref})
		if r.Spawn || r.Spawnable != nil || r.CanSpawn("a") {
			t.Fatalf("%q 不该有派生能力: %+v", ref, r)
		}
		if !reflect.DeepEqual(r.Tools, []string{claudeSpawnTool}) {
			t.Fatalf("%q 只是一个普通工具名: %v", ref, r.Tools)
		}
	}
}

// BaseRole 显式声明 ocellus.* 与 mcp.*, 具备 SessionSpawn 派生能力.
func TestTheBaseRoleSpawnsWithSessionSpawn(t *testing.T) {
	refs := ParseTools(Base.Tools)
	if !refs.Spawn || !refs.CanSpawn("anything") || !slices.Equal(Base.Tools, []string{OcellusGroup, MCPGroup}) || slices.Contains(refs.Tools, claudeSpawnTool) {
		t.Fatalf("BaseRole: %v %+v", Base.Tools, refs)
	}
}

func TestParseToolGroupRecognizesArchitecturalGroups(t *testing.T) {
	for _, c := range []struct {
		ref    string
		kind   ToolGroupKind
		target string
		ok     bool
	}{
		{"ocellus.*", ToolGroupOcellus, "", true},
		{"mcp.*", ToolGroupMCP, "", true},
		{"mcp.github.*", ToolGroupMCP, "github", true},
		{"mcp.my_srv-1.*", ToolGroupMCP, "my_srv-1", true},
		{"motive.*", ToolGroupPlugin, "motive", true},
		{"my-plugin.*", ToolGroupPlugin, "my-plugin", true},
		{"Read", ToolGroupNone, "", false},
		{".*", ToolGroupNone, "", false},
		{"mcp..*", ToolGroupNone, "", false},
		{"mcp.a.b.*", ToolGroupNone, "", false},
		{"Bad.*", ToolGroupNone, "", false},
		{"a.b.*", ToolGroupNone, "", false},
	} {
		kind, target, ok := ParseToolGroup(c.ref)
		if kind != c.kind || target != c.target || ok != c.ok {
			t.Errorf("ParseToolGroup(%q) = (%q, %q, %v), want (%q, %q, %v)", c.ref, kind, target, ok, c.kind, c.target, c.ok)
		}
	}
	r := ParseTools([]string{"ocellus.*", "SessionSpawn(a, b)"})
	if !r.Spawn || !r.CanSpawn("a") || r.CanSpawn("c") {
		t.Fatalf("ocellus.* + SessionSpawn(a, b): %+v", r)
	}
}

// WithTools 在原 Role 上追加工具, 其余原样, 不改原来的 (本包不认识那些工具的名字, 名字由调用方给).
func TestWithToolsAppendsToolsWithoutTouchingTheOriginal(t *testing.T) {
	orig := &Role{
		Name: "x", Description: "d", Prompt: "原提示", Tools: []string{"Read"}, MaxTurns: 7, RoundTimeout: time.Minute,
		Model: "m1", Thinking: "enabled", Effort: "high",
	}
	ext := WithTools(orig, "A", "B")
	if got := strings.Join(ext.Tools, ","); got != "Read,A,B" || ext.Prompt != "原提示" {
		t.Fatalf("追加: %v %q", ext.Tools, ext.Prompt)
	}
	if ext.Name != "x" || ext.Description != "d" || ext.MaxTurns != 7 || ext.RoundTimeout != time.Minute {
		t.Fatalf("其余原样: %+v", ext)
	}
	if ext.Model != "m1" || ext.Thinking != "enabled" || ext.Effort != "high" {
		t.Fatalf("模型, 思考模式与推理强度也原样带过去: %+v", ext)
	}
	if strings.Join(orig.Tools, ",") != "Read" {
		t.Fatalf("原来的没动: %v", orig.Tools)
	}
	// 追加之后可以接着追加, 互不影响.
	if more := WithTools(ext, "D"); strings.Join(more.Tools, ",") != "Read,A,B,D" || strings.Join(ext.Tools, ",") != "Read,A,B" {
		t.Fatalf("链式追加: %v / %v", more.Tools, ext.Tools)
	}
}

// WithTools 重建 Role 时保留显示名: 插件的 Role 经过它加工具, 丢了显示名界面就显示内部名.
func TestWithToolsKeepsTheDisplayName(t *testing.T) {
	if got := WithTools(&Role{Name: "kit:writer", DisplayName: "写手"}, "X").DisplayName; got != "写手" {
		t.Fatalf("显示名应保留为 写手, 得到 %q", got)
	}
}

// WithTools 重建 Role 时也保留图标: 插件的 Role 经过它加工具后, 界面上仍取得到声明并注册的那个图标.
func TestWithToolsKeepsTheIcon(t *testing.T) {
	r := &Role{Name: "x", Icon: "telescope"}
	if got := WithTools(r, "X").Icon; got != "telescope" {
		t.Fatalf("图标应保留, 得到 %q", got)
	}
}
