package router

import (
	"bufio"
	"bytes"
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

	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/wiring"
)

func TestBrowserRoutesLifecycleTakeoverScreenAndInput(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"session_ids": []string{}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id":    "1",
				"active_tab_id": "t1",
				"current_url":   "https://app.example.com",
				"cookie_names":  []string{},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/screen"):
			_ = json.NewEncoder(w).Encode(browser.ScreenFrame{
				TabID:       "t1",
				URL:         "https://app.example.com/login",
				Title:       "Login",
				Width:       1280,
				Height:      800,
				MIMEType:    "image/jpeg",
				DataBase64:  "ZmFrZS1qcGVn",
				Tabs:        []browser.TabMeta{{TabID: "t1", URL: "https://app.example.com/login", Active: true}},
				CookieNames: []string{"sid"},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/input"):
			_ = json.NewEncoder(w).Encode(browser.ScreenFrame{
				TabID:       "t1",
				URL:         "https://app.example.com/home",
				Title:       "Home",
				Width:       1280,
				Height:      800,
				MIMEType:    "image/jpeg",
				DataBase64:  "ZmFrZS1qcGVnLTI=",
				Tabs:        []browser.TabMeta{{TabID: "t1", URL: "https://app.example.com/home", Active: true}},
				CookieNames: []string{"sid"},
				StateDirty:  true,
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/screencast"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: frame\ndata: {\"tab_id\":\"t1\",\"data_base64\":\"ZnJhbWU=\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/state"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id":    "1",
				"active_tab_id": "t1",
				"current_url":   "https://app.example.com/home",
				"cookie_names":  []string{"sid"},
				"storage_state": map[string]any{"cookies": []map[string]any{{"name": "sid", "value": "secret-val", "domain": "app.example.com", "path": "/"}}},
			})
		case r.Method == http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]any{"closed": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fake.Close()

	e := newE2EWith(t, e2eOptions{infra: func(in *wiring.Infra) {
		in.BrowserEngine, in.Browser = newFakeBrowserEngine(fake.Listener.Addr().String()), fakeBrowserConfig(t)
	}})
	org := e.org(t, "BrowserRouter")
	routes := http.NewServeMux()
	mountBrowser(routes, Deps{Services: e.svc})
	// 请求由操作员 alice 发出 (鉴权中间件放进上下文的用户名).
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r.WithContext(auth.WithClaims(r.Context(), &auth.Claims{Username: "alice"})))
	})

	// 1. Open via POST /api/v1/browser-sessions with context_options; other option keys are rejected
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(fmt.Sprintf(
		`{"organization_id":%d,"origin":"https://app.example.com","context_options":{"userAgent":"ConsoleUA/1.0"}}`, org.ID))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("open with a Playwright option name: %d %s", rec.Code, rec.Body.String())
	}
	body := fmt.Sprintf(`{"organization_id":%d,"origin":"https://app.example.com","name":"console-demo","context_options":{"user_agent":"ConsoleUA/1.0","viewport":{"width":1366,"height":768},"timezone_id":"UTC"}}`, org.ID)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/browser-sessions: %d %s", rec.Code, rec.Body.String())
	}
	var createdEnv struct {
		Data browser.Session `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdEnv); err != nil || createdEnv.Data.ID <= 0 || createdEnv.Data.ContextOptions.UserAgent != "ConsoleUA/1.0" || createdEnv.Data.Controller != "session" {
		t.Fatalf("decode created session: %v (%s)", err, rec.Body.String())
	}
	sid := createdEnv.Data.ID

	// 2. A session opened through a bridge carries the bridge's name in its view, on open and in the list
	if _, err := e.svc.Bridges.Create(context.Background(), admin, bridge.CreateInput{OrganizationID: org.ID, Name: "lab-proxy",
		Hops: []bridge.Hop{{Kind: bridge.HopProxy, ProxyURL: "http://198.51.100.9:8080"}}}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(fmt.Sprintf(
		`{"organization_id":%d,"origin":"https://app.example.com","name":"via-lab","bridge":"lab-proxy"}`, org.ID))))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"bridge_name":"lab-proxy"`) {
		t.Fatalf("open through a bridge: %d %s", rec.Code, rec.Body.String())
	}
	// An unknown bridge and an excluded site reach the console by key, with the detail the dictionary interpolates
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(fmt.Sprintf(
		`{"organization_id":%d,"origin":"https://app.example.com","bridge":"nope"}`, org.ID))))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"key":"browser.bridgeInvalid"`) ||
		!strings.Contains(rec.Body.String(), `"args":{"error":"\"nope\" not found in this organization or globally"}`) {
		t.Fatalf("open through an unknown bridge: %d %s", rec.Code, rec.Body.String())
	}
	if _, _, err := e.svc.Organizations.UpsertExclusion(context.Background(), admin, organization.ExclusionInput{OrganizationID: org.ID, Pattern: "blocked.example.com"}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(fmt.Sprintf(
		`{"organization_id":%d,"origin":"https://blocked.example.com"}`, org.ID))))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"key":"exclusion.matched"`) || !strings.Contains(rec.Body.String(), `"pattern":"blocked.example.com"`) {
		t.Fatalf("open an excluded site: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/browser-sessions?organization_id=%d&q=via-lab", org.ID), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bridge_name":"lab-proxy"`) {
		t.Fatalf("list the bridged session: %d %s", rec.Code, rec.Body.String())
	}

	// 3. List, and search by a fragment of the name, site or current address
	for q, want := range map[string]bool{"": true, "DEMO": true, "example.com": true, "nowhere": false} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/browser-sessions?organization_id=%d&q=%s", org.ID, q), nil))
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"console-demo"`) != want {
			t.Fatalf("list q=%q: %d %s", q, rec.Code, rec.Body.String())
		}
	}

	// 4. Screen
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/browser-sessions/%d/screen?quality=70", sid), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ZmFrZS1qcGVn"`) {
		t.Fatalf("screen unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Input needs the takeover lease: 409 before, the frame after POST lease
	input := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/input", sid), bytes.NewBufferString(`{"kind":"click","x":120,"y":240}`)))
		return rec
	}
	if rec = input(); rec.Code != http.StatusConflict {
		t.Fatalf("input without the lease: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/lease", sid), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"controller":"operator"`) || !strings.Contains(rec.Body.String(), `"lease_holder":"alice"`) {
		t.Fatalf("lease: %d %s", rec.Code, rec.Body.String())
	}
	if rec = input(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"https://app.example.com/home"`) {
		t.Fatalf("input unexpected: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-val") {
		t.Fatalf("input leaked cookie value: %s", rec.Body.String())
	}

	// The live view streams frames as server-sent events and ends with the lease
	live := httptest.NewServer(mux)
	defer live.Close()
	resp, err := http.Get(fmt.Sprintf("%s/api/v1/browser-sessions/%d/screen/stream", live.URL, sid))
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %v %+v", err, resp)
	}
	stream := bufio.NewReader(resp.Body)
	readEvent := func() string {
		var lines []string
		for {
			line, err := stream.ReadString('\n')
			if err != nil {
				t.Fatalf("read stream: %v (%q)", err, lines)
			}
			if line == "\n" && len(lines) > 0 {
				return strings.Join(lines, "")
			}
			if !strings.HasPrefix(line, ":") && line != "\n" {
				lines = append(lines, line)
			}
		}
	}
	if ev := readEvent(); ev != "data: {\"kind\":\"frame\",\"frame\":{\"tab_id\":\"t1\",\"data_base64\":\"ZnJhbWU=\"}}\n" {
		t.Fatalf("first stream event = %q", ev)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/browser-sessions/%d/lease", sid), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"controller":"session"`) {
		t.Fatalf("release: %d %s", rec.Code, rec.Body.String())
	}
	if ev := readEvent(); ev != "data: {\"kind\":\"end\",\"reason\":\"lease_ended\"}\n" {
		t.Fatalf("stream end event = %q", ev)
	}
	resp.Body.Close()
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/browser-sessions/%d/screen/stream", sid), nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stream without the lease: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Hibernate and close take no body: the retired {"persist":...} body is refused rather than read as a close
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/close", sid), bytes.NewBufferString(`{"persist":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("close with a persist body: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/hibernate", sid), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hibernated"`) {
		t.Fatalf("hibernate unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Viewing a hibernated session does not wake it: 409 browser.conflict
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/browser-sessions/%d/screen", sid), nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"key":"browser.conflict"`) {
		t.Fatalf("screen of a hibernated session: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Close is terminal
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/close", sid), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"closed"`) {
		t.Fatalf("close unexpected: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/browser-sessions/%d/hibernate", sid), nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("hibernate after close: %d %s", rec.Code, rec.Body.String())
	}

	// 9. When the organization's browser container cannot start (no image) opening a session answers 503 browser.unavailable
	noImage := newFakeBrowserEngine(fake.Listener.Addr().String())
	noImage.imageErr = docker.ErrImageNotFound
	bareE := newE2EWith(t, e2eOptions{noDeliver: true, infra: func(in *wiring.Infra) { in.BrowserEngine, in.Browser = noImage, fakeBrowserConfig(t) }})
	bare := http.NewServeMux()
	mountBrowser(bare, Deps{Services: bareE.svc})
	rec = httptest.NewRecorder()
	bare.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/browser-sessions", bytes.NewBufferString(fmt.Sprintf(`{"organization_id":%d,"origin":"https://app.example.com"}`, org.ID))))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"key":"browser.unavailable"`) {
		t.Fatalf("open without the browser image: %d %s", rec.Code, rec.Body.String())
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
