package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
)

// stubTools 是运行时只读工具的替身：回答调用时的工作空间、入参与发起人。
type stubTools struct{}

func (stubTools) ReadTools() []rt.ToolDef {
	return []rt.ToolDef{{Name: "stub__echo", Description: "Echo", Schema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`), ReadOnly: true}}
}

func (stubTools) CallReadTool(ctx context.Context, workspaceID int64, name string, input json.RawMessage) rt.ToolResult {
	return rt.TextResult(fmt.Sprintf("%d %s %s by %s", workspaceID, name, input, journal.ActorFrom(ctx).ID))
}

// bearer 给 MCP 客户端的请求带上令牌，并用外部域名作 Host（反向代理后的样子）。
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = "ocellus.example.com"
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func mcpConnect(t *testing.T, endpoint, token string) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	return client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer(token)}}, nil)
}

// 外部客户端凭组织的 MCP 令牌列出并调用只读工具，工作空间由令牌定下；登录令牌进不了 MCP 服务，MCP 令牌也进不了别的接口，
// 删掉令牌后随即连不上。
func TestMCPServesTheTokensOrganization(t *testing.T) {
	e := newE2EWith(t, e2eOptions{deps: func(d *Deps) { d.MCP = stubTools{} }})
	org := e.org(t, "mcp")
	srv := httptest.NewServer(e.h)
	defer srv.Close()

	tokens := fmt.Sprintf("/api/v1/organizations/%d/mcp-tokens", org.ID)
	var created struct {
		MCPToken organization.MCPToken `json:"mcp_token"`
		Token    string                `json:"token"`
	}
	if code := e.do(t, "POST", tokens, map[string]any{"name": "laptop"}, &created); code != http.StatusCreated {
		t.Fatalf("create token = %d", code)
	}
	if code, body := e.doRaw(t, "GET", tokens, nil, nil); code != http.StatusOK || !strings.Contains(body, `"laptop"`) || strings.Contains(body, created.Token) || strings.Contains(body, "hash") {
		t.Fatalf("list tokens = %d %s", code, body)
	}

	ctx := context.Background()
	session, err := mcpConnect(t, srv.URL+mcpPath, created.Token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()
	if got := session.InitializeResult(); got.Instructions != mcpInstructions || got.Capabilities.Tools == nil {
		t.Fatalf("initialize = %+v", got)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "stub__echo" || !list.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("tools = %+v, %v", list, err)
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "stub__echo", Arguments: map[string]any{"text": "hi"}})
	if err != nil || res.IsError {
		t.Fatalf("call = %+v, %v", res, err)
	}
	if got, want := res.Content[0].(*mcp.TextContent).Text, fmt.Sprintf(`%d stub__echo {"text":"hi"} by mcp:%d`, org.ID, created.MCPToken.ID); got != want {
		t.Fatalf("call output = %q, want %q", got, want)
	}

	if _, err := mcpConnect(t, srv.URL+mcpPath, e.token); err == nil {
		t.Fatal("the console login token opened the MCP service")
	}
	req := httptest.NewRequest("GET", "/api/v1/organizations", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	rec := httptest.NewRecorder()
	if e.h.ServeHTTP(rec, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an MCP token on the console API = %d", rec.Code)
	}

	if code := e.do(t, "DELETE", fmt.Sprintf("%s/%d", tokens, created.MCPToken.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete token = %d", code)
	}
	if _, err := mcpConnect(t, srv.URL+mcpPath, created.Token); err == nil {
		t.Fatal("a deleted token still opens the MCP service")
	}
}
