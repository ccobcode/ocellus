package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

type fakeMCP struct {
	defs         []tool.Def
	instructions map[string]string
}

func (f fakeMCP) Tools() []tool.Def               { return f.defs }
func (f fakeMCP) Instructions() map[string]string { return f.instructions }

// 外部 MCP 服务器的工具仅提供给显式声明 mcp.* / mcp.<server>.* 或具体 MCP 工具名的 Role; 使用说明是上下文的 mcp 领域;
// 模型调用它和别的工具一样, Role 页与会话透视看到的工具集里也有它.
func TestMCPToolsReachOnlyRolesThatDeclareThem(t *testing.T) {
	db := openDB(t)
	var offered, prompted atomic.Bool
	var result atomic.Value
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		offered.Store(slices.ContainsFunc(req.Tools, func(s loop.ToolSpec) bool { return s.Name == "mcp__srv__echo" }))
		raw, _ := json.Marshal(req.Messages)
		prompted.Store(strings.Contains(string(raw), `### srv\n先调 echo`) && !strings.Contains(strings.Join(req.System, "\n\n"), "先调 echo"))
		if step == 0 {
			return call("m1", "mcp__srv__echo", `{"x":1}`), nil
		}
		for _, p := range req.Messages[len(req.Messages)-1].Parts {
			if p.Type == "tool_result" {
				result.Store(p.Output)
			}
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("bare"), mkRole("with-mcp", "mcp.*"), mkRole("srv-only", "mcp.srv.*"))
	e.h.mcp = fakeMCP{
		defs: []tool.Def{{Name: "mcp__srv__echo", Description: "echo", Schema: json.RawMessage(`{"type":"object"}`),
			Call: func(_ context.Context, env tool.Env, in json.RawMessage) tool.Result {
				return tool.Text("from mcp: " + string(in))
			}}},
		instructions: map[string]string{"srv": "先调 echo"},
	}
	bareRole, _ := e.h.catalog.Role("bare")
	if info := e.h.RoleInfo(bareRole); slices.Contains(info.Tools, "mcp__srv__echo") {
		t.Fatalf("未声明 mcp.* 的 Role 不应带上 MCP 工具: %v", info.Tools)
	}
	srvOnlyRole, _ := e.h.catalog.Role("srv-only")
	if info := e.h.RoleInfo(srvOnlyRole); !slices.Contains(info.Tools, "mcp__srv__echo") {
		t.Fatalf("声明 mcp.srv.* 的 Role 应带上 mcp__srv__echo: %v", info.Tools)
	}
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "with-mcp", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" {
		t.Fatalf("这一轮照常结束: %+v", got)
	}
	if !offered.Load() || !prompted.Load() {
		t.Fatalf("声明 mcp.* 的 Role 应带着 MCP 工具 (%v) 与使用说明 (%v)", offered.Load(), prompted.Load())
	}
	if got, _ := result.Load().(string); got != `from mcp: {"x":1}` {
		t.Fatalf("调用 MCP 工具: %q", got)
	}
	r, _ := e.h.catalog.Role("with-mcp")
	if info := e.h.RoleInfo(r); !slices.Contains(info.Tools, "mcp__srv__echo") {
		t.Fatalf("Role 页的工具集: %v", info.Tools)
	}
	// 调用统计认得 MCP 工具: 连着的服务器的工具是注册了的, 不归任何插件; 服务器断开后它算不存在
	report, err := e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	usage := func(r *ToolCallReport) ToolUsage {
		for _, u := range r.Tools {
			if u.Name == "mcp__srv__echo" {
				return u
			}
		}
		return ToolUsage{}
	}
	if u := usage(report); !u.MCP || !u.Registered || u.Plugin != "" || u.Calls != 1 {
		t.Fatalf("MCP tool in the report: %+v", u)
	}
	e.h.mcp = fakeMCP{}
	if report, err = e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0)}); err != nil {
		t.Fatal(err)
	}
	if u := usage(report); !u.MCP || u.Registered || u.Calls != 1 {
		t.Fatalf("a disconnected MCP tool: %+v", u)
	}
}
