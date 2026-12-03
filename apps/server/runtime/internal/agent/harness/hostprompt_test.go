package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// noteWorkspaces 给出工作空间的执行环境与须知 (只用到这两项).
type noteWorkspaces struct {
	Workspaces
	env, note map[int64]string
}

func (w noteWorkspaces) Environment(id int64) string   { return w.env[id] }
func (w noteWorkspaces) WorkspaceNote(id int64) string { return w.note[id] }

// withDefaultConfig 给手搭的 Harness 换上默认配置 (系统提示里的自称取自它).
func withDefaultConfig(h *Harness) *Harness {
	c := DefaultConfig()
	h.conf.Store(&c)
	return h
}

// 自称取运行设置的助手名字, 下一次取系统提示就换上; Role 名仍是 agent.
func TestTheIdentityTakesTheAssistantName(t *testing.T) {
	h := withDefaultConfig(&Harness{workspaces: noteWorkspaces{}, catalog: testCatalog{}, tools: builtinRegistry()})
	c := DefaultConfig()
	c.AssistantName = "Sentinel"
	h.conf.Store(&c)
	got := h.CorePrompt(role.Base)
	if !strings.HasPrefix(got, "# Core\n\nYou are Sentinel, an agent for research and code engineering.") || strings.Contains(got, "Agent") {
		t.Fatalf("自称: %q", got)
	}
	if info := h.RoleInfo(role.Base); info.DisplayName != "Sentinel" {
		t.Fatalf("BaseRole 的显示名: %q", info.DisplayName)
	}
	if info := h.RoleInfo(&role.Role{Name: "kit:writer", DisplayName: "写手"}); info.DisplayName != "写手" {
		t.Fatalf("别的 Role 用声明的显示名: %q", info.DisplayName)
	}
}

// 系统提示只有说明, 一个命名空间一块: 宿主的 "# Core" 依次是宿主说明, 宿主自己的 Role 的提示, Mentions, Skills, MCP 与 "## Plugins" 的用法;
// 同一个 Role 在不同工作空间里一样. 插件的 Role 不进宿主一节 (那里只指向插件的一节), 正文原样放在 "# Plugins.<插件>" 一块里.
func TestTheSystemPromptHasOneBlockPerNamespace(t *testing.T) {
	ws := noteWorkspaces{
		env:  map[int64]string{7: "os: Linux 沙箱\nworkspace: /workspace"},
		note: map[int64]string{7: "先读 README"},
	}
	h := withDefaultConfig(&Harness{
		plugins: pluginKinds{{Plugin: "kit", Kind: "kit/fact", Label: "事实"}}, workspaces: ws, catalog: testCatalog{},
		mcp: fakeMCP{instructions: map[string]string{"srv": "先调 echo"}},
	})
	host := h.systemPrompt(&role.Role{Name: "agent", Prompt: "You are Agent."})
	want := strings.Join([]string{"# Core", identity("Agent"), toolUsePrompt, "You are Agent.", mentionPrompt, skillsPrompt, mcpPrompt, pluginsPrompt}, "\n\n")
	if len(host) != 1 || host[0] != want {
		t.Fatalf("宿主自己的 Role 只有宿主一块, 只有说明:\n%s", strings.Join(host, "\n----\n"))
	}
	for _, data := range []string{"Linux 沙箱", "先读 README", "先调 echo", "@{fact:key}"} {
		if strings.Contains(host[0], data) {
			t.Fatalf("数据不在系统提示里 (%s):\n%s", data, host[0])
		}
	}

	plug := h.systemPrompt(&role.Role{Name: "kit:planner", Prompt: "## Role\n\nYou plan."})
	if len(plug) != 2 || plug[1] != "# Plugins.kit\n\n## Role\n\nYou plan." {
		t.Fatalf("插件的 Role 另成一块:\n%s", strings.Join(plug, "\n----\n"))
	}
	if strings.Contains(plug[0], "You plan.") ||
		!strings.Contains(plug[0], identity("Agent")+"\n\n"+toolUsePrompt+"\n\nYour role in this session comes from the kit plugin; its instructions are in the `# Plugins.kit` section.\n\n"+mentionPrompt) {
		t.Fatalf("宿主一块只指向插件的一节:\n%s", plug[0])
	}
	if got := h.systemPrompt(&role.Role{Name: "kit:empty"}); len(got) != 1 || strings.Contains(got[0], "Plugins.kit") {
		t.Fatalf("插件的 Role 没有提示时没有插件一块, 也不指向它: %q", got)
	}

	bare := withDefaultConfig(&Harness{workspaces: ws}).CorePrompt(&role.Role{Name: "chat"})
	if bare != "# Core\n\n"+identity("Agent")+"\n\n"+toolUsePrompt+"\n\n"+mentionPrompt {
		t.Fatalf("都没有时只有宿主说明与 Mentions: %q", bare)
	}
}

// 宿主的快照类领域: 账本为空建基线; environment 按键写增量 (回复语言是其中一行), project 改了全量覆盖, skill-listing / mcp / plugin-mentions
// 增删写增量; 没变不说. 基线加上增量写出的改动等价于新的全量: 增量列出了每一项变化.
func TestHostSnapshotDomainsBaselineThenDeltas(t *testing.T) {
	ws := noteWorkspaces{env: map[int64]string{7: "os: Linux\ncwd: \"/w\""}, note: map[int64]string{7: "先读 README"}}
	h := &Harness{workspaces: ws, catalog: testCatalog{}, plugins: pluginKinds{{Plugin: "kit", Kind: "kit/fact", Label: "事实"}},
		mcp: fakeMCP{instructions: map[string]string{"srv": "先调 echo"}}}
	h.conf.Store(&Config{ReplyLanguage: "zh-CN"})
	o := &Occasion{Session: &session.Session{WorkspaceID: 7}, Role: &role.Role{Name: "chat"}}
	say := func(d Snapshot, known json.RawMessage) (Contribution, json.RawMessage) {
		t.Helper()
		now, ok := d.Now(context.Background(), o)
		if !ok {
			t.Fatalf("%T: nothing now", d)
		}
		raw, _ := json.Marshal(now)
		return d.Diff(known, now), raw
	}
	text := func(c Contribution) string { got, _ := reminderText(c.Parts[0].Text); return got }

	env := environmentContext{h: h}
	c, known := say(env, nil)
	if c.Op != Baseline || !strings.Contains(text(c), "os: Linux") || !strings.Contains(text(c), "language: Simplified Chinese") {
		t.Fatalf("environment baseline: %+v", c)
	}
	if c, _ := say(env, known); len(c.Parts) != 0 {
		t.Fatalf("unchanged environment says nothing: %+v", c)
	}
	h.conf.Store(&Config{ReplyLanguage: "en"})
	ws.env[7] = "os: Linux sandbox\ncwd: \"/w\""
	if c, _ := say(env, known); c.Op != Delta || !strings.Contains(text(c), "os: Linux sandbox") || !strings.Contains(text(c), "language: English") || strings.Contains(text(c), "cwd") {
		t.Fatalf("environment delta names each changed key: %+v", c)
	}

	project := projectContext{h: h}
	c, known = say(project, nil)
	if c.Op != Baseline || !strings.Contains(text(c), "先读 README") {
		t.Fatalf("project baseline: %+v", c)
	}
	ws.note[7] = "先读 CONTRIBUTING"
	if c, _ := say(project, known); c.Op != Overwrite || !strings.Contains(text(c), "replaces the earlier copy") || !strings.Contains(text(c), "先读 CONTRIBUTING") {
		t.Fatalf("project overwrite: %+v", c)
	}

	mcp := mcpContext{h: h}
	c, known = say(mcp, nil)
	if c.Op != Baseline || !strings.Contains(text(c), "### srv\n先调 echo") {
		t.Fatalf("mcp baseline: %+v", c)
	}
	h.mcp = fakeMCP{instructions: map[string]string{"other": "只读"}}
	if c, _ := say(mcp, known); c.Op != Delta || !strings.Contains(text(c), "other connected") || !strings.Contains(text(c), "srv disconnected") {
		t.Fatalf("mcp delta: %+v", c)
	}

	mentions := pluginMentionsContext{h: h}
	c, known = say(mentions, nil)
	if c.Op != Baseline || !strings.Contains(text(c), "- kit: 事实 @{fact:key}") {
		t.Fatalf("plugin-mentions baseline: %+v", c)
	}
	h.plugins = pluginKinds{}
	if c, _ := say(mentions, known); c.Op != Delta || !strings.Contains(text(c), "Plugin kit was disabled") {
		t.Fatalf("plugin-mentions delta: %+v", c)
	}
}

type promptCatalog struct {
	testCatalog
	prompts []role.PluginPrompt
}

func (c *promptCatalog) PluginPrompts() []role.PluginPrompt { return c.prompts }

func TestPluginDataPromptReachesEveryRoleIndependentlyOfTeamPrompt(t *testing.T) {
	cat := &promptCatalog{prompts: []role.PluginPrompt{{Plugin: "motive", Text: "项目数据说明"}, {Plugin: "other", Text: "另一份公共说明"}}}
	h := withDefaultConfig(&Harness{workspaces: noteWorkspaces{}, catalog: cat})
	for _, r := range []*role.Role{
		{Name: "agent", Prompt: "普通会话"},
		{Name: "motive:writer", Prompt: "完整替换的团队契约"},
		{Name: "motive:empty"},
		{Name: "other:reader", Prompt: "另一个团队"},
		{Name: "third:worker", Prompt: "没有公共说明的团队"},
	} {
		got := h.systemPrompt(r)
		joined := strings.Join(got, "\n\n")
		if strings.Count(joined, "项目数据说明") != 1 || strings.Count(joined, "# Plugins.motive\n\n") != 1 || !strings.Contains(got[0], "You are Agent,") {
			t.Fatalf("%s 的公共说明与身份: %v", r.Name, got)
		}
		if strings.Contains(got[0], "项目数据说明") || !strings.Contains(joined, "另一份公共说明") {
			t.Fatalf("公共说明各在自己的插件块: %v", got)
		}
		if r.Name == "motive:writer" && got[1] != "# Plugins.motive\n\n项目数据说明\n\n完整替换的团队契约" {
			t.Fatalf("公共说明先于团队契约: %v", got)
		}
	}
	cat.prompts = nil
	if got := h.systemPrompt(&role.Role{Name: "agent"}); len(got) != 1 || strings.Contains(strings.Join(got, ""), "项目数据说明") {
		t.Fatalf("卸载后公共说明不残留: %v", got)
	}
}
