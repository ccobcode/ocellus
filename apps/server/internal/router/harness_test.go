package router

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// motiveItem 与 motiveSignal 是 Motive 收到的一批里的投影条目与信号（ocellus-batch 的请求体，测试只解它关心的字段）。
type motiveItem struct {
	Op       string `json:"op"`
	NodeID   string `json:"node_id"`
	Into     string `json:"into"`
	NodeType string `json:"node_type"`
	Summary  string `json:"summary"`
	Status   string `json:"status"`
	Links    []struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
		Target string `json:"target"`
	} `json:"links"`
}

type motiveSignal struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"`
	NodeID  string `json:"node_id"`
	Content string `json:"content"`
	Actor   struct {
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		SessionID int64  `json:"session_id"`
	} `json:"actor"`
	Report json.RawMessage `json:"report"`
}

// motiveCall 是 Motive 的替身收到的一个请求：组织与这一块的投影和信号，Raw 是原文（查密钥有没有漏进去）。
type motiveCall struct {
	Org     int64
	Items   []motiveItem
	Signals []motiveSignal
	Raw     string
}

// fakeForms 是运行时表单会话的替身：开表单回答递增的会话编号，快照是测试放进去的项。
type fakeForms struct {
	mu        sync.Mutex
	next      int64
	started   []string
	stopped   []int64
	archived  []int64
	snapshots map[int64][]json.RawMessage
}

func (f *fakeForms) StartForm(_ context.Context, workspaceID int64, role, _ string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.started = append(f.started, fmt.Sprintf("%d:%s", workspaceID, role))
	return 9000 + f.next, nil
}

func (f *fakeForms) StopSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeForms) ArchiveSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, id)
	return nil
}

func (f *fakeForms) FormSnapshot(_ context.Context, id int64) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshots[id], nil
}

// seen 是至此开过，停下与归档的表单会话。
func (f *fakeForms) seen() (started []string, stopped, archived []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started), slices.Clone(f.stopped), slices.Clone(f.archived)
}

// hand 交给表单会话一项（编写会话经 FormAdd 交出的草稿）。
func (f *fakeForms) hand(id int64, item any) {
	raw, _ := json.Marshal(item)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.snapshots == nil {
		f.snapshots = map[int64][]json.RawMessage{}
	}
	f.snapshots[id] = append(f.snapshots[id], raw)
}

// e2e 是整套路由：真实的 PostgreSQL 与全部领域 Service（经 wiring 装配，同组装根），流水的投递（Motive 是进程内的替身路由，领域反应
// 是真的），表单会话的替身。
type e2e struct {
	db        *sql.DB
	h         http.Handler
	svc       *wiring.Services
	deliverer *hook.Deliverer
	hub       *rt.ChangesHub
	forms     *fakeForms
	plugins   *http.ServeMux
	mu        sync.Mutex
	calls     []motiveCall
	token     string
}

// e2eOptions 调整一套路由的装配：Infra 与 Deps 的个别字段，以及要不要跑流水的投递与测绘的后台循环。
type e2eOptions struct {
	infra     func(*wiring.Infra)
	deps      func(*Deps)
	noDeliver bool
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL E2E test")
	}
	db, err := pgdb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open pgdb: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newE2E(t *testing.T) *e2e { return newE2EWith(t, e2eOptions{}) }

// newE2EWith 是全部测试共用的装配（同 cmd/ocellus 的写法）：投递在测试结束时停下。
func newE2EWith(t *testing.T, o e2eOptions) *e2e {
	t.Helper()
	db := openTestDB(t)
	e := &e2e{db: db, forms: &fakeForms{}, plugins: http.NewServeMux()}
	e.plugins.HandleFunc("POST /plugins/motive/workspaces/{id}/ocellus-batch", func(w http.ResponseWriter, r *http.Request) {
		org, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		var req struct {
			Items   []motiveItem   `json:"items"`
			Signals []motiveSignal `json:"signals"`
		}
		if err := json.Unmarshal(buf.Bytes(), &req); err != nil {
			t.Errorf("decode the motive batch: %v", err)
		}
		e.mu.Lock()
		e.calls = append(e.calls, motiveCall{Org: org, Items: req.Items, Signals: req.Signals, Raw: buf.String()})
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"applied": len(req.Items), "signaled": len(req.Signals)}})
	})
	e.hub = rt.NewChangesHub()
	t.Cleanup(e.hub.Close)
	e.deliverer = hook.NewDeliverer(journal.NewQueue(db), e.hub)
	dockerClient := docker.NewClient("")
	secret := "test-ocellus-secret-0123456789abcdef"
	sealer, err := rt.NewSealer(rt.Secrets{AuthSecret: secret})
	if err != nil {
		t.Fatalf("new sealer: %v", err)
	}
	infra := wiring.Infra{
		DB:               db,
		Deliverer:        e.deliverer,
		Sealer:           sealer,
		Docker:           dockerClient,
		Forms:            e.forms,
		Home:             t.TempDir(),
		ExpkitExportHost: "127.0.0.1",
		BrowserEngine:    dockerClient,
	}
	if o.infra != nil {
		o.infra(&infra)
	}
	e.svc = wiring.NewServices(infra)
	deps := Deps{
		Services: e.svc,
		Config: config.Config{
			AdminUsername: "admin",
			AdminPassword: "test-password",
			AuthSecret:    secret,
		},
		PingDB:  db.PingContext,
		Docker:  dockerClient,
		Plugins: e.plugins,
		Changes: e.hub,
	}
	if o.deps != nil {
		o.deps(&deps)
	}
	if e.h, err = New(deps); err != nil {
		t.Fatalf("router.New: %v", err)
	}
	if e.token, err = auth.NewSigner(secret, time.Hour).Sign("admin"); err != nil {
		t.Fatalf("sign token: %v", err)
	}
	if !o.noDeliver {
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Go(func() {
			e.deliverer.Run(ctx, hook.NewMotiveSync(e.svc.MotiveReaders(), func() http.Handler { return e.plugins }), e.svc.Reactions(noWorkspaces{}))
		})
		// 测绘的后台循环（清扫与非公网任务的选路）同组装根；探针的维护循环不在这里跑，测试按需直接调它的入口。
		wg.Go(func() { e.svc.Surveys.Run(ctx) })
		t.Cleanup(func() { cancel(); wg.Wait() })
	}
	return e
}

// noWorkspaces 是测试里的运行时工作空间回收（没有运行时）。
type noWorkspaces struct{}

func (noWorkspaces) WorkspaceDeleted(int64)              {}
func (noWorkspaces) EgressChanged(context.Context) error { return nil }

// do 发一个带登录令牌的 JSON 请求，2xx 时把信封里的 data 解到 out。
func (e *e2e) do(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	code, _ := e.doRaw(t, method, path, body, out)
	return code
}

// doRaw 同 do，另回答响应体原文。
func (e *e2e) doRaw(t *testing.T, method, path string, body any, out any) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+e.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if out != nil && rec.Code >= 200 && rec.Code < 300 {
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s %s decode envelope: %v (%s)", method, path, err, rec.Body.String())
		}
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("%s %s decode data: %v (%s)", method, path, err, string(env.Data))
		}
	}
	return rec.Code, rec.Body.String()
}

// org 建一个测试独占的组织。
func (e *e2e) org(t *testing.T, name string) organization.Organization {
	t.Helper()
	var org organization.Organization
	if code := e.do(t, "POST", "/api/v1/organizations", map[string]any{"name": fmt.Sprintf("%s-%d", name, time.Now().UnixNano())}, &org); code != http.StatusCreated {
		t.Fatalf("create org status = %d", code)
	}
	return org
}

// settle 等流水的投递把到期的行都投完（Motive 与领域反应），至多 10 秒。
func (e *e2e) settle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM journal_deliveries`).Scan(&n); err != nil {
			t.Fatalf("count journal deliveries: %v", err)
		}
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			var pending string
			if err := e.db.QueryRow(`SELECT string_agg(format('%s org=%s entry=%s.%s attempts=%s error=%s', d.subscriber,
				d.organization_id, j.kind, j.op, d.attempts, d.error), '; ')
				FROM journal_deliveries d LEFT JOIN journal j ON j.id = d.journal_id`).Scan(&pending); err != nil {
				t.Fatalf("list journal deliveries: %v", err)
			}
			t.Fatalf("%d journal deliveries are still pending: %s", n, pending)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// motive 是 Motive 的替身至此为组织收到的请求。
func (e *e2e) motive(org int64) []motiveCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []motiveCall
	for _, c := range e.calls {
		if c.Org == org {
			out = append(out, c)
		}
	}
	return out
}

// signals 是组织收到的信号（种类 节点），按投递的顺序。
func (e *e2e) signals(org int64) []string {
	var out []string
	for _, c := range e.motive(org) {
		for _, s := range c.Signals {
			out = append(out, s.Kind+" "+s.NodeID)
		}
	}
	return out
}

// projected 是组织收到的投影条目（操作 节点），按投递的顺序。
func (e *e2e) projected(org int64) []motiveItem {
	var out []motiveItem
	for _, c := range e.motive(org) {
		out = append(out, c.Items...)
	}
	return out
}

// entries 是流水里组织（0 为全局）一种实体的条目（操作词），按编号。
func (e *e2e) entries(t *testing.T, org int64, kind journal.Kind, entityID int64) []journal.Committed {
	t.Helper()
	out, err := e.svc.Journal.Entries(context.Background(), journal.Query{OrganizationID: org, Kind: kind, EntityID: journal.ID(entityID), Limit: 1000})
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	return out
}

// ops 是这些条目的操作词。
func ops(entries []journal.Committed) []string {
	out := make([]string, len(entries))
	for i, c := range entries {
		out[i] = string(c.Entry.Op)
	}
	return out
}

// admin 是测试里操作员的发起人（同登录令牌的用户）。
var admin = journal.User("admin")

// recordHost 以 admin 在一个事务里经 RecordHostTx 登记全局主机。
func (e *e2e) recordHost(ctx context.Context, in asset.HostRegisterInput) (h asset.Host, created bool, err error) {
	err = e.svc.Journal.InTx(ctx, func(tx *journal.Tx) error {
		h, created, err = e.svc.Assets.RecordHostTx(ctx, tx, admin, in)
		return err
	})
	return h, created, err
}

// member 让主机（平面里的地址或带平面前缀的键）经入组织闸门成为组织的成员，返回它。
func (e *e2e) member(t *testing.T, org, networkID int64, key string) asset.Host {
	t.Helper()
	res, err := e.svc.Assets.Admit(context.Background(), admin, asset.AdmitInput{OrganizationID: org, Target: asset.HostRef{NetworkID: networkID, Key: key},
		Origin: journal.OriginRegister})
	if err != nil || res.Refused != nil {
		t.Fatalf("admit %s into organization %d = %+v, %v", key, org, res, err)
	}
	return res.Host
}

// signalsOf 是组织收到的一种信号（按投递的顺序）。
func (e *e2e) signalsOf(org int64, kind string) []motiveSignal {
	var out []motiveSignal
	for _, c := range e.motive(org) {
		for _, s := range c.Signals {
			if s.Kind == kind {
				out = append(out, s)
			}
		}
	}
	return out
}

// admit 同 member，让调用方处理错误（网络编号 0 是公网）。
func (e *e2e) admit(org, networkID int64, key string) (asset.Host, error) {
	res, err := e.svc.Assets.Admit(context.Background(), admin, asset.AdmitInput{OrganizationID: org, Target: asset.HostRef{NetworkID: networkID, Key: key},
		Origin: journal.OriginRegister})
	if err == nil && res.Refused != nil {
		err = res.Refused
	}
	return res.Host, err
}

// inOrder 报告 want 依次出现在 got 里（中间可以夹着别的）。
func inOrder(got []string, want ...string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}
