package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// memoryContext 贡献顶层会话的文件记忆快照 (领域 memory): 索引变更输出行级 Delta, 作用域收缩触发 Retract, 扩大触发 Overwrite.
type memoryContext struct{ memories *memory.Store }

func (c memoryContext) register(l *lifecycle) { l.onSnapshot("memory", c) }

type memoryState struct {
	Scopes []int64  `json:"scopes"`
	Lines  []string `json:"lines"`
	text   string
}

func (c memoryContext) Now(_ context.Context, o *Occasion) (any, bool) {
	if c.memories == nil || o.Session.ParentSessionID != nil {
		return nil, false
	}
	index, scopes := c.memories.Context(o.Session.WorkspaceID)
	text := index
	if dirs := c.memories.Directories(o.Session.WorkspaceID); dirs != "" {
		text = dirs + "\n\n" + index
	}
	return memoryState{Scopes: scopes, Lines: strings.Split(index, "\n"), text: text}, true
}

func (memoryContext) Diff(known json.RawMessage, now any) Contribution {
	cur := now.(memoryState)
	full := []loop.Part{reminderPart(cur.text)}
	if known == nil {
		return Contribution{Parts: full, Op: Baseline}
	}
	var was memoryState
	if json.Unmarshal(known, &was) != nil || was.Lines == nil {
		return Contribution{Parts: full, Op: Overwrite}
	}
	if !slices.Equal(was.Scopes, cur.Scopes) {
		for _, id := range was.Scopes {
			if !slices.Contains(cur.Scopes, id) {
				return Contribution{Parts: full, Op: Retract}
			}
		}
		return Contribution{Parts: []loop.Part{reminderPart("The memory scopes changed; this replaces the memory shown earlier.\n\n" + cur.text)}, Op: Overwrite}
	}
	changes := lineChanges(was.Lines, cur.Lines)
	if len(changes) == 0 {
		return Contribution{}
	}
	return Contribution{Parts: []loop.Part{reminderPart("The auto-memory index changed since it was shown earlier. Changes, with line numbers:\n" + strings.Join(changes, "\n"))}, Op: Delta}
}

// withhold 在作用域收缩时即时屏蔽包含失效作用域的历史记忆片段.
func (c memoryContext) withhold(s *session.Session, state json.RawMessage) bool {
	var was memoryState
	if c.memories == nil || json.Unmarshal(state, &was) != nil {
		return false
	}
	now := c.memories.Scopes(s.WorkspaceID)
	for _, id := range was.Scopes {
		if !slices.Contains(now, id) {
			return true
		}
	}
	return false
}

// lineChanges 计算 was 到 cur 的行级差异 (1-based 行号, 删除按 was 计, 新增按 cur 计).
func lineChanges(was, cur []string) []string {
	// LCS 复杂度受 memory.MaxIndexLines 上限约束
	n, m := len(was), len(cur)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if was[i] == cur[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && was[i] == cur[j]:
			i, j = i+1, j+1
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			out = append(out, fmt.Sprintf("added line %d: %s", j+1, cur[j]))
			j++
		default:
			out = append(out, fmt.Sprintf("deleted line %d: %s", i+1, was[i]))
			i++
		}
	}
	return out
}

// 文件工具记忆守卫 (经 loopHooks 在外部 hook 之后调用): 调用前按改写后的入参校验记忆作用域 (含禁止越权读写或递归搜索包含全局记忆的上级目录, 见 memory.Store.CheckAccess),
// 写入成功后整理记忆文件.

// memoryTarget 解析文件工具涉及的宿主机路径 (Glob/Grep 置 recursive=true); 非文件工具或无法解析时返回空.
func memoryTarget(env *sessionEnv, name string, raw json.RawMessage) (target string, recursive bool) {
	switch name {
	case "Read", "Write", "Edit":
	case "Glob", "Grep":
		recursive = true
	default:
		return "", false
	}
	var input struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return "", false
	}
	filename := input.FilePath
	if recursive {
		filename = input.Path
	}
	root := env.Workspace().Root()
	if root == nil {
		return "", false
	}
	at, err := root.Reach(filename)
	if err != nil {
		return "", false
	}
	return filepath.Join(at.Dir, filepath.FromSlash(at.Rel)), recursive
}

// memoryBeforeTool 在文件工具执行前校验记忆作用域, 返回错误则拒绝调用.
func (h *Harness) memoryBeforeTool(env *sessionEnv, name string, raw json.RawMessage) error {
	if h.memories == nil || env == nil {
		return nil
	}
	target, recursive := memoryTarget(env, name, raw)
	if target == "" {
		return nil
	}
	return h.memories.CheckAccess(env.s.WorkspaceID, target, recursive)
}

// memoryAfterTool 在 Write/Edit 成功后调用 memory.Store.AfterWrite 整理记忆;
// 顶层会话修改索引时附带最新 memory 账本 Origin, 避免下轮重复注入自身修改.
func (h *Harness) memoryAfterTool(env *sessionEnv, name string, raw json.RawMessage) (string, *loop.Origin) {
	if h.memories == nil || env == nil {
		return "", nil
	}
	switch name {
	case "Write", "Edit":
	default:
		return "", nil
	}
	target, _ := memoryTarget(env, name, raw)
	if target == "" {
		return "", nil
	}
	notice, err := h.memories.AfterWrite(env.s.WorkspaceID, target)
	if err != nil {
		slog.Warn("update the memory file after a write", "session", env.s.ID, "file", target, "tool", name, "err", err)
	}
	if filepath.Base(target) != memory.Index || env.s.ParentSessionID != nil {
		return notice, nil
	}
	now, ok := memoryContext{memories: h.memories}.Now(background(), &Occasion{Session: env.s})
	if !ok {
		return notice, nil
	}
	state, err := json.Marshal(now)
	if err != nil {
		return notice, nil
	}
	return notice, &loop.Origin{Source: "memory", Op: string(Delta), State: state}
}
