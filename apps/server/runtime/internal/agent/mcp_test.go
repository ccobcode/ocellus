package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCP 服务器的接口接在模块上: 保存就连上, 工具与使用说明进每个会话 (会话透视与 Role 页都看得到), 请求头的值不出接口;
// 重名 409, 不合规 400, 停用与删除之后工具不再提供.
func TestMCPServersAreWiredIntoEverySession(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ServerOptions{Instructions: "查询前先确认范围."})
	mcp.AddTool(srv, &mcp.Tool{Name: "lookup", Description: "查一条记录"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
		})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close) // 后于模块关闭: 服务器要等客户端的长连接断开
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), func(context.Context, int64) (bool, error) { return true, nil })
	defer m.Close(context.Background())
	req := moduleRequester(t, m)
	view := func(raw json.RawMessage) (v struct {
		ID          int64    `json:"id"`
		State       string   `json:"state"`
		HeaderNames []string `json:"header_names"`
		Tools       []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}) {
		t.Helper()
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return v
	}
	sessionTools := func(sid int64) ([]string, string) {
		t.Helper()
		_, data := req("GET", "/sessions/"+itoa(sid)+"/meta", nil)
		var meta struct {
			SystemPrompt string `json:"system_prompt"`
			Tools        []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(data, &meta)
		var names []string
		for _, tl := range meta.Tools {
			names = append(names, tl.Name)
		}
		return names, meta.SystemPrompt
	}

	body := map[string]any{"name": "remote", "transport": "http", "url": ts.URL, "headers": "Authorization: Bearer s3cr3t", "enabled": true}
	code, data := req("POST", "/mcp-servers", body)
	v := view(data)
	if code != 200 || v.State != "connected" || len(v.Tools) != 1 || v.Tools[0].Name != "mcp__remote__lookup" || !slices.Equal(v.HeaderNames, []string{"Authorization"}) {
		t.Fatalf("保存就连上: %d %s", code, data)
	}
	if strings.Contains(string(data), "s3cr3t") {
		t.Fatalf("请求头的值不出接口: %s", data)
	}
	if code, data := req("GET", "/mcp-servers", nil); code != 200 || strings.Count(string(data), `"name":"remote"`) != 1 || strings.Contains(string(data), "s3cr3t") {
		t.Fatalf("列表: %d %s", code, data)
	}

	sid := addSession(t, m, 7)
	names, prompt := sessionTools(sid)
	if !slices.Contains(names, "mcp__remote__lookup") || strings.Contains(prompt, "查询前先确认范围.") {
		t.Fatalf("会话带着 MCP 工具, 使用说明不在系统提示里 (是上下文的 mcp 领域): %v\n%s", names, prompt)
	}
	for _, r := range m.Catalog.Roles() {
		if !slices.Contains(m.Harness.RoleInfo(r).Tools, "mcp__remote__lookup") {
			t.Fatalf("Role %s 的工具集里也有它", r.Name)
		}
	}

	if code, _ := req("POST", "/mcp-servers", body); code != http.StatusConflict {
		t.Fatalf("重名: %d", code)
	}
	if code, _ := req("POST", "/mcp-servers", map[string]any{"name": "x", "transport": "ws", "url": ts.URL}); code != http.StatusBadRequest {
		t.Fatalf("不合规: %d", code)
	}
	if code, data := req("POST", "/mcp-servers/"+itoa(v.ID)+"/reconnect", nil); code != 200 || view(data).State != "connected" {
		t.Fatalf("重连: %d %s", code, data)
	}

	body["enabled"] = false
	if code, data := req("PUT", "/mcp-servers/"+itoa(v.ID), body); code != 200 || view(data).State != "disabled" || len(view(data).HeaderNames) != 1 {
		t.Fatalf("停用, 请求头照旧: %d %s", code, data)
	}
	if names, _ := sessionTools(sid); slices.Contains(names, "mcp__remote__lookup") {
		t.Fatalf("停用之后不再提供: %v", names)
	}
	if code, _ := req("DELETE", "/mcp-servers/"+itoa(v.ID), nil); code != 200 {
		t.Fatalf("删除: %d", code)
	}
	if code, _ := req("DELETE", "/mcp-servers/"+itoa(v.ID), nil); code != http.StatusNotFound {
		t.Fatalf("删两次: %d", code)
	}
}
