package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"
	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

func TestFullStackAssemblyWithRealMotiveSidecarAndGraphStubs(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping full-stack Motive sidecar test")
	}
	motiveDir, err := filepath.Abs("../../../../deploy/plugins/motive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(motiveDir, "plugin.json")); err != nil {
		t.Skipf("built-in motive bundle not built yet at %s", motiveDir)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	homeDir := t.TempDir()
	secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dsn = freshDatabase(t, dsn)

	pgDB, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = pgDB.Close() })

	st := liveStack(t, ctx, config.Config{
		Home:          homeDir,
		DatabaseURL:   dsn,
		AdminUsername: "admin",
		AdminPassword: "pw",
		AuthSecret:    secret,
		Developer:     true,
		PluginsDirs:   []string{motiveDir},
	}, pgDB)
	h := st.handler

	tok, err := auth.NewSigner(secret, time.Hour).Sign("admin")
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// 1. Verify Motive sidecar is installed & running
	code, raw := doReq("GET", "/api/v1/plugins/installed", nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"id":"motive"`) || !strings.Contains(string(raw), `"state":"running"`) {
		t.Fatalf("GET /api/v1/plugins/installed = %d: %s", code, string(raw))
	}

	// 2. Verify the built-in team template (cyber-proactive) is exposed by Motive
	code, raw = doReq("GET", "/api/v1/agent/automators/motive:automator/templates", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/agent/automators/motive:automator/templates = %d: %s", code, string(raw))
	}
	if !strings.Contains(string(raw), "cyber-proactive") {
		t.Fatalf("missing built-in team template %q in templates response: %s", "cyber-proactive", string(raw))
	}

	// 3. Create Organization -> Goal -> Path -> Resource -> Finding (with an affected asset) -> Host, and verify Motive graph stubs.
	code, raw = doReq("POST", "/api/v1/organizations", map[string]any{
		"name":        fmt.Sprintf("Motive-Live-%d", time.Now().UnixNano()),
		"description": "app.target.test",
	})
	if code != http.StatusCreated {
		t.Fatalf("create org = %d: %s", code, string(raw))
	}
	var orgEnv struct {
		Data organization.Organization `json:"data"`
	}
	_ = json.Unmarshal(raw, &orgEnv)
	orgID := orgEnv.Data.ID

	code, raw = doReq("POST", fmt.Sprintf("/api/v1/plugins/motive/workspaces/%d/goals", orgID), map[string]any{
		"title": "Audit app.target.test auth chain",
	})
	if code != http.StatusOK {
		t.Fatalf("create motive goal = %d: %s", code, string(raw))
	}
	var goalEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &goalEnv)
	if goalEnv.Data.ID == "" {
		t.Fatalf("create motive goal missing id: %s", string(raw))
	}

	code, raw = doReq("POST", "/api/v1/paths", map[string]any{
		"organization_id": orgID,
		"url":             "https://app.target.test/api/admin/export?debug=1",
		"method":          "GET",
	})
	if code != http.StatusCreated {
		t.Fatalf("create path = %d: %s", code, string(raw))
	}

	code, raw = doReq("POST", "/api/v1/resources", map[string]any{
		"organization_id": orgID,
		"kind":            "openai",
		"title":           "Leaked OpenAI Key",
		"password":        "sk-NEVER-APPEAR-IN-GRAPH-99999",
	})
	if code != http.StatusCreated {
		t.Fatalf("create resource = %d: %s", code, string(raw))
	}

	code, raw = doReq("POST", "/api/v1/findings", map[string]any{
		"organization_id": orgID,
		"title":           "Unauthenticated Admin Export",
		"severity":        "critical",
		"category":        "broken-access-control",
		"summary":         "Exports tenant secrets",
		"asset_refs":      []string{"https://app.target.test/api/admin/export"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create finding = %d: %s", code, string(raw))
	}
	var findingEnv struct {
		Data struct {
			AssetIDs []int64 `json:"asset_ids"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &findingEnv)
	if len(findingEnv.Data.AssetIDs) != 1 {
		t.Fatalf("finding asset_ids = %v, want the recorded site", findingEnv.Data.AssetIDs)
	}

	code, raw = doReq("POST", "/api/v1/hosts", map[string]any{"organization_id": orgID, "items": []map[string]any{{"target": "198.18.7.9"}}})
	var hostEnv struct {
		Data struct {
			Items []struct {
				Host *struct {
					ID int64 `json:"id"`
				} `json:"host"`
			} `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &hostEnv)
	if code != http.StatusOK || len(hostEnv.Data.Items) != 1 || hostEnv.Data.Items[0].Host == nil {
		t.Fatalf("register host = %d: %s", code, string(raw))
	}

	// 写入经流水投给 Motive：等这个组织的投递清空再读图。
	st.deliverer.AwaitMotive(ctx, orgID, 10*time.Second)

	// 4. Query Motive's real graph endpoint for this workspace: native goal plus asset, host, resource and finding stubs exist and the secret is absent.
	code, raw = doReq("GET", fmt.Sprintf("/api/v1/plugins/motive/workspaces/%d/graph", orgID), nil)
	if code != http.StatusOK {
		t.Fatalf("GET motive graph = %d: %s", code, string(raw))
	}
	graphStr := string(raw)
	for _, expected := range []string{
		goalEnv.Data.ID,
		fmt.Sprintf("ocellus:asset:%d", findingEnv.Data.AssetIDs[0]),
		fmt.Sprintf("ocellus:host:%d", hostEnv.Data.Items[0].Host.ID),
		"app.target.test:443",
		"198.18.7.9",
		"Audit app.target.test auth chain",
		"Leaked OpenAI Key",
		"Unauthenticated Admin Export",
	} {
		if !strings.Contains(graphStr, expected) {
			t.Fatalf("expected %q in Motive graph response, got: %s", expected, graphStr)
		}
	}
	if strings.Contains(graphStr, "sk-NEVER-APPEAR-IN-GRAPH-99999") {
		t.Fatalf("secret password leaked into Motive graph response: %s", graphStr)
	}
	var graphResp struct {
		Data struct {
			Edges []struct {
				SourceNodeID string `json:"source_node_id"`
				Rel          string `json:"rel"`
				TargetNodeID string `json:"target_node_id"`
			} `json:"edges"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &graphResp); err != nil {
		t.Fatalf("decode motive graph response: %v", err)
	}
	targetHost, err := st.svc.Assets.HostByKey(ctx, "app.target.test")
	if err != nil {
		t.Fatalf("lookup app.target.test host: %v", err)
	}
	wantHost := hook.NodeID("host", targetHost.ID)
	wantAsset := hook.NodeID("asset", findingEnv.Data.AssetIDs[0])
	hasHostAsset := false
	for _, edge := range graphResp.Data.Edges {
		if edge.SourceNodeID == wantHost && edge.Rel == "has_asset" && edge.TargetNodeID == wantAsset {
			hasHostAsset = true
			break
		}
	}
	if !hasHostAsset {
		t.Fatalf("expected has_asset edge %s -> %s in Motive graph edges, got %+v", wantHost, wantAsset, graphResp.Data.Edges)
	}

	// 5. An external MCP client holding the organization's token lists the read-only tools of both plugins and reads the same work, outside any session.
	code, raw = doReq("POST", fmt.Sprintf("/api/v1/organizations/%d/mcp-tokens", orgID), map[string]any{"name": "live"})
	var tokenEnv struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &tokenEnv)
	if code != http.StatusCreated || tokenEnv.Data.Token == "" {
		t.Fatalf("create MCP token = %d: %s", code, string(raw))
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "live", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: bearer(tokenEnv.Data.Token)},
	}, nil)
	if err != nil {
		t.Fatalf("connect the MCP client: %v", err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list MCP tools: %v", err)
	}
	offered := map[string]bool{}
	for _, tl := range list.Tools {
		offered[tl.Name] = true
	}
	for name, want := range map[string]bool{
		"ocellus__finding_search": true, "ocellus__resource_get": true, "motive__log_search": true, "motive__node_get": true,
		"ocellus__finding_create": false, "ocellus__expkit_run": false, "motive__task_create": false, "Read": false, "SessionList": false,
	} {
		if offered[name] != want {
			t.Errorf("MCP offers %s = %v, want %v", name, offered[name], want)
		}
	}
	for name, want := range map[string]string{
		"ocellus__organization_get": "app.target.test",
		"ocellus__finding_search":   "Unauthenticated Admin Export",
		"motive__goal_list":         "Audit app.target.test auth chain",
	} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name})
		if err != nil || res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, want) {
			t.Errorf("MCP %s = %+v, %v; want %q", name, res, err, want)
		}
	}
}

// bearer 给 MCP 客户端的请求带上令牌。
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// freshDatabase 在 dsn 所在的实例上建一个这个测试独占的空库（Ocellus 领域，运行时与 motive 的 schema 都建在里面），返回它的连接串；
// 测试结束时删掉它。
func freshDatabase(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	name := fmt.Sprintf("test_ocellus_%d", time.Now().UnixNano())
	admin := func(stmt string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return err
		}
		defer c.Close(context.Background())
		// DROP DATABASE 在 PostgreSQL 里会等在途的检查点落盘并再跑一次，并行测试期间可超过 30 秒。
		_, err = c.Exec(context.Background(), stmt)
		return err
	}
	if err := admin(`CREATE DATABASE ` + pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		if err := admin(`DROP DATABASE IF EXISTS ` + pgx.Identifier{name}.Sanitize() + ` WITH (FORCE)`); err != nil {
			t.Errorf("drop test database %s: %v", name, err)
		}
	})
	u.Path = "/" + name
	return u.String()
}

// liveStack 按组装根的写法装配整个进程（真实的运行时与 cfg.PluginsDirs 里的插件）并启动后台循环，测试结束时停下并关掉运行时。
func liveStack(t *testing.T, ctx context.Context, cfg config.Config, pgDB *sql.DB) *stack {
	t.Helper()
	hub := rt.NewChangesHub()
	t.Cleanup(hub.Close)
	cfg.WorkspaceNetwork = true
	st, err := assemble(ctx, cfg, pgDB, hub)
	if err != nil {
		t.Fatalf("assemble failed (tool/role/skill contract mismatch?): %v", err)
	}
	runCtx, stop := context.WithCancel(ctx)
	var loops sync.WaitGroup
	st.start(runCtx, &loops)
	t.Cleanup(func() {
		stop()
		loops.Wait()
		shutCtx, sc := context.WithTimeout(context.Background(), 10*time.Second)
		defer sc()
		st.rtHost.Close(shutCtx)
	})
	return st
}
