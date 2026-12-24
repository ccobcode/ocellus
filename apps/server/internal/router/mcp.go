package router

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// mcpPath 为 MCP 服务入口（Streamable HTTP），以组织的 MCP 令牌鉴权。
const mcpPath = "/api/v1/mcp"

const mcpInstructions = `Read-only access to one Ocellus organization, the one this token belongs to.
ocellus__* tools read its records: hosts, assets, paths, fingerprints, resources, findings, surveys, networks and bridges.
motive__* tools read its AI team's blackboard: goals, hypotheses, tasks, logs and library entries.
To pick up the current work, start with ocellus__organization_get and motive__goal_list, then search the goals' hypotheses, tasks and logs.`

// ReadTools 提供插件只读工具的清单与会话外调用（运行时门面 *rt.Host）。
type ReadTools interface {
	ReadTools() []rt.ToolDef
	CallReadTool(ctx context.Context, workspaceID int64, name string, input json.RawMessage) rt.ToolResult
}

// mcpServer 为持 token 的单次请求构造只读 MCP 服务，工具清单取插件的现行贡献，调用以该令牌署名。
func mcpServer(tools ReadTools, token organization.MCPToken) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "ocellus", Title: "Ocellus", Version: "1.0.0"}, &mcp.ServerOptions{
		Instructions: mcpInstructions,
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	for _, def := range tools.ReadTools() {
		s.AddTool(&mcp.Tool{
			Name:        def.Name,
			Description: def.Description,
			InputSchema: def.Schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res := tools.CallReadTool(journal.WithActor(ctx, token.Actor()), token.OrganizationID, def.Name, req.Params.Arguments)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Output}}, IsError: res.IsError}, nil
		})
	}
	return s
}

func mountMCP(mux *http.ServeMux, d Deps) {
	if d.MCP != nil {
		mux.HandleFunc(mcpPath, func(w http.ResponseWriter, r *http.Request) {
			token, err := d.Organizations.AuthenticateMCPToken(r.Context(), auth.BearerFromHeader(r.Header))
			if err != nil {
				ownStatus.Fail(w, err)
				return
			}
			mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer(d.MCP, token) }, &mcp.StreamableHTTPOptions{
				Stateless:    true,
				JSONResponse: true,
				// 反向代理后服务监听回环而 Host 为外部域名；令牌鉴权已排除 DNS 重绑定。
				DisableLocalhostProtection: true,
			}).ServeHTTP(w, r)
		})
	}

	mux.HandleFunc("GET /api/v1/organizations/{id}/mcp-tokens", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		page, err := d.Organizations.ListMCPTokens(r.Context(), orgID, limit, offset)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/organizations/{id}/mcp-tokens", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in struct {
			Name string `json:"name"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, token, err := d.Organizations.CreateMCPToken(r.Context(), operator(r), orgID, in.Name)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.Created(w, map[string]any{"mcp_token": item, "token": token})
	})

	mux.HandleFunc("DELETE /api/v1/organizations/{id}/mcp-tokens/{token}", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		id, ok := httpx.PathID(w, r, "token")
		if !ok {
			return
		}
		if err := d.Organizations.DeleteMCPToken(r.Context(), operator(r), orgID, id); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})
}
