package harness

import (
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
)

// 系统提示仅包含静态说明, 按命名空间分块; 动态数据由快照类上下文领域注入 (见 snapshots.go).

// systemPrompt 按命名空间组装系统提示 ("# Core" 与各 "# Plugins.<plugin>"), 插件 Role 提示并入所属插件节.
func (h *Harness) systemPrompt(r *role.Role) []string {
	out := []string{h.CorePrompt(r)}
	plugin, pluginRole := rolePlugin(r)
	roleIncluded := false
	if h.catalog != nil {
		for _, p := range h.catalog.PluginPrompts() {
			text := p.Text
			if pluginRole && p.Plugin == plugin {
				if r.Prompt != "" {
					text += "\n\n" + r.Prompt
				}
				roleIncluded = true
			}
			out = append(out, pluginSection(p.Plugin)+"\n\n"+text)
		}
	}
	if pluginRole && !roleIncluded && r.Prompt != "" {
		out = append(out, pluginSection(plugin)+"\n\n"+r.Prompt)
	}
	return out
}

// CorePrompt 生成宿主 "# Core" 节 (标题固定), 按当前启用的能力组装对应小节.
func (h *Harness) CorePrompt(r *role.Role) string {
	parts := []string{coreSection, identity(h.cfg().AssistantName), toolUsePrompt}
	if plugin, ok := rolePlugin(r); ok {
		if r.Prompt != "" {
			parts = append(parts, fmt.Sprintf("Your role in this session comes from the %s plugin; its instructions are in the `%s` section.", plugin, pluginSection(plugin)))
		}
	} else if r.Prompt != "" {
		parts = append(parts, r.Prompt)
	}
	parts = append(parts, mentionPrompt)
	if h.memories != nil {
		parts = append(parts, h.memories.Instructions())
	}
	if h.catalog != nil {
		parts = append(parts, skillsPrompt)
	}
	if h.mcp != nil {
		parts = append(parts, mcpPrompt)
	}
	if h.plugins != nil {
		parts = append(parts, pluginsPrompt)
	}
	return strings.Join(parts, "\n\n")
}

const skillsPrompt = `## Skills

Skills are listed in the conversation as they become available. Before following a skill, load its full text with the Skill tool.`

const mcpPrompt = `## MCP

Tools from connected MCP servers are named mcp__<server>__<tool>; their servers' usage notes are in the conversation.`

const pluginsPrompt = `## Plugins

Plugin records you read with tools keep changing while other sessions work. When what you are about to do or decide depends on them being current, read them again first.`

// rolePlugin 解析插件 Role 命名 "<plugin>:<name>".
func rolePlugin(r *role.Role) (string, bool) {
	plugin, _, ok := strings.Cut(r.Name, ":")
	return plugin, ok && plugin != ""
}

const coreSection = "# Core"

func pluginSection(plugin string) string { return "# Plugins." + plugin }

var replyLanguageNames = map[string]string{"en": "English", "zh-CN": "Simplified Chinese"}

func languageLine(lang string) string {
	name := replyLanguageNames[lang]
	if name == "" {
		return ""
	}
	return "language: " + name + " (use it for replies to the user, explanations, notes and user-facing artifacts; keep terms and code identifiers as written)"
}

func identity(name string) string {
	return "You are " + name + ", an agent for research and code engineering."
}

const toolUsePrompt = `Send tool calls that do not depend on each other together in one reply. Read the files you need in one batch, and once the change is worked out, send the edits for all affected files in one batch.`

const mentionPrompt = `## Mentions

These tags, written in plain text, render as clickable links in the console; inside code formatting they stay as written.

- Workspace: @{workspace:ID}
- Session: @{session:ID}
- File: @{file:path} (path relative to the workspace directory)`

// coreMentionKinds 为宿主保留的引用短名, 冲突时插件改用全名.
var coreMentionKinds = map[string]bool{
	"workspace": true, "session": true, "file": true,
}

func shortKind(kind string) string {
	if i := strings.IndexByte(kind, '/'); i >= 0 {
		return kind[i+1:]
	}
	return kind
}
