package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// skillContext 在 RoundInput 处理 "/<name>" Skill 调用, 并在 ContextReset 压缩后重新挂载已加载的 Skill 全文.
type skillContext struct {
	catalog Catalog
	st      *store.Store
}

func (c skillContext) register(l *lifecycle) {
	l.on(RoundInput, skillsSource, c.command)
	l.on(ContextReset, skillsSource, c.reattach)
}

var slashCommand = regexp.MustCompile(`^/([^\s/]+)(?:\s+([\s\S]*))?$`)

// commandInput 报告仅用户输入与定时输入支持 "/<name>" 命令解析.
func commandInput(kind string) bool {
	return kind == session.InputUser || kind == session.InputSchedule
}

// invokedSkill 解析 "/<name> [args]" 形式的可见 Skill 调用.
func invokedSkill(catalog Catalog, s *session.Session, r *role.Role, in *session.Input) (skill.Skill, string, bool) {
	if !commandInput(in.Kind) || instruction(in.Role) {
		return skill.Skill{}, "", false
	}
	m := slashCommand.FindStringSubmatch(strings.TrimSpace(in.Text))
	if m == nil {
		return skill.Skill{}, "", false
	}
	sk, ok := findSkill(catalog, r, s.WorkspaceID, m[1])
	return sk, strings.TrimSpace(m[2]), ok
}

const skillsSource = "skills"

// skillsState 记录 skills 领域账本状态: Loaded 映射当前上下文中的 Skill 名称至内容指纹 (见 skillPrint),
// Name/Args 供控制台还原斜杠命令展示, Names 记录压缩后重挂列表.
type skillsState struct {
	Name   string            `json:"name,omitempty"`
	Args   string            `json:"args,omitempty"`
	Names  []string          `json:"names,omitempty"`
	Loaded map[string]string `json:"loaded,omitempty"`
}

func skillsLoaded(raw json.RawMessage) map[string]string {
	var st skillsState
	_ = json.Unmarshal(raw, &st)
	return st.Loaded
}

func withLoaded(loaded map[string]string, name, text string) map[string]string {
	out := maps.Clone(loaded)
	if out == nil {
		out = map[string]string{}
	}
	out[name] = skillPrint(text)
	return out
}

// command 为 "/<name> [args]" 注入代入参数的 Skill 全文 (沿用 Claude Code 语义); 原始输入由 inputPart 转为命令标签.
func (c skillContext) command(_ context.Context, o *Occasion) Contribution {
	s, args, ok := invokedSkill(c.catalog, o.Session, o.Role, o.Input)
	if !ok {
		return Contribution{}
	}
	text := skillText(s, substituteArguments(s.Body, args))
	return Contribution{Parts: []loop.Part{{Type: "text", Text: text}},
		State: skillsState{Name: s.Name, Args: args, Loaded: withLoaded(skillsLoaded(o.known(skillsSource)), s.Name, text)}}
}

// skillLoaded 在工具结果带 Attach 时生成 skills 领域账本元数据 (由 loopHooks.PostToolUse 挂载).
func (h *Harness) skillLoaded(ctx context.Context, sessionID int64, call loop.ToolCall, res loop.ToolResult) *loop.Origin {
	var in skillIn
	if res.IsError || res.Attach == "" || json.Unmarshal(call.Input, &in) != nil {
		return nil
	}
	raw, err := json.Marshal(skillsState{Loaded: withLoaded(h.loadedSkills(ctx, sessionID), in.Skill, res.Attach)})
	if err != nil {
		return nil
	}
	return &loop.Origin{Source: skillsSource, State: raw}
}

var argRef = regexp.MustCompile(`\$ARGUMENTS\[(\d+)\]|\$ARGUMENTS|\$(\d+)`)

// substituteArguments 按 Claude Code 规则代入 $ARGUMENTS, $ARGUMENTS[N] 与 $N (0 起始, 引号合并); 无占位符且有参数时追加 "ARGUMENTS: ...".
func substituteArguments(body, args string) string {
	fields := splitArgs(args)
	used := false
	out := argRef.ReplaceAllStringFunc(body, func(ref string) string {
		used = true
		sm := argRef.FindStringSubmatch(ref)
		idx := sm[1] + sm[2]
		if idx == "" {
			return args
		}
		n, _ := strconv.Atoi(idx)
		if n < len(fields) {
			return fields[n]
		}
		return ""
	})
	if !used && args != "" {
		out += "\n\nARGUMENTS: " + args
	}
	return out
}

// splitArgs 按空白分词并合并单/双引号包裹片段 (去除引号).
func splitArgs(s string) []string {
	var out []string
	var b strings.Builder
	var quote rune
	in := false
	for _, c := range s {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote, in = c, true
		case quote == 0 && unicode.IsSpace(c):
			if in {
				out = append(out, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteRune(c)
			in = true
		}
	}
	if in {
		out = append(out, b.String())
	}
	return out
}

// reattach 在压缩后按最近加载优先重新挂载 Skill 全文 (沿用 Claude Code <system-reminder> 格式, 受上下文窗口 1/4 与 reattachTotalTokens 约束).
func (c skillContext) reattach(ctx context.Context, o *Occasion) Contribution {
	sessionID, contextWindow := o.Session.ID, o.ContextWindow
	loads, err := c.st.ToolAttachments(ctx, sessionID, skillToolName)
	if err != nil {
		slog.Warn("read the session's loaded skills", "session", sessionID, "err", err)
		return Contribution{}
	}
	// 合并工具加载与 "/<name>" 调用的历史记录, 按消息序号倒序排列.
	invoked, err := c.st.InvokedSkills(ctx, sessionID)
	if err != nil {
		slog.Warn("read the session's invoked skills", "session", sessionID, "err", err)
	}
	loads = append(loads, invoked...)
	slices.SortStableFunc(loads, func(a, b store.ToolAttachment) int { return b.Seq - a.Seq })
	total := reattachTotalTokens
	if w := contextWindow / 4; w > 0 && w < total {
		total = w
	}
	budget := total * bytesPerToken
	seen := map[string]bool{}
	loaded := map[string]string{}
	var kept strings.Builder
	var omitted, names []string
	for _, a := range loads {
		var in skillIn
		if json.Unmarshal(a.Input, &in) != nil || in.Skill == "" || seen[in.Skill] {
			continue
		}
		seen[in.Skill] = true
		names = append(names, in.Skill)
		if budget <= 0 {
			omitted = append(omitted, in.Skill)
			continue
		}
		full := a.Text
		body, path := a.Text, ""
		if rest, ok := strings.CutPrefix(body, skillDirLead); ok {
			path, body, _ = strings.Cut(rest, "\n\n")
		}
		note := ""
		if limit := min(reattachSkillTokens*bytesPerToken, budget); len(body) > limit {
			body = strings.ToValidUTF8(body[:limit], "")
			note = "\n\n(Truncated here; load the Skill again with the Skill tool when you need the rest.)"
		} else {
			loaded[in.Skill] = skillPrint(full) // 仅未截断的全文计入账本 Loaded
		}
		budget -= len(body)
		fmt.Fprintf(&kept, "\n\n### Skill: %s\n", in.Skill)
		if path != "" {
			fmt.Fprintf(&kept, "Path: %s\n", path)
		}
		kept.WriteString(body + note)
	}
	if kept.Len() == 0 {
		return Contribution{}
	}
	text := "The following skills were loaded earlier in this session, before the context was compacted. Keep following their instructions." + kept.String()
	if len(omitted) > 0 {
		text += "\n\nThese skills were loaded too but did not fit; load them again with the Skill tool when needed: " + strings.Join(omitted, ", ")
	}
	return Contribution{Parts: []loop.Part{reminderPart(text)}, State: skillsState{Names: names, Loaded: loaded}}
}
