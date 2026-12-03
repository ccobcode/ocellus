package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

const (
	skillToolName = "Skill"

	// 压缩后重挂 Skill 的单条与总 token 上限 (同 Claude Code).
	reattachSkillTokens = 5000
	reattachTotalTokens = 25000
	// ponytail: 按 3 字节 1 token 粗算, 中文接近真实值, 英文偏保守; 要精确时换成模型的计数接口.
	bytesPerToken = 3
)

type skillIn struct {
	Skill string `json:"skill" jsonschema:"The name of a skill from the available-skills list. Do not guess names."`
	Args  string `json:"args,omitempty" jsonschema:"Optional arguments for the skill"`
}

// skillDef 实现 Skill 工具 (同 Claude Code): 代入参数并将全文通过 Attach 附于结果后 (独立于工具输出上限); 账本指纹一致时直接返回已加载.
func skillDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: skillToolName,
		Description: "Load a skill: its full instructions join the conversation, with args substituted ($ARGUMENTS, $0, $1, ...). " +
			"The skills you can load are named in the available-skills list in your context; use a name from that list exactly and do not guess names. " +
			"When a task matches a skill's description, load the skill before starting. A skill's reference files are in its base directory; read them with Read.",
		ReadOnly: true,
	}, func(ctx context.Context, env tool.Env, in skillIn) tool.Result {
		e := env.(*sessionEnv)
		s, ok := e.h.visibleSkill(e.r, e.s.WorkspaceID, in.Skill)
		if !ok {
			return tool.Errorf("%s", e.h.unknownSkill(e.r, e.s.WorkspaceID, in.Skill))
		}
		text := skillText(s, substituteArguments(s.Body, in.Args))
		if e.h.loadedSkills(ctx, e.s.ID)[s.Name] == skillPrint(text) {
			return tool.Text(fmt.Sprintf("%s is already loaded above; instructions unchanged.", s.Name))
		}
		return tool.Result{Output: "Launching skill: " + s.Name, Attach: text}
	})
}

// unknownSkill 在 Skill 名无效时列出可用名以辅助模型纠正.
func (h *Harness) unknownSkill(r *role.Role, workspaceID int64, name string) string {
	names := make([]string, 0, 8)
	for _, v := range h.catalog.SkillsFor(r, workspaceID) {
		names = append(names, v.Name)
	}
	if len(names) == 0 {
		return fmt.Sprintf("Unknown skill %q: this Role has no skills", name)
	}
	return fmt.Sprintf("Unknown skill %q. Available skills: %s", name, strings.Join(names, ", "))
}

func (h *Harness) visibleSkill(r *role.Role, workspaceID int64, name string) (skill.Skill, bool) {
	return findSkill(h.catalog, r, workspaceID, name)
}

func findSkill(catalog Catalog, r *role.Role, workspaceID int64, name string) (skill.Skill, bool) {
	for _, s := range catalog.SkillsFor(r, workspaceID) {
		if s.Name == name {
			return s, true
		}
	}
	return skill.Skill{}, false
}

// skillDirLead 为 Skill 全文首行基目录前缀 (同 Claude Code).
const skillDirLead = "Base directory for this skill: "

// skillText 在存在基目录时为 Skill 正文添加目录头; 沙箱模式下全局与插件 Skill 目录只读挂载 (见 workspace.Provider.ReadOnly), 项目级随工作空间挂载.
func skillText(s skill.Skill, body string) string {
	if s.Dir != "" {
		return skillDirLead + s.Dir + "\n\n" + body
	}
	return body
}

func skillPrint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// loadedSkills 从会话账本读取当前上下文中的 Skill 名称到内容指纹映射.
func (h *Harness) loadedSkills(ctx context.Context, sessionID int64) map[string]string {
	hist, err := h.st.MessagesForRun(ctx, sessionID)
	if err != nil {
		slog.Warn("read the session's context ledger", "session", sessionID, "err", err)
		return nil
	}
	return skillsLoaded(ledgerOf(hist)[skillsSource])
}
