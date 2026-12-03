package workspace

import (
	"sync/atomic"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// SandboxEnv 维护注入沙箱命令的环境变量: 工作空间显式配置时完全覆盖全局设置, 缺省跟随全局, 变更于下条命令生效.
type SandboxEnv struct {
	byWorkspace[envSet]
	global atomic.Pointer[envSet]
}

type envSet struct{ vars, names []string }

func parseSet(text string) envSet {
	vars, names, _ := sandbox.ParseEnv(text)
	return envSet{vars: vars, names: names}
}

func (e *SandboxEnv) Set(text string) {
	set := parseSet(text)
	e.global.Store(&set)
}

// SetWorkspace 设置工作空间独立环境变量 (空串表示无变量), ClearWorkspace 恢复跟随全局.
func (e *SandboxEnv) SetWorkspace(workspaceID int64, text string) { e.set(workspaceID, parseSet(text)) }

func (e *SandboxEnv) of(workspaceID int64) envSet {
	if set, ok := e.get(workspaceID); ok {
		return set
	}
	if g := e.global.Load(); g != nil {
		return *g
	}
	return envSet{}
}

func (e *SandboxEnv) Vars(workspaceID int64) []string { return e.of(workspaceID).vars }

// Names 仅返回变量名供系统提示展示, 避免暴露凭据值.
func (e *SandboxEnv) Names(workspaceID int64) []string { return e.of(workspaceID).names }
