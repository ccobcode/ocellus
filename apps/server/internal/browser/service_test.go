package browser

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

func TestNormalizeOriginAndExportFormatting(t *testing.T) {
	got, err := NormalizeOrigin("HTTPS://App.Example.COM:8443/login?next=/")
	if err != nil {
		t.Fatalf("NormalizeOrigin failed: %v", err)
	}
	if got != "https://app.example.com:8443" {
		t.Fatalf("NormalizeOrigin = %q", got)
	}
	if _, err := NormalizeOrigin("ftp://example.com"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for ftp scheme, got %v", err)
	}
	if _, err := NormalizeTTL(10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for low TTL, got %v", err)
	}

	exp := BuildExportData("https://app.example.com", StorageState{
		Cookies: []Cookie{
			{Name: "sid", Value: "secret-1", Domain: ".example.com", Path: "/", Secure: true, Expires: 1900000000},
			{Name: "other", Value: "ignored", Domain: "other.test", Path: "/"},
		},
	})
	if exp.CookieCount != 2 {
		t.Fatalf("CookieCount = %d, want 2", exp.CookieCount)
	}
	if !strings.Contains(exp.CookieJar, ".example.com\tTRUE\t/\tTRUE\t1900000000\tsid\tsecret-1") {
		t.Fatalf("unexpected CookieJar:\n%s", exp.CookieJar)
	}
	if !strings.Contains(exp.CookieJar, "other.test\tFALSE\t/\tFALSE\t0\tother\tignored") {
		t.Fatalf("unexpected CookieJar:\n%s", exp.CookieJar)
	}
}

// context_options 只认 viewport {width, height}、user_agent、locale 与 timezone_id；别的键（含 viewport 里的）是入参错误。
func TestContextOptionsRejectsUnknownKeys(t *testing.T) {
	var ok ContextOptions
	if err := json.Unmarshal([]byte(`{"viewport":{"width":1366,"height":768},"user_agent":"UA","locale":"en-US","timezone_id":"UTC"}`), &ok); err != nil {
		t.Fatalf("allowed keys: %v", err)
	}
	if ok.Viewport == nil || ok.Viewport.Width != 1366 || ok.UserAgent != "UA" || ok.TimezoneID != "UTC" {
		t.Fatalf("decoded %+v", ok)
	}
	for _, raw := range []string{
		`{"userAgent":"UA"}`,
		`{"extraHTTPHeaders":{"Authorization":"x"}}`,
		`{"viewport":{"width":1366,"height":768,"deviceScaleFactor":2}}`,
	} {
		var c ContextOptions
		if err := json.Unmarshal([]byte(raw), &c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", raw, err)
		}
	}
}

// 画面流的 frame 事件原样转交，注释与未知事件跳过，end 事件结束流。
func TestRelayScreencast(t *testing.T) {
	stream := ": keepalive\n\nevent: frame\ndata: {\"tab_id\":\"t1\"}\n\nevent: other\ndata: x\n\nevent: frame\ndata: {\"tab_id\":\"t2\"}\n\nevent: end\ndata: {\"reason\":\"session_closed\"}\n\nevent: frame\ndata: {}\n\n"
	var frames []string
	ended := relayScreencast(strings.NewReader(stream), func(ev ScreenEvent) bool {
		frames = append(frames, string(ev.Frame))
		return true
	})
	if !ended || strings.Join(frames, ",") != `{"tab_id":"t1"},{"tab_id":"t2"}` {
		t.Fatalf("relay = %v %v", ended, frames)
	}
	if relayScreencast(strings.NewReader("event: frame\ndata: {}\n\n"), func(ScreenEvent) bool { return true }) {
		t.Fatalf("a stream that just stops is not an end event")
	}
}

// 容器的不同拒绝各自是不同的错误：令牌不对，目标被 SSRF 阻断，容量已满，会话不在容器里，入参不合法。
func TestClientMapsContainerRejections(t *testing.T) {
	cases := map[string]struct {
		status int
		code   string
		want   error
	}{
		"token":   {http.StatusUnauthorized, "unauthorized", ErrTokenRejected},
		"blocked": {http.StatusForbidden, "target_blocked", ErrTargetBlocked},
		"busy":    {http.StatusServiceUnavailable, "busy", ErrBusy},
		"gone":    {http.StatusNotFound, "session_not_loaded", errSessionNotLoaded},
		"bad":     {http.StatusBadRequest, "", ErrInvalid},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/sessions/"), "/")
		c := cases[id]
		w.WriteHeader(c.status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "rejected", "code": c.code})
	}))
	defer srv.Close()
	client := newClient(dialTo(srv.Listener.Addr().String()), "tok")
	for id, c := range cases {
		_, err := client.Eval(context.Background(), id, EvalInput{Code: "return 1"})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", id, err, c.want)
		}
		if id == "token" && errors.Is(err, ErrTargetBlocked) {
			t.Errorf("a token mismatch must not read as a blocked target: %v", err)
		}
	}
}

// dialTo 是直连 addr 的 dial（测试里的浏览器服务就是一个本机 HTTP 服务）。
func dialTo(addr string) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
}

type fakeBrowserServer struct {
	mu              sync.Mutex
	token           string
	sessions        map[string]json.RawMessage
	lastContextOpts *ContextOptions
	lastBridge      string
	ensureCount     int
	stateReads      int
	closes          []string
	screenDirty     bool
	inputDirty      bool
	// dead 是容器崩了而宿主还留着连进来的连接：这些连接上的请求得不到回应，连接直接断开。
	dead bool
}

func newFakeBrowserServer(token string) (*fakeBrowserServer, *httptest.Server) {
	f := &fakeBrowserServer{
		token:    token,
		sessions: map[string]json.RawMessage{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		token, dead := f.token, f.dead
		f.mu.Unlock()
		if dead {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized", "code": "unauthorized"})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/screencast") {
			f.screencast(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()

		if r.Method == http.MethodGet && r.URL.Path == "/v1/sessions" {
			ids := []string{}
			for id := range f.sessions {
				ids = append(ids, id)
			}
			_ = json.NewEncoder(w).Encode(listSessionsResp{SessionIDs: ids})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/sessions" {
			var req ensureSessionReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.ensureCount++
			f.lastContextOpts = req.ContextOptions
			f.lastBridge = req.Bridge
			if _, ok := f.sessions[req.SessionID]; !ok {
				if len(req.StorageState) > 0 {
					f.sessions[req.SessionID] = req.StorageState
				} else {
					f.sessions[req.SessionID] = json.RawMessage(`{"cookies":[]}`)
				}
			}
			_ = json.NewEncoder(w).Encode(ensureSessionResp{
				SessionID:   req.SessionID,
				ActiveTabID: "t1",
				CurrentURL:  req.Origin,
				CookieNames: []string{},
			})
			return
		}

		rest := strings.TrimPrefix(r.URL.Path, "/v1/sessions/")
		sid, sub, _ := strings.Cut(rest, "/")

		if r.Method == http.MethodDelete && sub == "" {
			st, ok := f.sessions[sid]
			delete(f.sessions, sid)
			f.closes = append(f.closes, sid)
			if !ok {
				_ = json.NewEncoder(w).Encode(closeSessionResp{})
				return
			}
			resp := closeSessionResp{Closed: true}
			if r.URL.Query().Get("return_state") == "true" {
				resp.StorageState = st
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		st, loaded := f.sessions[sid]
		if !loaded {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "session not loaded", "code": "session_not_loaded"})
			return
		}

		frame := func(url string, dirty bool) ScreenFrame {
			return ScreenFrame{TabID: "t1", URL: url, Title: "Home", Width: 1280, Height: 800, MIMEType: "image/jpeg", DataBase64: "ZmFrZQ==",
				Tabs: []TabMeta{{TabID: "t1", URL: url, Active: true}}, CookieNames: []string{"sid"}, StateDirty: dirty}
		}
		switch sub {
		case "eval":
			var in EvalInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.sessions[sid] = json.RawMessage(`{"cookies":[{"name":"sid","value":"top-secret-token","domain":"app.example.com","path":"/","secure":true}]}`)
			res := EvalResult{
				TabID:       "t1",
				FinalURL:    "https://app.example.com/dashboard",
				Title:       "Dashboard",
				Value:       json.RawMessage(`{"ok":true}`),
				Logs:        []string{"ran script"},
				Tabs:        []TabMeta{{TabID: "t1", URL: "https://app.example.com/dashboard", Active: true}},
				CookieNames: []string{"sid"},
				ElapsedMS:   12,
				StateDirty:  true,
			}
			if strings.Contains(in.Code, "recreate") {
				res.UpdatedContextOptions = &ContextOptions{
					UserAgent: "RotatedUA/2.0",
					Viewport:  &ViewportSize{Width: 1440, Height: 900},
				}
			}
			if strings.Contains(in.Code, "throw") {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "boom", "code": "", "updated_context_options": res.UpdatedContextOptions})
				return
			}
			_ = json.NewEncoder(w).Encode(res)
		case "state":
			f.stateReads++
			_ = json.NewEncoder(w).Encode(stateResp{
				SessionID:    sid,
				ActiveTabID:  "t1",
				CurrentURL:   "https://app.example.com/dashboard",
				CookieNames:  []string{"sid"},
				StorageState: st,
			})
		case "screen":
			fr := frame("https://app.example.com/dashboard", f.screenDirty)
			if tab := r.URL.Query().Get("tab_id"); tab != "" {
				fr.TabID, fr.URL = tab, "https://app.example.com/other"
				fr.Tabs = append(fr.Tabs, TabMeta{TabID: tab, URL: fr.URL})
			}
			_ = json.NewEncoder(w).Encode(fr)
		case "input":
			var in TakeoverInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			_ = json.NewEncoder(w).Encode(frame(cmp.Or(in.URL, "https://app.example.com/dashboard"), f.inputDirty))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return f, srv
}

// screencast 发两帧，然后在会话从容器里消失时发 end，或一直等到请求结束。
func (f *fakeBrowserServer) screencast(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/sessions/"), "/screencast")
	f.mu.Lock()
	_, loaded := f.sessions[sid]
	f.mu.Unlock()
	if !loaded {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "session not loaded", "code": "session_not_loaded"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for i := range 2 {
		fmt.Fprintf(w, "event: frame\ndata: {\"tab_id\":\"t1\",\"seq\":%d}\n\n", i)
	}
	w.(http.Flusher).Flush()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if !f.loaded(mustAtoi(sid)) {
				fmt.Fprint(w, "event: end\ndata: {\"reason\":\"session_closed\"}\n\n")
				return
			}
		}
	}
}

func mustAtoi(s string) int64 {
	var n int64
	_, _ = fmt.Sscan(s, &n)
	return n
}

func (f *fakeBrowserServer) loaded(id int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.sessions[fmt.Sprint(id)]
	return ok
}

type serviceEnv struct {
	db      *sql.DB
	orgs    *organization.Service
	store   *store
	svc     *Service
	w       *journal.Writer
	fake    *fakeBrowserServer
	engine  *fakeEngine
	org     organization.Organization
	bridges fakeBridges
	labID   int64
}

func newServiceEnv(t *testing.T) *serviceEnv {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL browser service test")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	w := journal.NewWriter(db, nil, nil)
	e := &serviceEnv{db: db, orgs: organization.NewService(db, w, nil), store: newStore(db), w: w}
	e.org = e.newOrg(t)
	fake, srv := newFakeBrowserServer("")
	t.Cleanup(srv.Close)
	e.fake = fake
	e.engine = newFakeEngine()
	e.engine.shared, e.engine.sharedTS = fake, srv
	t.Cleanup(e.engine.close)
	// 会话按编号引用网桥（外键）：建一座真的网桥行，端口按它的编号与名字解析。
	name := fmt.Sprintf("lab-%d", time.Now().UnixNano())
	if err := db.QueryRow(`INSERT INTO bridges (organization_id, name) VALUES ($1, $2) RETURNING id`, e.org.ID, name).Scan(&e.labID); err != nil {
		t.Fatalf("insert bridge: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM browser_sessions WHERE bridge_id = $1`, e.labID)
		_, _ = db.Exec(`DELETE FROM bridges WHERE id = $1`, e.labID)
	})
	lab := BridgeRef{ID: e.labID, Name: "lab", Enabled: true}
	e.bridges = fakeBridges{strconv.FormatInt(e.labID, 10): lab, "lab": lab, "off": {ID: e.labID + 1000, Name: "off"}}
	e.svc = e.service(testConfig(t))
	return e
}

// service 是这套环境（库、引擎、组织与网桥端口、流水）上按 cfg 建的一个 Service；第二个就是重启之后的进程。
func (e *serviceEnv) service(cfg Config) *Service {
	return NewService(e.db, e.engine, cfg, testOrgs{e.orgs}, e.bridges, e.w)
}

func (e *serviceEnv) newOrg(t *testing.T) organization.Organization {
	t.Helper()
	org, err := e.orgs.Create(context.Background(), operator, fmt.Sprintf("BrowserOrg-%d", time.Now().UnixNano()), "")
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	t.Cleanup(func() { _ = e.orgs.Delete(context.Background(), operator, org.ID) })
	return org
}

func TestServiceLifecycleRehydrationAndOrgIsolation(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	org2 := e.newOrg(t)

	if health := e.svc.Health(ctx); !health.Available || health.Containers != 0 || health.MaxContainers != 2 {
		t.Fatalf("Health before any session = %+v", health)
	}

	sess, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{
		Origin: "https://app.example.com/start",
		Name:   "portal",
		ContextOptions: ContextOptions{
			UserAgent:  "CustomMobileUA/1.0",
			Viewport:   &ViewportSize{Width: 390, Height: 844},
			Locale:     "zh-CN",
			TimezoneID: "Asia/Shanghai",
		},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if sess.ContextOptions.UserAgent != "CustomMobileUA/1.0" || sess.ContextOptions.Viewport == nil || sess.ContextOptions.Viewport.Width != 390 {
		t.Fatalf("expected persisted context_options, got %+v", sess.ContextOptions)
	}
	if ops := e.ops(t, sess.ID); !slices.Contains(ops, string(journal.OpOpened)) {
		t.Fatalf("opening a session must be journaled (the console fact follows the entry), got %v", ops)
	}
	if health := e.svc.Health(ctx); !health.Available || health.Containers != 1 || health.ActiveSessions < 1 {
		t.Fatalf("Health with a session = %+v", health)
	}

	if _, err := e.svc.Get(ctx, org2.ID, sess.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-org Get, got %v", err)
	}

	// Eval 落库冷态，并持久化 session.recreate 换上的 context_options。
	ev, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await session.recreate({ user_agent: "RotatedUA/2.0" }); return { ok: true };`})
	if err != nil || string(ev.Value) != `{"ok":true}` {
		t.Fatalf("Eval = %+v, err=%v", ev, err)
	}
	meta, err := e.svc.Get(ctx, e.org.ID, sess.ID)
	if err != nil || len(meta.CookieNames) != 1 || meta.CookieNames[0] != "sid" || meta.ContextOptions.UserAgent != "RotatedUA/2.0" {
		t.Fatalf("expected persisted cookie_names and rotated UA, got %+v err=%v", meta, err)
	}

	// 容器重启丢了热态：下一次调用按冷态与换上的 context_options 透明唤醒。
	e.fake.mu.Lock()
	delete(e.fake.sessions, sess.SessionID())
	beforeEnsure := e.fake.ensureCount
	e.fake.mu.Unlock()
	ev2, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `return await page.title();`})
	if err != nil || ev2.FinalURL != "https://app.example.com/dashboard" {
		t.Fatalf("Eval after rehydration = %+v, err=%v", ev2, err)
	}
	e.fake.mu.Lock()
	afterEnsure, rehydratedState, rehydratedOpts := e.fake.ensureCount, string(e.fake.sessions[sess.SessionID()]), e.fake.lastContextOpts
	e.fake.mu.Unlock()
	if afterEnsure != beforeEnsure+1 || !strings.Contains(rehydratedState, "top-secret-token") {
		t.Fatalf("expected transparent rehydration with saved storage state, ensure=%d->%d state=%s", beforeEnsure, afterEnsure, rehydratedState)
	}
	if rehydratedOpts == nil || rehydratedOpts.UserAgent != "RotatedUA/2.0" || rehydratedOpts.Viewport == nil || rehydratedOpts.Viewport.Width != 1440 {
		t.Fatalf("expected updated context_options replayed on rehydration, got %+v", rehydratedOpts)
	}

	exp, err := e.svc.Export(ctx, agent, e.org.ID, sess.ID, "cookies.txt")
	if err != nil || exp.CookieCount != 1 || !strings.Contains(exp.CookieJar, "\tsid\ttop-secret-token") {
		t.Fatalf("Export = %+v, err=%v", exp, err)
	}
	page, err := e.svc.List(ctx, Filter{OrganizationID: e.org.ID})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("List = %+v, err=%v", page, err)
	}
	if raw, _ := json.Marshal(page); strings.Contains(string(raw), "top-secret-token") {
		t.Fatalf("List leaked secret cookie value: %s", raw)
	}

	hib, err := e.svc.Hibernate(ctx, agent, e.org.ID, sess.ID)
	if err != nil || hib.Status != StatusHibernated {
		t.Fatalf("Hibernate = %+v, err=%v", hib, err)
	}
	closed, err := e.svc.Close(ctx, agent, e.org.ID, sess.ID)
	if err != nil || closed.Status != StatusClosed {
		t.Fatalf("Close = %+v, err=%v", closed, err)
	}
	if st, err := e.store.LoadState(ctx, sess.ID); err != nil || len(st) != 0 {
		t.Fatalf("expected deleted state after close, got %q err=%v", st, err)
	}

	e.engine.imageErr = fmt.Errorf("%w: %s", docker.ErrImageNotFound, Image)
	if _, err := e.svc.Open(ctx, agent, org2.ID, OpenInput{Origin: "https://app.example.com"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable without the image, got %v", err)
	}
	if health := e.svc.Health(ctx); health.Available || !strings.Contains(health.Error, Image) {
		t.Fatalf("Health without the image = %+v", health)
	}
}

// 组织容器崩溃：下一次调用换一个新容器，按冷态透明唤醒会话；启动对账（新进程）把容器不在的 active 会话直接置为 hibernated。
func TestServiceSurvivesContainerCrashAndRestart(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "crash")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/dashboard")`}); err != nil {
		t.Fatalf("eval: %v", err)
	}
	e.engine.kill(e.org.ID)
	ev, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `return 1`})
	if err != nil || ev.FinalURL == "" {
		t.Fatalf("eval after the container crashed = %+v, %v", ev, err)
	}
	if e.engine.runCount() != 2 || !e.fake.loaded(sess.ID) {
		t.Fatalf("crash: runs %d, session reloaded %v", e.engine.runCount(), e.fake.loaded(sess.ID))
	}
	if st := string(e.fake.sessions[sess.SessionID()]); !strings.Contains(st, "top-secret-token") {
		t.Fatalf("the replacement container got state %s, want the saved cold state", st)
	}

	// 新进程：它的容器里没有这个会话（崩了，被删了），启动对账立即把它置为 hibernated，不等宽限。
	e.engine.kill(e.org.ID)
	restarted := e.service(e.svc.pool.cfg)
	restarted.sweepMu.Lock()
	restarted.reconcile(ctx, restarted.startedAt)
	restarted.sweepMu.Unlock()
	if got, _ := e.store.Get(ctx, sess.ID); got.Status != StatusHibernated {
		t.Fatalf("after restart the session is %q, want hibernated", got.Status)
	}
	if e.engine.container(e.org.ID) != nil {
		t.Fatalf("startup reconcile kept the stopped container")
	}
	ev, err = restarted.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `return 1`})
	if err != nil || ev.FinalURL == "" {
		t.Fatalf("eval after restart = %+v, %v", ev, err)
	}
}

// closed 是终态：再休眠，再操作，运行态写入都不能把它改回去。
func TestServiceClosedIsTerminal(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.Close(ctx, agent, e.org.ID, sess.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := e.svc.Hibernate(ctx, agent, e.org.ID, sess.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("hibernating a closed session: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/")`}); !errors.Is(err, ErrConflict) {
		t.Fatalf("eval on a closed session: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.sync(ctx, agent, sess.ID, syncInput{rt: Runtime{CurrentURL: "https://app.example.com/late"}, touch: true}, nil); err != nil {
		t.Fatalf("a late runtime write on a closed session: %v", err)
	}
	if err := e.w.InTx(ctx, func(tx *journal.Tx) error {
		_, ok, err := e.store.flipTx(ctx, tx, sess.ID, setHibernated, StatusActive)
		if ok {
			t.Errorf("a late hibernate flipped a closed session")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.store.Get(ctx, sess.ID); got.Status != StatusClosed || got.CurrentURL == "https://app.example.com/late" {
		t.Fatalf("closed session = %q at %q, want closed and unchanged", got.Status, got.CurrentURL)
	}
}

// 按名字打开：名字不分大小写，并发打开同一个新名字得到同一个会话，复用时另给了不同参数是冲突。
func TestServiceOpenByNameIsIdempotent(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()

	var wg sync.WaitGroup
	ids := make([]int64, 6)
	errs := make([]error, len(ids))
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: "Portal"})
			ids[i], errs[i] = s.ID, err
		}()
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("concurrent open %d = %d err=%v, want session %d", i, ids[i], errs[i], ids[0])
		}
	}

	again := e.open(t, "portal")
	if again.ID != ids[0] {
		t.Fatalf("open by a differently cased name = %d, want %d", again.ID, ids[0])
	}
	for label, in := range map[string]OpenInput{
		"origin":          {Origin: "https://other.example.com"},
		"ttl_sec":         {Origin: "https://app.example.com", TTLSec: 900},
		"context_options": {Origin: "https://app.example.com", ContextOptions: ContextOptions{Locale: "en-US"}},
	} {
		in.Name = "portal"
		if _, err := e.svc.Open(ctx, agent, e.org.ID, in); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), label) {
			t.Errorf("reuse with a different %s: err = %v, want ErrConflict naming it", label, err)
		}
	}
}

// 坐标与滚动量为 0 时照样发给容器：点左上角，只横向滚动。
func TestTakeoverInputSendsZeroCoordinates(t *testing.T) {
	raw, err := json.Marshal(TakeoverInput{Kind: "wheel", DX: 120})
	if err != nil || !strings.Contains(string(raw), `"x":0,"y":0,"dx":120,"dy":0`) {
		t.Fatalf("wheel input = %s, err=%v", raw, err)
	}
}

// 脚本在 recreate() 之后失败：容器已换上的 context_options 照样落库，休眠后按它复原。
func TestServiceFailedEvalKeepsRecreatedContextOptions(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	_, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await session.recreate({ user_agent: "RotatedUA/2.0" }); throw new Error("boom");`})
	if !errors.Is(err, ErrInvalid) || !strings.HasSuffix(err.Error(), ": boom") {
		t.Fatalf("failed eval = %v, want the script's invalid error", err)
	}
	got, _ := e.svc.Get(ctx, e.org.ID, sess.ID)
	if got.ContextOptions.UserAgent != "RotatedUA/2.0" {
		t.Fatalf("context options after a failed eval = %+v", got.ContextOptions)
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpUpdated || !strings.Contains(fmt.Sprint(last.Detail["fields"]), "context_options") {
		t.Fatalf("last entry = %+v", last)
	}
}

// 查看指定标签只读，会话的活跃标签与当前地址不变。
func TestServiceScreenOfAnotherTabKeepsTheActiveTab(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/dashboard")`}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	frame, err := e.svc.Screen(ctx, agent, e.org.ID, sess.ID, 70, "t2")
	if err != nil || frame.TabID != "t2" {
		t.Fatalf("screen t2 = %+v, err=%v", frame, err)
	}
	got, _ := e.svc.Get(ctx, e.org.ID, sess.ID)
	if got.ActiveTabID != "t1" || got.CurrentURL != "https://app.example.com/dashboard" {
		t.Fatalf("viewing tab t2 moved the session: active %q url %q", got.ActiveTabID, got.CurrentURL)
	}
}

// 查看不唤醒休眠会话，不顺延过期时间；冷态只在容器报告有变化时落库。
func TestServiceViewingDoesNotKeepAliveOrWrite(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "view")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/dashboard")`}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	before, _ := e.store.Get(ctx, sess.ID)

	e.fake.mu.Lock()
	reads := e.fake.stateReads
	e.fake.mu.Unlock()
	for range 3 {
		if _, err := e.svc.Screen(ctx, agent, e.org.ID, sess.ID, 70, ""); err != nil {
			t.Fatalf("screen: %v", err)
		}
	}
	after, _ := e.store.Get(ctx, sess.ID)
	if !after.UpdatedAt.Equal(before.UpdatedAt) || !after.LastActiveAt.Equal(before.LastActiveAt) {
		t.Fatalf("viewing an unchanged session wrote it: %v -> %v", before.UpdatedAt, after.UpdatedAt)
	}
	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("lease: %v", err)
	}
	before, _ = e.store.Get(ctx, sess.ID)
	if _, err := e.svc.Input(ctx, journal.User("alice"), e.org.ID, sess.ID, TakeoverInput{Kind: "move", X: 3, Y: 4}); err != nil {
		t.Fatalf("input: %v", err)
	}
	e.fake.mu.Lock()
	readsAfter := e.fake.stateReads
	e.fake.mu.Unlock()
	if readsAfter != reads {
		t.Fatalf("frames without state_dirty fetched storage state %d times", readsAfter-reads)
	}
	e.fake.mu.Lock()
	e.fake.inputDirty = true
	e.fake.mu.Unlock()
	if after, _ := e.store.Get(ctx, sess.ID); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("an unchanged pointer move right after taking over wrote the session")
	}
	if _, err := e.svc.Input(ctx, journal.User("alice"), e.org.ID, sess.ID, TakeoverInput{Kind: "click", X: 3, Y: 4}); err != nil {
		t.Fatalf("input: %v", err)
	}
	e.fake.mu.Lock()
	readsAfter = e.fake.stateReads
	e.fake.mu.Unlock()
	if readsAfter != reads+1 {
		t.Fatalf("a dirty input frame fetched storage state %d times, want 1", readsAfter-reads)
	}

	if _, err := e.svc.Hibernate(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("hibernate: %v", err)
	}
	e.fake.mu.Lock()
	ensures := e.fake.ensureCount
	e.fake.mu.Unlock()
	if _, err := e.svc.Screen(ctx, agent, e.org.ID, sess.ID, 70, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("screen of a hibernated session: err = %v, want ErrConflict", err)
	}
	e.fake.mu.Lock()
	ensuresAfter := e.fake.ensureCount
	e.fake.mu.Unlock()
	if got, _ := e.store.Get(ctx, sess.ID); got.Status != StatusHibernated || ensuresAfter != ensures {
		t.Fatalf("viewing woke the session: status %q, ensures %d -> %d", got.Status, ensures, ensuresAfter)
	}
}

// 宿主独占生命周期：清扫器按 expires_at 休眠（取回冷态），对账关掉孤儿热态，把容器丢掉的会话置为 hibernated，
// 组织删除后关掉它的热态。
func TestServiceSweepOwnsLifecycle(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()

	expiring := e.open(t, "expiring")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, expiring.ID, EvalInput{Code: `await page.goto("https://app.example.com/dashboard")`}); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if _, err := e.db.ExecContext(ctx, `DELETE FROM browser_session_states WHERE browser_session_id = $1`, expiring.ID); err != nil {
		t.Fatalf("drop saved state: %v", err)
	}
	dropped := e.open(t, "dropped")
	if _, err := e.db.ExecContext(ctx, `UPDATE browser_sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, expiring.ID); err != nil {
		t.Fatalf("expire: %v", err)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE browser_sessions SET last_active_at = now() - interval '5 minutes' WHERE id = $1`, dropped.ID); err != nil {
		t.Fatalf("age: %v", err)
	}
	e.fake.mu.Lock()
	delete(e.fake.sessions, dropped.SessionID())
	e.fake.sessions["987654321"] = json.RawMessage(`{"cookies":[]}`)
	e.fake.mu.Unlock()

	e.svc.Sweep(ctx)

	if got, _ := e.store.Get(ctx, expiring.ID); got.Status != StatusHibernated || got.ExpiresAt != nil {
		t.Fatalf("expired session = %q expires %v, want hibernated", got.Status, got.ExpiresAt)
	}
	if st, _ := e.store.LoadState(ctx, expiring.ID); !strings.Contains(string(st), "top-secret-token") {
		t.Fatalf("hibernating an expired session must save its state, got %s", st)
	}
	if e.fake.loaded(expiring.ID) || e.fake.loaded(987654321) {
		t.Fatalf("sweep left the expired or the orphan context loaded")
	}
	if got, _ := e.store.Get(ctx, dropped.ID); got.Status != StatusHibernated {
		t.Fatalf("session the container dropped = %q, want hibernated", got.Status)
	}

	other := e.newOrg(t)
	doomed, err := e.svc.Open(ctx, agent, other.ID, OpenInput{Origin: "https://app.example.com"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if e.engine.container(other.ID) == nil {
		t.Fatalf("opening a session of another organization did not start its container")
	}
	if err := e.orgs.Delete(ctx, operator, other.ID); err != nil {
		t.Fatalf("delete org: %v", err)
	}
	e.svc.RemoveContainer(ctx, other.ID) // organization.deleted 的领域反应
	if e.engine.container(other.ID) != nil || e.svc.pool.hasContainer(other.ID) {
		t.Fatalf("deleting the organization left its browser container (session %d)", doomed.ID)
	}
}

// 接管租约：操作员持有期间 Agent 的会话动作（eval、休眠、关闭）与别的操作员被拒，导出照常；租约交还或到期后控制权回到 Agent；
// 接管休眠的会话先唤醒它；清扫器不休眠接管中的会话。
func TestServiceTakeoverLease(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "takeover")

	if _, err := e.svc.Input(ctx, journal.User("alice"), e.org.ID, sess.ID, TakeoverInput{Kind: "click", X: 1, Y: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("input without the lease: err = %v, want ErrConflict", err)
	}
	leased, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID)
	if err != nil || leased.Controller != ControllerOperator || leased.LeaseHolder != "alice" || leased.LeaseExpiresAt == nil {
		t.Fatalf("AcquireLease = %+v, err=%v", leased, err)
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpTakenOver {
		t.Fatalf("taking over must be journaled as taken_over, got %+v", last)
	}
	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("renewing: %v", err)
	}

	for label, call := range map[string]func() error{
		"eval": func() error {
			_, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/")`})
			return err
		},
		"agent hibernate": func() error { _, err := e.svc.Hibernate(ctx, agent, e.org.ID, sess.ID); return err },
		"agent close":     func() error { _, err := e.svc.Close(ctx, agent, e.org.ID, sess.ID); return err },
		"bob takes over":  func() error { _, err := e.svc.AcquireLease(ctx, journal.User("bob"), e.org.ID, sess.ID); return err },
		"bob releases":    func() error { _, err := e.svc.ReleaseLease(ctx, journal.User("bob"), e.org.ID, sess.ID); return err },
		"bob input": func() error {
			_, err := e.svc.Input(ctx, journal.User("bob"), e.org.ID, sess.ID, TakeoverInput{Kind: "click", X: 1, Y: 1})
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrTakeover) || !strings.Contains(err.Error(), "alice") {
			t.Errorf("%s under alice's takeover: err = %v, want ErrTakeover naming alice", label, err)
		}
	}
	if _, err := e.svc.Export(ctx, agent, e.org.ID, sess.ID, "cookies.txt"); err != nil {
		t.Errorf("export under takeover: %v", err)
	}
	if _, err := e.svc.Input(ctx, journal.User("alice"), e.org.ID, sess.ID, TakeoverInput{Kind: "click", X: 1, Y: 1}); err != nil {
		t.Fatalf("input by the holder: %v", err)
	}

	// 接管中的会话即使过了 expires_at 也不被清扫器休眠。
	if _, err := e.db.ExecContext(ctx, `UPDATE browser_sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, sess.ID); err != nil {
		t.Fatalf("expire: %v", err)
	}
	e.svc.Sweep(ctx)
	if got, _ := e.store.Get(ctx, sess.ID); got.Status != StatusActive {
		t.Fatalf("sweeper hibernated a session under takeover: %q", got.Status)
	}

	released, err := e.svc.ReleaseLease(ctx, journal.User("alice"), e.org.ID, sess.ID)
	if err != nil || released.Controller != ControllerSession || released.LeaseHolder != "" {
		t.Fatalf("ReleaseLease = %+v, err=%v", released, err)
	}
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/")`}); err != nil {
		t.Fatalf("eval after release: %v", err)
	}

	// 到期的租约不再算数。
	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("lease: %v", err)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE browser_sessions SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, sess.ID); err != nil {
		t.Fatalf("lapse lease: %v", err)
	}
	if got, _ := e.store.Get(ctx, sess.ID); got.Controller != ControllerSession || got.LeaseHolder != "" || got.LeaseExpiresAt != nil {
		t.Fatalf("lapsed lease still shows: %+v", got)
	}
	if _, err := e.svc.AcquireLease(ctx, journal.User("bob"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("bob takes over a lapsed lease: %v", err)
	}

	// 操作员休眠会话结束接管；再接管把它唤醒。
	hib, err := e.svc.Hibernate(ctx, journal.User("bob"), e.org.ID, sess.ID)
	if err != nil || hib.Status != StatusHibernated || hib.Controller != ControllerSession {
		t.Fatalf("operator hibernate = %+v, err=%v", hib, err)
	}
	woke, err := e.svc.AcquireLease(ctx, journal.User("bob"), e.org.ID, sess.ID)
	if err != nil || woke.Status != StatusActive || !e.fake.loaded(sess.ID) {
		t.Fatalf("taking over a hibernated session = %+v, err=%v", woke, err)
	}
}

// 实时画面流：只给持有接管租约的操作员，不唤醒休眠会话；租约交还或会话离开容器时以对应原因结束。
func TestServiceStreamScreen(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	defer func(old time.Duration) { streamCheckEvery = old }(streamCheckEvery)
	streamCheckEvery = 20 * time.Millisecond
	sess := e.open(t, "stream")

	if _, err := e.svc.StreamScreen(ctx, journal.User("alice"), e.org.ID, sess.ID, 70); !errors.Is(err, ErrConflict) {
		t.Fatalf("stream without the lease: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("lease: %v", err)
	}
	if _, err := e.svc.StreamScreen(ctx, journal.User("bob"), e.org.ID, sess.ID, 70); !errors.Is(err, ErrTakeover) {
		t.Fatalf("stream by another operator: err = %v, want ErrTakeover", err)
	}

	read := func(events <-chan ScreenEvent) (frames int, end string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case ev, open := <-events:
				if !open {
					return frames, end
				}
				if ev.End != "" {
					end = ev.End
				} else {
					frames++
				}
			case <-timeout:
				t.Fatalf("stream did not end (frames %d)", frames)
			}
		}
	}

	events, err := e.svc.StreamScreen(ctx, journal.User("alice"), e.org.ID, sess.ID, 70)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _, _ = e.svc.ReleaseLease(ctx, journal.User("alice"), e.org.ID, sess.ID) })
	if frames, end := read(events); frames != 2 || end != StreamEndLease {
		t.Fatalf("stream until release: %d frames, end %q", frames, end)
	}

	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("lease: %v", err)
	}
	if events, err = e.svc.StreamScreen(ctx, journal.User("alice"), e.org.ID, sess.ID, 70); err != nil {
		t.Fatalf("stream: %v", err)
	}
	time.AfterFunc(100*time.Millisecond, func() {
		e.fake.mu.Lock()
		delete(e.fake.sessions, sess.SessionID())
		e.fake.mu.Unlock()
	})
	if frames, end := read(events); frames != 2 || end != StreamEndInactive {
		t.Fatalf("stream until the container drops the session: %d frames, end %q", frames, end)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	if _, err := e.svc.AcquireLease(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("lease: %v", err)
	}
	if events, err = e.svc.StreamScreen(streamCtx, journal.User("alice"), e.org.ID, sess.ID, 70); err != nil {
		t.Fatalf("stream: %v", err)
	}
	<-events
	cancel()
	for range events {
	}

	if _, err := e.svc.Hibernate(ctx, journal.User("alice"), e.org.ID, sess.ID); err != nil {
		t.Fatalf("hibernate: %v", err)
	}
	if _, err := e.svc.StreamScreen(ctx, journal.User("alice"), e.org.ID, sess.ID, 70); !errors.Is(err, ErrConflict) {
		t.Fatalf("stream of a hibernated session: err = %v, want ErrConflict", err)
	}
}

// testOrgs 是 organization 的读端口：组织表与排除规则都是真的。
type testOrgs struct{ *organization.Service }

type fakeBridges map[string]BridgeRef

func (f fakeBridges) Ref(_ context.Context, _ int64, ref string) (BridgeRef, bool, error) {
	b, ok := f[ref]
	return b, ok, nil
}

func (e *serviceEnv) exclude(t *testing.T, pattern string) {
	t.Helper()
	if _, _, err := e.orgs.UpsertExclusion(context.Background(), operator, organization.ExclusionInput{OrganizationID: e.org.ID, Kind: rule.ExclusionKindDomain, Pattern: pattern, Reason: "out of scope"}); err != nil {
		t.Fatalf("UpsertExclusion: %v", err)
	}
}

func (e *serviceEnv) entries(t *testing.T, id int64) []journal.Committed {
	t.Helper()
	got, err := e.w.Entries(context.Background(), journal.Query{Kind: journal.KindBrowserSession, EntityID: journal.ID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e *serviceEnv) ops(t *testing.T, id int64) []string {
	var out []string
	for _, c := range e.entries(t, id) {
		out = append(out, string(c.Entry.Op))
	}
	return out
}

func (e *serviceEnv) last(t *testing.T, id int64) journal.Entry {
	t.Helper()
	got := e.entries(t, id)
	if len(got) == 0 {
		t.Fatalf("session %d has no journal entries", id)
	}
	return got[len(got)-1].Entry
}

func (e *serviceEnv) stateRows(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM browser_session_states WHERE browser_session_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var (
	agent    = journal.Session(41, 2, "task:t3:1")
	operator = journal.User("ops")
)

func (e *serviceEnv) open(t *testing.T, name string) Session {
	t.Helper()
	sess, err := e.svc.Open(context.Background(), agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: name})
	if err != nil {
		t.Fatalf("Open(%q): %v", name, err)
	}
	return sess
}

func TestServiceEveryMethodRequiresTheOrganization(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	other := e.newOrg(t)
	calls := map[string]func(org int64) error{
		"Get": func(org int64) error { _, err := e.svc.Get(ctx, org, sess.ID); return err },
		"Eval": func(org int64) error {
			_, err := e.svc.Eval(ctx, agent, org, sess.ID, EvalInput{Code: "1"})
			return err
		},
		"Input": func(org int64) error {
			_, err := e.svc.Input(ctx, operator, org, sess.ID, TakeoverInput{Kind: "click"})
			return err
		},
		"Export":       func(org int64) error { _, err := e.svc.Export(ctx, agent, org, sess.ID, "jar.txt"); return err },
		"Hibernate":    func(org int64) error { _, err := e.svc.Hibernate(ctx, agent, org, sess.ID); return err },
		"Close":        func(org int64) error { _, err := e.svc.Close(ctx, agent, org, sess.ID); return err },
		"AcquireLease": func(org int64) error { _, err := e.svc.AcquireLease(ctx, operator, org, sess.ID); return err },
		"ReleaseLease": func(org int64) error { _, err := e.svc.ReleaseLease(ctx, operator, org, sess.ID); return err },
		"Screen":       func(org int64) error { _, err := e.svc.Screen(ctx, operator, org, sess.ID, 0, ""); return err },
		"StreamScreen": func(org int64) error { _, err := e.svc.StreamScreen(ctx, operator, org, sess.ID, 0); return err },
	}
	for name, call := range calls {
		if err := call(0); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s without an organization: err = %v, want ErrInvalid", name, err)
		}
		if err := call(other.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s from another organization: err = %v, want ErrNotFound", name, err)
		}
	}
	if _, err := e.svc.Open(ctx, agent, 0, OpenInput{Origin: "https://app.example.com"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Open without an organization: err = %v", err)
	}
	if _, err := e.svc.Open(ctx, agent, 1<<40, OpenInput{Origin: "https://app.example.com"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open in a missing organization: err = %v, want ErrNotFound", err)
	}
	if got := e.ops(t, sess.ID); !slices.Equal(got, []string{"opened", "updated"}) {
		t.Fatalf("refused calls left entries: %v", got)
	}
}

func TestServiceOpenGatesTheOriginAndRecordsIt(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	e.exclude(t, "*.gov.example")
	if _, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://portal.gov.example"}); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("excluded origin err = %v, want organization.ExcludedError", err)
	}
	if page, _ := e.svc.List(ctx, Filter{OrganizationID: e.org.ID}); page.Total != 0 {
		t.Fatalf("an excluded origin created %d sessions", page.Total)
	}
	sess := e.open(t, "portal")
	if sess.Status != StatusActive || sess.ActiveTabID != "t1" {
		t.Fatalf("opened session = %+v", sess)
	}
	entries := e.entries(t, sess.ID)
	if len(entries) != 2 || entries[0].Entry.Op != journal.OpOpened || entries[0].Entry.Actor != agent ||
		entries[0].Entry.OrganizationID != e.org.ID || entries[0].Entry.Detail["origin"] != "https://app.example.com" || entries[0].Entry.Detail["name"] != "portal" {
		t.Fatalf("open entries = %+v", entries)
	}
	if again := e.open(t, "portal"); again.ID != sess.ID {
		t.Fatalf("reopening the name made session %d, want %d", again.ID, sess.ID)
	}
	if n := len(e.entries(t, sess.ID)); n != 2 {
		t.Fatalf("reusing an active session recorded entries (%d)", n)
	}
}

func TestServiceOpenValidatesTheBridgeByID(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	for _, ref := range []string{"nope", "off"} {
		if _, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Bridge: ref}); !errors.Is(err, ErrBridgeInvalid) {
			t.Errorf("bridge %q err = %v, want ErrBridgeInvalid", ref, err)
		}
	}
	sess, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: "lab", Bridge: "lab"})
	if err != nil || sess.BridgeID != e.labID {
		t.Fatalf("Open via bridge lab = %+v, %v", sess, err)
	}
	e.fake.mu.Lock()
	sent := e.fake.lastBridge
	e.fake.mu.Unlock()
	if sent != strconv.FormatInt(e.labID, 10) {
		t.Fatalf("the container got bridge %q, want the id %d", sent, e.labID)
	}
	if e.entries(t, sess.ID)[0].Entry.Detail["bridge_id"] != float64(e.labID) {
		t.Fatalf("opened entry lacks bridge_id: %+v", e.entries(t, sess.ID)[0])
	}
	if _, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: "lab", Bridge: strconv.FormatInt(e.labID, 10)}); err != nil {
		t.Fatalf("reuse with the same bridge by id: %v", err)
	}
	delete(e.bridges, "lab")
	e.bridges["other"] = BridgeRef{ID: e.labID + 1, Name: "other", Enabled: true}
	if _, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: "lab", Bridge: "other"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("reuse with another bridge err = %v, want ErrConflict", err)
	}
}

func TestServiceOpenSeedsStateAtomicallyAndStartFailureCloses(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	src := e.open(t, "src")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, src.ID, EvalInput{Code: "login()"}); err != nil {
		t.Fatal(err)
	}
	clone, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", RestoreFromID: src.ID})
	if err != nil {
		t.Fatalf("Open restore_from: %v", err)
	}
	if e.stateRows(t, clone.ID) != 1 || e.entries(t, clone.ID)[0].Entry.Detail["restored_from"] != float64(src.ID) {
		t.Fatalf("clone has %d state rows, entries %+v", e.stateRows(t, clone.ID), e.entries(t, clone.ID))
	}
	if _, err := e.svc.Close(ctx, agent, e.org.ID, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", RestoreFromID: src.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("restore from a closed session err = %v, want ErrConflict", err)
	}

	e.engine.kill(e.org.ID)
	e.engine.mu.Lock()
	e.engine.imageErr = fmt.Errorf("%w: %s", docker.ErrImageNotFound, Image)
	e.engine.mu.Unlock()
	_, err = e.svc.Open(ctx, agent, e.org.ID, OpenInput{Origin: "https://app.example.com", Name: "doomed"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Open without a container err = %v, want ErrUnavailable", err)
	}
	doomed, found, _ := e.store.FindLiveByName(ctx, e.org.ID, "doomed")
	if found {
		t.Fatalf("a session that did not start is still live: %+v", doomed)
	}
	page, _ := e.svc.List(ctx, Filter{OrganizationID: e.org.ID, Query: "doomed"})
	if len(page.Items) != 1 || page.Items[0].Status != StatusClosed || e.stateRows(t, page.Items[0].ID) != 0 {
		t.Fatalf("doomed session = %+v", page.Items)
	}
	if last := e.last(t, page.Items[0].ID); last.Op != journal.OpClosed || last.Detail["reason"] != "start_failed" {
		t.Fatalf("doomed entry = %+v", last)
	}
}

func TestServiceEvalRecordsTheActionAndTheStateInOneTx(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	code := `await session.recreate({ user_agent: "RotatedUA/2.0" }); return 1;`
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: code}); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Get(ctx, e.org.ID, sess.ID)
	if got.ContextOptions.UserAgent != "RotatedUA/2.0" || !slices.Equal(got.CookieNames, []string{"sid"}) {
		t.Fatalf("session after eval = %+v", got)
	}
	state, _ := e.store.LoadState(ctx, sess.ID)
	if !strings.Contains(string(state), "top-secret-token") {
		t.Fatalf("dirty state was not saved: %s", state)
	}
	entries := e.entries(t, sess.ID)
	ev, up := entries[len(entries)-2].Entry, entries[len(entries)-1].Entry
	sum := sha256.Sum256([]byte(code))
	if ev.Op != journal.OpEvaluated || ev.Detail["code_sha256"] != hex.EncodeToString(sum[:]) || ev.Detail["ok"] != true ||
		ev.Detail["url"] != "https://app.example.com/dashboard" || entries[len(entries)-2].ID != entries[len(entries)-1].ID-1 {
		t.Fatalf("evaluated entry = %+v", ev)
	}
	if up.Op != journal.OpUpdated || !strings.Contains(fmt.Sprint(up.Detail["fields"]), "context_options") {
		t.Fatalf("updated entry = %+v", up)
	}
	if strings.Contains(fmt.Sprint(entries), "top-secret-token") {
		t.Fatal("a cookie value reached the journal")
	}
}

func TestServiceHibernateSavesStateBeforeTheFlipAndWakeJournals(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "nap")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "login()"}); err != nil {
		t.Fatal(err)
	}
	h, err := e.svc.Hibernate(ctx, agent, e.org.ID, sess.ID)
	if err != nil || h.Status != StatusHibernated || e.fake.loaded(sess.ID) {
		t.Fatalf("Hibernate = %+v, %v (still loaded %v)", h, err, e.fake.loaded(sess.ID))
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpHibernated || last.Detail["reason"] != "request" {
		t.Fatalf("hibernate entry = %+v", last)
	}
	n := len(e.entries(t, sess.ID))
	if _, err := e.svc.Hibernate(ctx, agent, e.org.ID, sess.ID); err != nil || len(e.entries(t, sess.ID)) != n {
		t.Fatalf("second hibernate: %v, entries %d -> %d", err, n, len(e.entries(t, sess.ID)))
	}
	woke := e.open(t, "nap")
	if woke.ID != sess.ID || woke.Status != StatusActive || !e.fake.loaded(sess.ID) {
		t.Fatalf("reopen = %+v", woke)
	}
	if !slices.Contains(e.ops(t, sess.ID), "woken") {
		t.Fatalf("ops = %v, want woken", e.ops(t, sess.ID))
	}
}

func TestServiceCloseDeletesStateInTheSameTx(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "login()"}); err != nil {
		t.Fatal(err)
	}
	if e.stateRows(t, sess.ID) != 1 {
		t.Fatal("no state before close")
	}
	closed, err := e.svc.Close(ctx, agent, e.org.ID, sess.ID)
	if err != nil || closed.Status != StatusClosed || e.stateRows(t, sess.ID) != 0 || e.fake.loaded(sess.ID) {
		t.Fatalf("Close = %+v, %v; state rows %d", closed, err, e.stateRows(t, sess.ID))
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpClosed || last.Detail["reason"] != "request" {
		t.Fatalf("close entry = %+v", last)
	}
	n := len(e.entries(t, sess.ID))
	if _, err := e.svc.Close(ctx, agent, e.org.ID, sess.ID); err != nil || len(e.entries(t, sess.ID)) != n {
		t.Fatalf("second close: %v", err)
	}
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("eval after close err = %v, want ErrConflict", err)
	}
}

func TestServiceLeaseJournalsTakeoverNotRenewal(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.AcquireLease(ctx, agent, e.org.ID, sess.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a session taking a lease err = %v, want ErrInvalid", err)
	}
	before := len(e.ops(t, sess.ID))
	leased, err := e.svc.AcquireLease(ctx, operator, e.org.ID, sess.ID)
	if err != nil || leased.Controller != ControllerOperator {
		t.Fatalf("AcquireLease = %+v, %v", leased, err)
	}
	ops := e.ops(t, sess.ID)
	if !slices.Equal(ops[before:], []string{"taken_over"}) {
		t.Fatalf("ops after takeover = %v, want one taken_over", ops[before:])
	}
	if last := e.last(t, sess.ID); last.Actor != operator || last.Detail["holder"] != operator.ID {
		t.Fatalf("takeover entry = %+v", last)
	}
	if _, err := e.svc.AcquireLease(ctx, operator, e.org.ID, sess.ID); err != nil || len(e.ops(t, sess.ID)) != len(ops) {
		t.Fatalf("renewal: %v, ops %v", err, e.ops(t, sess.ID))
	}
	if _, err := e.svc.AcquireLease(ctx, journal.User("rival"), e.org.ID, sess.ID); !errors.Is(err, ErrTakeover) {
		t.Fatalf("rival err = %v, want ErrTakeover", err)
	}
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "1"}); !errors.Is(err, ErrTakeover) {
		t.Fatalf("agent eval under takeover err = %v, want ErrTakeover", err)
	}
	if _, err := e.svc.ReleaseLease(ctx, operator, e.org.ID, sess.ID); err != nil {
		t.Fatal(err)
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpReleased || last.Actor != operator {
		t.Fatalf("release entry = %+v", last)
	}
	n := len(e.entries(t, sess.ID))
	if _, err := e.svc.ReleaseLease(ctx, operator, e.org.ID, sess.ID); err != nil || len(e.entries(t, sess.ID)) != n {
		t.Fatalf("second release: %v", err)
	}
}

func TestServiceOperatorNavigateGate(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	e.exclude(t, "*.gov.example")
	sess := e.open(t, "")
	if _, err := e.svc.AcquireLease(ctx, operator, e.org.ID, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Input(ctx, operator, e.org.ID, sess.ID, TakeoverInput{Kind: "navigate", URL: "https://www.gov.example/login"}); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("navigate to an excluded host err = %v, want organization.ExcludedError", err)
	}
	n := len(e.entries(t, sess.ID))
	if _, err := e.svc.Input(ctx, operator, e.org.ID, sess.ID, TakeoverInput{Kind: "click", X: 1, Y: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Input(ctx, operator, e.org.ID, sess.ID, TakeoverInput{Kind: "navigate", URL: "https://app.example.com/next"}); err != nil {
		t.Fatal(err)
	}
	var navigated []journal.Entry
	for _, c := range e.entries(t, sess.ID)[n:] {
		if c.Entry.Op == journal.OpNavigated {
			navigated = append(navigated, c.Entry)
		}
	}
	if len(navigated) != 1 || navigated[0].Detail["url"] != "https://app.example.com/next" || navigated[0].Actor != operator {
		t.Fatalf("navigated entries = %+v", navigated)
	}

	// 再导航到存下的同一地址：库里看得到的状态没变，是动作（只作审计），不是状态变化。
	n = len(e.entries(t, sess.ID))
	if _, err := e.svc.Input(ctx, operator, e.org.ID, sess.ID, TakeoverInput{Kind: "navigate", URL: "https://app.example.com/next"}); err != nil {
		t.Fatal(err)
	}
	after := e.entries(t, sess.ID)[n:]
	if len(after) != 1 || after[0].Entry.Op != journal.OpVisited || !after[0].Entry.Op.Action() || after[0].Entry.Detail["url"] != "https://app.example.com/next" {
		t.Fatalf("a navigation that changes nothing stored must be one action entry, got %+v", after)
	}
}

// 容器崩了而连接池里还留着崩溃前的空闲连接：复用它只读到 EOF，宿主要重新拨一次才知道容器不在，再换一个容器调一次。
func TestServiceNoticesACrashThroughAReusedConnection(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `await page.goto("https://app.example.com/dashboard")`}); err != nil {
		t.Fatalf("eval: %v", err)
	}
	e.engine.die(e.org.ID)
	ev, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: `return 1`})
	if err != nil || ev.FinalURL == "" {
		t.Fatalf("eval after the container died under an idle connection = %+v, %v", ev, err)
	}
	if e.engine.runCount() != 2 {
		t.Fatalf("runs = %d, want a replacement container", e.engine.runCount())
	}
}

func TestServiceExportRecordsTheAction(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "login()"}); err != nil {
		t.Fatal(err)
	}
	data, err := e.svc.Export(ctx, agent, e.org.ID, sess.ID, "cookies/app.txt")
	if err != nil || data.CookieCount != 1 {
		t.Fatalf("Export = %+v, %v", data, err)
	}
	last := e.last(t, sess.ID)
	if last.Op != journal.OpExported || last.Detail["target_path"] != "cookies/app.txt" || last.Detail["cookies"] != float64(1) {
		t.Fatalf("export entry = %+v", last)
	}
	e.engine.kill(e.org.ID)
	if _, err := e.svc.Export(ctx, agent, e.org.ID, sess.ID, "again.txt"); err != nil {
		t.Fatal(err)
	}
	ops := e.ops(t, sess.ID)
	if !slices.Equal(ops[len(ops)-2:], []string{"hibernated", "exported"}) {
		t.Fatalf("export after the hot state dropped: ops %v", ops)
	}
}

func TestServiceSweepJournalsExpired(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	if _, err := e.db.Exec(`UPDATE browser_sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, sess.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Sweep(ctx)
	got, _ := e.svc.Get(ctx, e.org.ID, sess.ID)
	if got.Status != StatusHibernated {
		t.Fatalf("expired session is %s", got.Status)
	}
	if last := e.last(t, sess.ID); last.Op != journal.OpHibernated || last.Detail["reason"] != "expired" || last.Actor != journal.System("browser.sweeper") {
		t.Fatalf("sweep entry = %+v", last)
	}
}

// relayBridges 拨号一律连到本机的回显服务，记下拨了什么。
type relayBridges struct {
	fakeBridges
	target string
	dialed []string
}

func (r *relayBridges) DialForOrg(ctx context.Context, _ int64, ref, network, addr string) (net.Conn, error) {
	r.dialed = append(r.dialed, ref+"|"+addr)
	var d net.Dialer
	return d.DialContext(ctx, network, r.target)
}

type hostMatcher map[string]bool

func (m hostMatcher) MatchExclusion(_ context.Context, _ int64, _, target string) (*rule.Exclusion, error) {
	if m[target] {
		return &rule.Exclusion{Kind: rule.ExclusionKindDomain, Pattern: target}, nil
	}
	return nil, nil
}

func TestRelayGatesEveryConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	bridges := &relayBridges{fakeBridges: fakeBridges{"12": {ID: 12, Enabled: true}, "13": {ID: 13}}, target: ln.Addr().String()}
	excluded := hostMatcher{"gov.example": true}
	relay := NewRelay(excluded, bridges)

	connect := func(user, addr string) int {
		client, server := net.Pipe()
		defer client.Close()
		go relay(context.Background(), 7, server)
		req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
		if user != "" {
			req += "Proxy-Authorization: Basic " + basic(user) + "\r\n"
		}
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(client, req+"\r\n"); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(client), nil)
		if err != nil {
			t.Fatalf("CONNECT %s: %v", addr, err)
		}
		return resp.StatusCode
	}
	if got := connect("", "gov.example:443"); got != http.StatusForbidden {
		t.Fatalf("excluded host: status %d, want 403", got)
	}
	if got := connect("13", "app.example.com:443"); got != http.StatusForbidden {
		t.Fatalf("disabled bridge: status %d, want 403", got)
	}
	if got := connect("99", "app.example.com:443"); got != http.StatusForbidden {
		t.Fatalf("deleted bridge: status %d, want 403", got)
	}
	if got := connect("12", "app.example.com:443"); got != http.StatusOK {
		t.Fatalf("allowed host via bridge 12: status %d, want 200", got)
	}
	excluded["127.0.0.1"] = true
	if got := connect("", "resolves-to-excluded.example:443"); got == http.StatusOK {
		t.Fatalf("a host resolving to an excluded IP was let through")
	}
	if !slices.Equal(bridges.dialed, []string{"12|app.example.com:443", "|resolves-to-excluded.example:443"}) {
		t.Fatalf("dialed %v; an excluded or forbidden target must not be dialed", bridges.dialed)
	}
}

// TUN 容器自行解析域名再按 IP 连接：经中继发往 DNS 服务器的查询命中排除规则，或读不出名称时中断，其余原样转发。
func TestRelayGatesNamesInDNSQueries(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	relay := NewRelay(hostMatcher{"gov.example": true}, &relayBridges{target: ln.Addr().String()})
	query := func(name string) []byte {
		q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
		out, err := q.Pack()
		if err != nil {
			t.Fatal(err)
		}
		return append([]byte{byte(len(out) >> 8), byte(len(out))}, out...)
	}
	allowed := query("app.example.com.")
	for name, c := range map[string]struct {
		parts [][]byte
		want  []byte
	}{
		"allowed, in two parts": {[][]byte{allowed[:5], allowed[5:]}, allowed},
		"excluded":              {[][]byte{query("gov.example.")}, nil},
		"unreadable":            {[][]byte{{0, 3, 1, 2, 3}}, nil},
	} {
		client, server := net.Pipe()
		go relay(context.Background(), 7, server)
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(client, "CONNECT 9.9.9.9:53 HTTP/1.1\r\nHost: 9.9.9.9:53\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		br := bufio.NewReader(client)
		if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT: %v, %v", resp, err)
		}
		for _, part := range c.parts {
			_, _ = client.Write(part)
		}
		got := make([]byte, len(allowed))
		n, err := io.ReadFull(br, got)
		if !bytes.Equal(got[:n], c.want) || (c.want == nil && !errors.Is(err, io.EOF)) {
			t.Errorf("%s: forwarded %d bytes (%v), want %d", name, n, err, len(c.want))
		}
		_ = client.Close()
	}
}

// 客户端发完 DNS 查询即关写端：半关闭传到服务器，应答仍能读回。
func TestRelayKeepsTheAnswerOfAHalfClosedDNSQuery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		got, _ := io.ReadAll(c) // 读到半关闭才应答
		_, _ = c.Write(got)
		_ = c.Close()
	}()
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	relay := NewRelay(hostMatcher{}, &relayBridges{target: ln.Addr().String()})
	go func() {
		if c, err := front.Accept(); err == nil {
			relay(context.Background(), 7, c)
		}
	}()
	client, err := net.Dial("tcp", front.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(client, "CONNECT 9.9.9.9:53 HTTP/1.1\r\nHost: 9.9.9.9:53\r\n\r\n")
	br := bufio.NewReader(client)
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", resp, err)
	}
	q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("app.example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	raw, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	query := append([]byte{byte(len(raw) >> 8), byte(len(raw))}, raw...)
	_, _ = client.Write(query)
	_ = client.(*net.TCPConn).CloseWrite()
	if got, err := io.ReadAll(br); err != nil || !bytes.Equal(got, query) {
		t.Fatalf("read %d bytes of the answer (%v), want %d", len(got), err, len(query))
	}
}

func basic(user string) string { return base64.StdEncoding.EncodeToString([]byte(user + ":")) }

// 组织的默认网桥换了 tun：反应删掉组织容器，下一次调用按新策略拉起新容器，会话的热态按冷态透明重建。
func TestServiceRemoveContainerAppliesTheNewTunPolicy(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	sess := e.open(t, "")
	tun := true
	e.svc.pool.cfg.BridgePolicy = func(context.Context, int64) (bool, bool, error) { return true, tun, nil }
	e.svc.RemoveContainer(ctx, e.org.ID)
	e.svc.RemoveContainer(ctx, e.org.ID)
	if e.svc.pool.hasContainer(e.org.ID) {
		t.Fatal("the organization still has a container")
	}
	if _, err := e.svc.Eval(ctx, agent, e.org.ID, sess.ID, EvalInput{Code: "1"}); err != nil {
		t.Fatalf("eval after the recycle: %v", err)
	}
	e.engine.mu.Lock()
	last := e.engine.runs[len(e.engine.runs)-1]
	e.engine.mu.Unlock()
	if last.Network != "none" {
		t.Fatalf("the new container runs on %q, want the tun none network", last.Network)
	}
}
