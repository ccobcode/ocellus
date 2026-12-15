package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/journal"
)

func TestBrowserPluginToolsEndToEnd(t *testing.T) {
	ctx := context.Background()
	const secretCookie = "sess-secret-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"session_ids": []string{}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id":    "1",
				"active_tab_id": "t1",
				"current_url":   "https://portal.example.com",
				"cookie_names":  []string{},
			})
		case strings.HasSuffix(r.URL.Path, "/eval"):
			_ = json.NewEncoder(w).Encode(browser.EvalResult{
				TabID:       "t1",
				FinalURL:    "https://portal.example.com/profile",
				Title:       "Profile",
				Value:       json.RawMessage(`{"role":"admin"}`),
				Logs:        []string{"clicked profile"},
				Tabs:        []browser.TabMeta{{TabID: "t1", URL: "https://portal.example.com/profile", Active: true}},
				CookieNames: []string{"session"},
				ElapsedMS:   15,
				StateDirty:  true,
			})
		case strings.HasSuffix(r.URL.Path, "/state"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id":    "1",
				"active_tab_id": "t1",
				"current_url":   "https://portal.example.com/profile",
				"cookie_names":  []string{"session"},
				"storage_state": map[string]any{
					"cookies": []map[string]any{
						{"name": "session", "value": secretCookie, "domain": "portal.example.com", "path": "/", "secure": true},
					},
				},
			})
		case r.Method == http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]any{"closed": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h := newHarness(t, harnessOptions{engine: newFakeBrowserEngine(srv.Listener.Addr().String()), browser: fakeBrowserConfig(t)})
	p := h.p
	org := h.org(t, "BrowserPlug")
	env := &stubToolEnv{sessionID: 42, workspaceID: org.ID, outputLimit: 8000}

	// 1. Open with context_options; Playwright option names are not accepted
	if res := p.browserOpenTool().Call(ctx, env, json.RawMessage(`{"origin":"https://portal.example.com","context_options":{"userAgent":"x"}}`)); !res.IsError {
		t.Fatalf("browser_open accepted a Playwright option name: %s", res.Output)
	}
	openRes := p.browserOpenTool().Call(ctx, env, json.RawMessage(`{"origin":"https://portal.example.com","name":"main","context_options":{"user_agent":"OcellusQA/2.0","viewport":{"width":1440,"height":900},"locale":"en-US"}}`))
	if openRes.IsError {
		t.Fatalf("browser_open failed: %s", openRes.Output)
	}
	if !strings.Contains(openRes.Output, `"user_agent": "OcellusQA/2.0"`) || !strings.Contains(openRes.Output, `"width": 1440`) || !strings.Contains(openRes.Output, `"controller": "session"`) {
		t.Fatalf("expected context_options and controller in open output: %s", openRes.Output)
	}
	var openOut struct {
		SessionID string `json:"browser_session_id"`
	}
	if err := json.Unmarshal([]byte(openRes.Output), &openOut); err != nil || openOut.SessionID == "" {
		t.Fatalf("unexpected open output: %s", openRes.Output)
	}

	// 2. Eval runs Playwright JS and never leaks secret cookie value
	evalRes := p.browserEvalTool().Call(ctx, env, json.RawMessage(fmt.Sprintf(
		`{"browser_session_id":%q,"code":"await page.goto('https://portal.example.com/profile'); console.log('clicked profile'); return { role: 'admin' };"}`,
		openOut.SessionID,
	)))
	if evalRes.IsError || strings.Contains(evalRes.Output, secretCookie) || !strings.Contains(evalRes.Output, `"role": "admin"`) {
		t.Fatalf("browser_eval unexpected: %+v", evalRes)
	}

	// 3. List returns metadata only
	listRes := p.browserListTool().Call(ctx, env, json.RawMessage(`{}`))
	if listRes.IsError || strings.Contains(listRes.Output, secretCookie) || !strings.Contains(listRes.Output, `"main"`) {
		t.Fatalf("browser_list unexpected: %+v", listRes)
	}

	// The tools format from the view REST uses: a session opened through a bridge names it on open and in the list
	if _, err := h.svc.Bridges.Create(ctx, journal.User("admin"), bridge.CreateInput{OrganizationID: org.ID, Name: "lab-proxy",
		Hops: []bridge.Hop{{Kind: bridge.HopProxy, ProxyURL: "http://198.51.100.9:8080"}}}); err != nil {
		t.Fatal(err)
	}
	viaRes := p.browserOpenTool().Call(ctx, env, json.RawMessage(`{"origin":"https://portal.example.com","name":"via-lab","bridge":"lab-proxy"}`))
	if viaRes.IsError || !strings.Contains(viaRes.Output, `"bridge_name": "lab-proxy"`) {
		t.Fatalf("browser_open through a bridge: %+v", viaRes)
	}
	if listed := p.browserListTool().Call(ctx, env, json.RawMessage(`{}`)); listed.IsError || !strings.Contains(listed.Output, `"bridge_name": "lab-proxy"`) {
		t.Fatalf("browser_list leaves the bridge out: %+v", listed)
	}

	// 4. Export validates target_path and service exports Netscape cookie jar
	missingPath := p.browserExportTool().Call(ctx, env, json.RawMessage(fmt.Sprintf(`{"browser_session_id":%q,"target_path":"   "}`, openOut.SessionID)))
	if !missingPath.IsError || !strings.Contains(missingPath.Output, "target_path is required") {
		t.Fatalf("expected target_path error, got: %+v", missingPath)
	}
	var sessionID int64
	_, _ = fmt.Sscan(openOut.SessionID, &sessionID)
	exp, err := h.svc.Browser.Export(ctx, journal.Session(42, 0, ""), org.ID, sessionID, "cookies.txt")
	if err != nil || exp.CookieCount != 1 || !strings.Contains(exp.CookieJar, "\tsession\t"+secretCookie) {
		t.Fatalf("Browser.Export = %+v, err=%v", exp, err)
	}
	// every step is journaled by the session: opened, evaluated, exported, hibernated, closed (below)
	var ops []string
	for _, c := range h.entries(t, org.ID, journal.KindBrowserSession, sessionID) {
		if c.Entry.Actor != journal.Session(42, 0, "") {
			t.Fatalf("browser step %s by %+v, want the session", c.Entry.Op, c.Entry.Actor)
		}
		ops = append(ops, string(c.Entry.Op))
	}
	if !slices.Contains(ops, "opened") || !slices.Contains(ops, "evaluated") || !slices.Contains(ops, "exported") {
		t.Fatalf("browser journal = %v, want opened, evaluated and exported", ops)
	}

	// 5. Hibernate, then close for good
	hibRes := p.browserHibernateTool().Call(ctx, env, json.RawMessage(fmt.Sprintf(`{"browser_session_id":%q}`, openOut.SessionID)))
	if hibRes.IsError || !strings.Contains(hibRes.Output, `"status": "hibernated"`) {
		t.Fatalf("browser_hibernate unexpected: %+v", hibRes)
	}
	closeRes := p.browserCloseTool().Call(ctx, env, json.RawMessage(fmt.Sprintf(`{"browser_session_id":%q}`, openOut.SessionID)))
	if closeRes.IsError || !strings.Contains(closeRes.Output, `"status": "closed"`) {
		t.Fatalf("browser_close unexpected: %+v", closeRes)
	}
}

// 浏览器工具是这 6 个, 会话入参是 browser_session_id.
func TestBrowserToolsTakeBrowserSessionID(t *testing.T) {
	tools := New(Deps{}).browserTools()
	want := []string{"browser_close", "browser_eval", "browser_export", "browser_hibernate", "browser_list", "browser_open"}
	if got := slices.Sorted(maps.Keys(tools)); !slices.Equal(got, want) {
		t.Fatalf("browser tools = %v, want %v", got, want)
	}
	for name, def := range tools {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(def.Schema, &schema); err != nil {
			t.Fatalf("%s schema: %v", name, err)
		}
		_, ref := schema.Properties["browser_session_id"]
		if (name == "browser_open" || name == "browser_list") == ref {
			t.Errorf("%s: browser_session_id parameter present = %v", name, ref)
		}
		if _, old := schema.Properties["session_id"]; old {
			t.Errorf("%s still takes session_id", name)
		}
		if name == "browser_export" {
			gotProps := slices.Sorted(maps.Keys(schema.Properties))
			if !slices.Equal(gotProps, []string{"browser_session_id", "target_path"}) {
				t.Errorf("browser_export properties = %v, want [browser_session_id target_path]", gotProps)
			}
			if !slices.Contains(schema.Required, "target_path") {
				t.Errorf("browser_export required = %v, want target_path required", schema.Required)
			}
		}
	}
}

// fakeBrowserEngine 是假的 Docker: 每个组织的浏览器容器都连到 addr 上的那个假浏览器服务. imageErr 不为空时镜像不在本地.
type fakeBrowserEngine struct {
	addr     string
	imageErr error
	mu       sync.Mutex
	ctrs     map[string]docker.ServiceContainer
}

func newFakeBrowserEngine(addr string) *fakeBrowserEngine {
	return &fakeBrowserEngine{addr: addr, ctrs: map[string]docker.ServiceContainer{}}
}

func (e *fakeBrowserEngine) ImageArch(context.Context, string) (string, error) {
	return "amd64", e.imageErr
}

func (e *fakeBrowserEngine) RunService(_ context.Context, spec docker.ServiceSpec) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ctrs[spec.Name] = docker.ServiceContainer{ID: spec.Name, Labels: spec.Labels, Running: true}
	return spec.Name, nil
}

func (e *fakeBrowserEngine) Block(context.Context, string, string, []byte, []string) error {
	return nil
}

// DialExec 连到假的浏览器服务; 容器里的出网中继 (bridge-relay) 只回答就绪握手, 之后不转发任何连接.
func (e *fakeBrowserEngine) DialExec(ctx context.Context, _ string, cmd ...string) (net.Conn, error) {
	if slices.Contains(cmd, "bridge-relay") {
		host, container := net.Pipe()
		go func() { _, _ = io.WriteString(container, dialer.RelayMagic) }()
		return host, nil
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", e.addr)
}

func (e *fakeBrowserEngine) ListContainers(context.Context, map[string]string) ([]docker.ServiceContainer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Collect(maps.Values(e.ctrs)), nil
}

func (e *fakeBrowserEngine) ContainerEnv(context.Context, string) ([]string, error) { return nil, nil }

func (e *fakeBrowserEngine) RemoveContainer(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.ctrs, id)
	return nil
}

// fakeBrowserConfig 是测试用的组织浏览器容器配置 (浏览器服务代码在一个临时目录里).
func fakeBrowserConfig(t *testing.T) browser.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.mjs"), []byte("// service"), 0o644); err != nil {
		t.Fatal(err)
	}
	return browser.Config{
		Home:          t.TempDir(),
		ServiceDir:    dir,
		MaxContainers: 2,
		IdleStop:      time.Hour,
		Helper:        func(string) ([]byte, error) { return []byte("helper"), nil },
	}
}
