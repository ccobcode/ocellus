package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// detachedEnv 为会话外工具调用的执行环境：只有工作空间编号，没有会话、目录与沙箱。
type detachedEnv struct {
	workspaceID int64
	outputLimit int
}

func (detachedEnv) SessionID() int64          { return 0 }
func (e detachedEnv) WorkspaceID() int64      { return e.workspaceID }
func (detachedEnv) Workspace() tool.Workspace { return noWorkspace{} }
func (e detachedEnv) OutputLimit() int        { return e.outputLimit }
func (detachedEnv) LastSeen(context.Context, string) (string, bool, error) {
	return "", false, nil
}
func (detachedEnv) PublishOutput(context.Context, string) {}

// readTool 判定工具可否在会话外调用：插件贡献的只读工具。内置只读工具依赖会话或沙箱，不在其列。
func readTool(d tool.Def) bool { return d.ReadOnly && strings.Contains(d.Name, "__") }

// ReadTools 按名称序返回可在会话外调用的插件只读工具。
func (h *Harness) ReadTools() []tool.Def {
	defs := slices.DeleteFunc(h.tools.Snapshot(), func(d tool.Def) bool { return !readTool(d) })
	slices.SortFunc(defs, func(a, b tool.Def) int { return strings.Compare(a.Name, b.Name) })
	return defs
}

// CallReadTool 在会话外以指定工作空间调用一个插件只读工具，入参校验与超时同会话内的调用。
func (h *Harness) CallReadTool(ctx context.Context, workspaceID int64, name string, input json.RawMessage) (res tool.Result) {
	def, ok := h.tools.Get(name)
	if !ok || !readTool(def) {
		return tool.Errorf("No such tool: %s", name)
	}
	schema, err := loop.CompileInputSchema(def.Schema)
	if err != nil {
		slog.Warn("compile the tool input schema; the call is not checked", "tool", name, "err", err)
	}
	if invalid, ok := errors.AsType[*loop.InputError](schema.Check(input)); ok {
		return tool.Result{Output: invalid.Message(name), IsError: true}
	}
	if !def.NoTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, min(cmp.Or(def.Timeout, h.cfg().DefaultToolTimeout), h.cfg().MaxToolTimeout))
		defer cancel()
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("tool panicked outside a session", "tool", name, "panic", r)
			res = tool.Result{Output: fmt.Sprintf("Tool %s failed internally: %v", name, r), IsError: true}
		}
	}()
	return def.Call(ctx, detachedEnv{workspaceID: workspaceID, outputLimit: h.cfg().MaxToolOutput}, input)
}
