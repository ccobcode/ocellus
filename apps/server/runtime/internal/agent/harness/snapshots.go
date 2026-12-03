package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 宿主快照类上下文领域 (见 Snapshot): 首轮建立基线, 后续每轮开始时按变化发送增量或覆盖; 提示正文使用英文.

// Entry 为清单类快照状态的条目, 按 Key 比对差异 (见 ListDiff).
type Entry struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

func deltaOf(parts []string) Contribution {
	if len(parts) == 0 {
		return Contribution{}
	}
	return Contribution{Parts: []loop.Part{reminderPart(strings.Join(parts, "\n\n"))}, Op: Delta}
}

// ListDiff 按 Key 比对 was 与 now, 返回新增, 移除与变更条目 (移除项保留 was 顺序, 其余保留 now 顺序).
func ListDiff(was, now []Entry) (added, removed, changed []Entry) {
	old := map[string]string{}
	for _, e := range was {
		old[e.Key] = e.Text
	}
	cur := map[string]bool{}
	for _, e := range now {
		cur[e.Key] = true
		text, ok := old[e.Key]
		switch {
		case !ok:
			added = append(added, e)
		case text != e.Text:
			changed = append(changed, e)
		}
	}
	for _, e := range was {
		if !cur[e.Key] {
			removed = append(removed, e)
		}
	}
	return added, removed, changed
}

// KnownEntries 从账本解码条目列表; 空值或解码失败返回 ok=false (触发基线).
func KnownEntries(known json.RawMessage) ([]Entry, bool) {
	var was []Entry
	if known == nil || json.Unmarshal(known, &was) != nil {
		return nil, false
	}
	return was, true
}

// Reminder 构造纯文本 <system-reminder> 片段.
func Reminder(text string) loop.Part { return reminderPart(text) }

// Fingerprint 计算文本状态指纹, 用于全量覆盖类快照的变更检测.
func Fingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

type textState struct {
	Hash string `json:"hash"`
	text string
}

// TextDiff 比对指纹类文本状态: 首轮非空建立基线, 变更时以 Overwrite 全量覆盖 (lead 为基线前导, name 为覆盖提示名).
func TextDiff(known json.RawMessage, text, lead, name string) Contribution {
	var was textState
	if known == nil || json.Unmarshal(known, &was) != nil {
		if text == "" {
			return Contribution{}
		}
		return Contribution{Parts: []loop.Part{reminderPart(lead + "\n\n" + text)}, Op: Baseline}
	}
	if was.Hash == Fingerprint(text) {
		return Contribution{}
	}
	if text == "" {
		return Contribution{Parts: []loop.Part{reminderPart(fmt.Sprintf("The %s shown earlier no longer exist.", name))}, Op: Overwrite}
	}
	return Contribution{Parts: []loop.Part{reminderPart(fmt.Sprintf("The %s were rewritten; this replaces the earlier copy.\n\n%s\n\n%s", name, lead, text))}, Op: Overwrite}
}

// TextState 封装全文及其指纹.
func TextState(text string) any { return textState{Hash: Fingerprint(text), text: text} }

// TextOf 返回 TextState 保存的全文.
func TextOf(state any) string { return state.(textState).text }

// environmentContext 注入执行环境与回复语言 (environment 领域, 沿用 Claude Code 语义), 按键发送增量.
type environmentContext struct{ h *Harness }

func (c environmentContext) register(l *lifecycle) { l.onSnapshot("environment", c) }

func (c environmentContext) Now(_ context.Context, o *Occasion) (any, bool) {
	var lines []string
	if c.h.workspaces != nil {
		if env := c.h.workspaces.Environment(o.Session.WorkspaceID); env != "" {
			lines = strings.Split(env, "\n")
		}
	}
	if cfg := c.h.cfg(); cfg != nil {
		if l := languageLine(cfg.ReplyLanguage); l != "" {
			lines = append(lines, l)
		}
	}
	entries := make([]Entry, 0, len(lines))
	for _, line := range lines {
		key, text, _ := strings.Cut(line, ": ")
		entries = append(entries, Entry{Key: key, Text: text})
	}
	return entries, len(entries) > 0
}

func (environmentContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.([]Entry)
	was, ok := KnownEntries(known)
	if !ok {
		var b strings.Builder
		b.WriteString("Environment:")
		for _, e := range cur {
			fmt.Fprintf(&b, "\n%s: %s", e.Key, e.Text)
		}
		return Contribution{Parts: []loop.Part{reminderPart(b.String())}, Op: Baseline}
	}
	added, removed, changed := ListDiff(was, cur)
	if len(added)+len(removed)+len(changed) == 0 {
		return Contribution{}
	}
	var b strings.Builder
	b.WriteString("The environment changed since it was shown earlier:")
	for _, e := range changed {
		fmt.Fprintf(&b, "\n%s: %s", e.Key, e.Text)
	}
	for _, e := range added {
		fmt.Fprintf(&b, "\n%s: %s (new)", e.Key, e.Text)
	}
	for _, e := range removed {
		fmt.Fprintf(&b, "\n%s: (no longer set)", e.Key)
	}
	return Contribution{Parts: []loop.Part{reminderPart(b.String())}, Op: Delta}
}

// projectContext 注入工作空间 AGENTS.md 与工作空间须知 (project 领域, 全量覆盖).
type projectContext struct{ h *Harness }

func (c projectContext) register(l *lifecycle) { l.onSnapshot("project", c) }

func (c projectContext) Now(_ context.Context, o *Occasion) (any, bool) {
	if c.h.workspaces == nil {
		return nil, false
	}
	return TextState(strings.TrimSpace(c.h.workspaces.WorkspaceNote(o.Session.WorkspaceID))), true
}

func (projectContext) Diff(known json.RawMessage, now any) Contribution {
	return TextDiff(known, now.(textState).text, "Project instructions are shown below. Be sure to adhere to these instructions.", "project instructions")
}

// skillListingContext 注入当前 Role 在工作空间内可见的 Skill 清单 (skill-listing 领域, 按键发送增量).
type skillListingContext struct{ h *Harness }

func (c skillListingContext) register(l *lifecycle) { l.onSnapshot("skill-listing", c) }

func (c skillListingContext) Now(_ context.Context, o *Occasion) (any, bool) {
	if c.h.catalog == nil {
		return nil, false
	}
	skills := c.h.catalog.SkillsFor(o.Role, o.Session.WorkspaceID)
	entries := make([]Entry, 0, len(skills))
	for _, s := range skills {
		entries = append(entries, Entry{Key: s.Name, Text: s.Listing()})
	}
	return entries, true
}

func (skillListingContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.([]Entry)
	listing := func(lead string, entries []Entry) string {
		var b strings.Builder
		b.WriteString(lead)
		for _, e := range entries {
			fmt.Fprintf(&b, "\n- %s: %s", e.Key, e.Text)
		}
		return b.String()
	}
	was, ok := KnownEntries(known)
	if !ok {
		if len(cur) == 0 {
			return Contribution{}
		}
		return Contribution{Parts: []loop.Part{reminderPart(listing("The following skills are available for use with the Skill tool:\n", cur))}, Op: Baseline}
	}
	added, removed, changed := ListDiff(was, cur)
	var parts []string
	if len(added) > 0 {
		parts = append(parts, listing("The following skills are also available for use with the Skill tool, in addition to the skills listed earlier:\n", added))
	}
	if len(changed) > 0 {
		parts = append(parts, listing("These skills' descriptions changed:\n", changed))
	}
	if len(removed) > 0 {
		names := make([]string, 0, len(removed))
		for _, e := range removed {
			names = append(names, e.Key)
		}
		parts = append(parts, "These skills are no longer available: "+strings.Join(names, ", "))
	}
	return deltaOf(parts)
}

// toolsContext 追踪会话每轮绑定的工具集合 (tools 领域, 沿用 Claude Code 语义): 工具定义已在请求 tools 中提供, 首轮仅记录基线, 后续发送增删增量.
type toolsContext struct{ h *Harness }

func (c toolsContext) register(l *lifecycle) { l.onSnapshot("tools", c) }

func (c toolsContext) Now(ctx context.Context, o *Occasion) (any, bool) {
	if o.Role == nil {
		return nil, false
	}
	tools, err := c.h.sessionTools(ctx, o.Session, o.Role)
	if err != nil {
		slog.Warn("resolve the session's available tools", "session", o.Session.ID, "err", err)
		return nil, false
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.def.Name)
	}
	return names, true
}

func (toolsContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.([]string)
	var was []string
	if known == nil || json.Unmarshal(known, &was) != nil {
		return Contribution{Op: Baseline}
	}
	added := slices.DeleteFunc(slices.Clone(cur), func(n string) bool { return slices.Contains(was, n) })
	removed := slices.DeleteFunc(slices.Clone(was), func(n string) bool { return slices.Contains(cur, n) })
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "The following tools are now available:\n"+strings.Join(added, "\n"))
	}
	if len(removed) > 0 {
		parts = append(parts, "The following tools are no longer available in this session. Do not call them:\n"+strings.Join(removed, "\n"))
	}
	return deltaOf(parts)
}

// mcpContext 注入已连接 MCP 服务器的使用说明 (mcp 领域, 按服务器发送增量).
type mcpContext struct{ h *Harness }

func (c mcpContext) register(l *lifecycle) { l.onSnapshot("mcp", c) }

func (c mcpContext) Now(context.Context, *Occasion) (any, bool) {
	if c.h.mcp == nil {
		return nil, false
	}
	notes := c.h.mcp.Instructions()
	entries := make([]Entry, 0, len(notes))
	for server, text := range notes {
		entries = append(entries, Entry{Key: server, Text: text})
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Key, b.Key) })
	return entries, true
}

func (mcpContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.([]Entry)
	section := func(e Entry) string { return fmt.Sprintf("### %s\n%s", e.Key, e.Text) }
	was, ok := KnownEntries(known)
	if !ok {
		if len(cur) == 0 {
			return Contribution{}
		}
		parts := []string{"Usage notes from the connected MCP servers:"}
		for _, e := range cur {
			parts = append(parts, section(e))
		}
		return Contribution{Parts: []loop.Part{reminderPart(strings.Join(parts, "\n\n"))}, Op: Baseline}
	}
	added, removed, changed := ListDiff(was, cur)
	var parts []string
	for _, e := range added {
		parts = append(parts, "MCP server "+e.Key+" connected; its usage notes:\n\n"+section(e))
	}
	for _, e := range changed {
		parts = append(parts, "MCP server "+e.Key+"'s usage notes changed; this replaces its earlier notes:\n\n"+section(e))
	}
	for _, e := range removed {
		parts = append(parts, "MCP server "+e.Key+" disconnected; its tools are gone.")
	}
	return deltaOf(parts)
}

// pluginMentionsContext 注入插件引用标签写法 (plugin-mentions 领域, 按插件发送增量); 短名唯一且不与宿主保留名冲突时使用短名.
type pluginMentionsContext struct{ h *Harness }

func (c pluginMentionsContext) register(l *lifecycle) { l.onSnapshot("plugin-mentions", c) }

func (c pluginMentionsContext) Now(context.Context, *Occasion) (any, bool) {
	if c.h.plugins == nil {
		return nil, false
	}
	kinds := c.h.plugins.PluginMentionKinds()
	seen := map[string]int{}
	for _, k := range kinds {
		seen[shortKind(k.Kind)]++
	}
	var entries []Entry
	forms := map[string][]string{}
	for _, k := range kinds {
		if _, ok := forms[k.Plugin]; !ok {
			entries = append(entries, Entry{Key: k.Plugin})
		}
		name := k.Kind
		if s := shortKind(k.Kind); seen[s] == 1 && !coreMentionKinds[s] {
			name = s
		}
		forms[k.Plugin] = append(forms[k.Plugin], fmt.Sprintf("%s @{%s:key}", k.Label, name))
	}
	for i := range entries {
		entries[i].Text = strings.Join(forms[entries[i].Key], ", ")
	}
	return entries, true
}

func (pluginMentionsContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.([]Entry)
	lines := func(entries []Entry) string {
		var b strings.Builder
		for _, e := range entries {
			fmt.Fprintf(&b, "\n- %s: %s", e.Key, e.Text)
		}
		return b.String()
	}
	was, ok := KnownEntries(known)
	if !ok {
		if len(cur) == 0 {
			return Contribution{}
		}
		return Contribution{Parts: []loop.Part{reminderPart("Plugin entries use the same tag form as Mentions; the key is the entry id from plugin tool results." + lines(cur))}, Op: Baseline}
	}
	added, removed, changed := ListDiff(was, cur)
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "These plugins were enabled; their entries use these tags:"+lines(added))
	}
	if len(changed) > 0 {
		parts = append(parts, "These plugins' entry tags changed:"+lines(changed))
	}
	for _, e := range removed {
		parts = append(parts, "Plugin "+e.Key+" was disabled; its entry tags no longer apply.")
	}
	return deltaOf(parts)
}
