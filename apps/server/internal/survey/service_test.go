package survey

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

// 这里的测试在 TEST_DATABASE_URL 的服务器上独占一个新建的库（测试结束删掉）：别的包的测试会清空或领取共用库里全部排队的任务。
var testDB *sql.DB

func TestMain(m *testing.M) { os.Exit(pgdbtest.Main(m, "survey", &testDB)) }

// ---- 端口的测试实现：直接在调用方的事务里读写资产领域的表（只在测试里）----

type refusal struct{ key string }

func (r refusal) Error() string                      { return r.key }
func (refusal) HTTPStatus() int                      { return 400 }
func (r refusal) ErrorKey() (string, map[string]any) { return r.key, nil }

// fakeExclusions 是组织的排除规则：目标到它挡的动作。
type fakeExclusions struct {
	mu    sync.Mutex
	rules map[int64]map[string]string
}

func (f *fakeExclusions) exclude(org int64, target string) {
	f.excludeFrom(org, target, rule.ExclusionActionAll)
}

func (f *fakeExclusions) excludeFrom(org int64, target, action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rules[org] == nil {
		f.rules[org] = map[string]string{}
	}
	f.rules[org][target] = action
}

func (f *fakeExclusions) MatchExclusionTx(ctx context.Context, _ *journal.Tx, org int64, action, target string) (*rule.Exclusion, error) {
	return f.MatchExclusion(ctx, org, action, target)
}

func (f *fakeExclusions) MatchExclusion(_ context.Context, org int64, action, target string) (*rule.Exclusion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if stops, ok := f.rules[org][target]; ok {
		if r := (rule.Exclusion{Kind: rule.ExclusionKindDomain, Pattern: target, Action: stops, Enabled: true}); r.Stops(action) {
			return &r, nil
		}
	}
	return nil, nil
}

func (f *fakeExclusions) ActiveExclusions(context.Context, int64) ([]rule.Exclusion, error) {
	return nil, nil
}

type fakeRoutes struct {
	mu sync.Mutex
	m  map[int64]Route
	// byOrg 是按 {组织, 平面} 给的路线，先于 m。
	byOrg map[[2]int64]Route
	// tun 是默认网桥为 TUN 模式的组织；policyErr 让策略读不出来。
	tun       map[int64]bool
	policyErr error
}

func (f *fakeRoutes) TunEgress(_ context.Context, org int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tun[org], f.policyErr
}

func (f *fakeRoutes) setTun(org int64, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tun == nil {
		f.tun = map[int64]bool{}
	}
	f.tun[org] = on
}

func (f *fakeRoutes) setFor(org, networkID int64, r Route) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byOrg == nil {
		f.byOrg = map[[2]int64]Route{}
	}
	f.byOrg[[2]int64{org, networkID}] = r
}

func (f *fakeRoutes) set(networkID int64, r Route) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[networkID] = r
}

func (f *fakeRoutes) Route(_ context.Context, org, networkID int64) (Route, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.byOrg[[2]int64{org, networkID}]; ok {
		return r, nil
	}
	return f.m[networkID], nil
}

type fakeOrgs struct{ db *sql.DB }

func (o fakeOrgs) OrganizationExists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := o.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

type fakeAssets struct {
	excl      *fakeExclusions
	mu        sync.Mutex
	ownerless map[int64]bool
	seen      map[string]bool // 写过的观测（平面/地址：端口）：再写一次没有变化
}

const fakeHostSelect = `SELECT h.id, h.network_id, h.key, COALESCE(host(h.ip), h.domain), h.ip IS NOT NULL, h.cdn IS NOT NULL,
	COALESCE(h.cdn, ''), COALESCE(src.key, ''), h.scanned_at IS NOT NULL, h.probed_at IS NOT NULL
	FROM hosts h LEFT JOIN hosts src ON src.id = h.source_host_id `

func scanFakeHost(scan func(...any) error) (Host, error) {
	var h Host
	err := scan(&h.ID, &h.NetworkID, &h.Key, &h.Addr, &h.IsIP, &h.Edge, &h.CDN, &h.SourceHost, &h.Scanned, &h.Probed)
	return h, err
}

func (a *fakeAssets) hosts(ctx context.Context, tx *journal.Tx, where string, args ...any) ([]Host, error) {
	rows, err := tx.QueryContext(ctx, fakeHostSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		h, err := scanFakeHost(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (a *fakeAssets) FindHostTx(ctx context.Context, tx *journal.Tx, networkID int64, addr string) (Host, bool, error) {
	t, err := ParseTarget(addr)
	if err != nil {
		return Host{}, false, err
	}
	col := "h.domain = $2"
	if t.IsIP {
		col = "h.ip = $2::inet"
	}
	hs, err := a.hosts(ctx, tx, `WHERE h.network_id = $1 AND `+col, max(networkID, 1), t.Host)
	if err != nil || len(hs) == 0 {
		return Host{}, false, err
	}
	return hs[0], true, nil
}

func (a *fakeAssets) HostTx(ctx context.Context, tx *journal.Tx, id int64) (Host, error) {
	hs, err := a.hosts(ctx, tx, `WHERE h.id = $1`, id)
	if err != nil {
		return Host{}, err
	}
	if len(hs) == 0 {
		return Host{}, fmt.Errorf("host %d not found", id)
	}
	return hs[0], nil
}

func (a *fakeAssets) RegisterHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in HostRegister) (Host, bool, error) {
	t, err := ParseTarget(in.Key)
	if err != nil {
		return Host{}, false, err
	}
	var ip, domain any
	if t.IsIP {
		ip = t.Host
	} else {
		domain = t.Host
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO hosts (network_id, ip, domain, source_method, source_host_id, source_survey_id)
		VALUES ($1, $2::inet, $3, $4, NULLIF($5::bigint, 0), NULLIF($6::bigint, 0)) ON CONFLICT DO NOTHING RETURNING id`,
		max(in.NetworkID, 1), ip, domain, in.SourceMethod, in.SourceHostID, in.SourceSurveyID).Scan(&id)
	created := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Host{}, false, err
	}
	h, ok, err := a.FindHostTx(ctx, tx, in.NetworkID, t.Host)
	if err != nil || !ok {
		return Host{}, false, fmt.Errorf("host %s missing after insert: %v", t.Host, err)
	}
	if created {
		tx.Record(journal.Entry{Kind: journal.KindHost, EntityID: journal.ID(h.ID), Op: journal.OpCreated, Actor: by})
	}
	return h, created, nil
}

func (a *fakeAssets) AdmitTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in Admission) (Admitted, error) {
	h, err := a.HostTx(ctx, tx, in.HostID)
	if err != nil {
		return Admitted{}, err
	}
	if m, _ := a.excl.MatchExclusion(ctx, in.OrganizationID, rule.ExclusionActionAll, h.Addr); m != nil {
		return Admitted{Excluded: m}, nil
	}
	var kind string
	var owner sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT kind, organization_id FROM networks WHERE id = $1`, h.NetworkID).Scan(&kind, &owner); err != nil {
		return Admitted{}, err
	}
	a.mu.Lock()
	ownerless := a.ownerless[h.NetworkID]
	a.mu.Unlock()
	switch {
	case kind == "public", kind == "local":
	case ownerless:
		return Admitted{}, refusal{"network.ownerless"}
	case owner.Int64 != in.OrganizationID:
		return Admitted{}, refusal{"network.foreign"}
	}
	var prior bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2)`,
		in.OrganizationID, h.ID).Scan(&prior); err != nil {
		return Admitted{}, err
	}
	source := "registered"
	if in.SourceHostID > 0 {
		source = "derived"
	}
	kindBy := "user"
	if by.Kind == journal.ActorSession {
		kindBy = "session"
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO organization_hosts (organization_id, host_id, source, source_host_id, created_by_kind, created_by_id, remark)
		VALUES ($1, $2, $3, NULLIF($4::bigint, 0), $5, $6, $7) ON CONFLICT DO NOTHING RETURNING id`,
		in.OrganizationID, h.ID, source, in.SourceHostID, kindBy, by.ID, in.Remark).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Admitted{}, err
	}
	joined := err == nil && !prior
	if joined {
		tx.Record(journal.Entry{OrganizationID: in.OrganizationID, Kind: journal.KindHost, EntityID: journal.ID(h.ID), Op: journal.OpJoined,
			Actor: by, Detail: map[string]any{"origin": in.Origin, "source": source}})
	}
	return Admitted{Joined: joined}, nil
}

func (a *fakeAssets) RelateTx(ctx context.Context, tx *journal.Tx, _ journal.Actor, kind string, hostID, targetHostID int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO host_relations (kind, host_id, target_host_id) VALUES ($1, $2, $3)
		ON CONFLICT (host_id, kind, target_host_id) DO UPDATE SET last_seen_at = now()`, kind, hostID, targetHostID)
	return err
}

// RecordObservationTx 第一次写一个端点时新建它（记一条资产流水），再写同一个端点没有变化。
func (a *fakeAssets) RecordObservationTx(_ context.Context, tx *journal.Tx, by journal.Actor, networkID int64, raw json.RawMessage) (Recorded, error) {
	var o struct {
		IP       string `json:"ip"`
		Hostname string `json:"hostname"`
		Port     int    `json:"port"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return Recorded{}, err
	}
	label := fmt.Sprintf("%s:%d", o.IP+o.Hostname, o.Port)
	key := fmt.Sprintf("%d/%s", networkID, label)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen[key] {
		return Recorded{Kind: "endpoint", Label: label}, nil
	}
	if a.seen == nil {
		a.seen = map[string]bool{}
	}
	a.seen[key] = true
	tx.Record(journal.Entry{Kind: journal.KindAsset, EntityID: fmt.Sprintf("network-%d", networkID), Op: journal.OpUpdated, Actor: by})
	return Recorded{ID: int64(len(a.seen)), Kind: "endpoint", Label: label, Protocol: "http", Created: true, Changed: true}, nil
}

func (a *fakeAssets) MarkScannedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET scanned_at = now() WHERE id = $1`, hostID)
	return err
}

func (a *fakeAssets) MarkProbedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET probed_at = now() WHERE id = $1`, hostID)
	return err
}

func (a *fakeAssets) MemberTx(ctx context.Context, tx *journal.Tx, org, hostID int64) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2)`, org, hostID).Scan(&ok)
	return ok, err
}

func (a *fakeAssets) JoinedFromTx(ctx context.Context, tx *journal.Tx, orgID, sourceHostID int64, since time.Time, limit int) ([]string, int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT h.key, count(*) OVER () FROM organization_hosts oh JOIN hosts h ON h.id = oh.host_id
		WHERE oh.organization_id = $1 AND oh.source = 'derived' AND oh.source_host_id = $2 AND oh.created_at >= $3
		ORDER BY oh.created_at, oh.id LIMIT $4`, orgID, sourceHostID, since, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var keys []string
	total := 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key, &total); err != nil {
			return nil, 0, err
		}
		keys = append(keys, key)
	}
	return keys, total, rows.Err()
}

func (a *fakeAssets) ResolvedTx(ctx context.Context, tx *journal.Tx, domainID int64) ([]Host, error) {
	return a.hosts(ctx, tx, `JOIN host_relations r ON r.target_host_id = h.id WHERE r.host_id = $1 AND r.kind IN ('a', 'aaaa') ORDER BY h.id`, domainID)
}

func (a *fakeAssets) WebPortsTx(context.Context, *journal.Tx, int64) ([]int, error) { return nil, nil }

func (a *fakeAssets) HasAssetTx(ctx context.Context, tx *journal.Tx, hostID int64, port int) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM endpoints WHERE host_id = $1 AND port = $2)`, hostID, port).Scan(&ok)
	return ok, err
}

func (a *fakeAssets) CountAssetsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM endpoints WHERE host_id = ANY($1)) + (SELECT count(*) FROM sites WHERE host_id = ANY($1))`,
		hostIDs).Scan(&n)
	return n, err
}

func (a *fakeAssets) OrganizationNetworksTx(ctx context.Context, tx *journal.Tx, org int64) ([]int64, error) {
	return fakeOrganizationNetworks(ctx, tx, org)
}

func (a *fakeAssets) OrganizationNetworks(ctx context.Context, org int64) ([]int64, error) {
	return fakeOrganizationNetworks(ctx, testDB, org)
}

func fakeOrganizationNetworks(ctx context.Context, q dbtx, org int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM networks WHERE organization_id = $1 AND kind <> 'local' ORDER BY id`, org)
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

// ---- 测试环境 ----

type env struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	w      *journal.Writer
	svc    *Service
	assets *fakeAssets
	excl   *fakeExclusions
	routes *fakeRoutes
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	excl := &fakeExclusions{rules: map[int64]map[string]string{}}
	assets := &fakeAssets{excl: excl, ownerless: map[int64]bool{}}
	routes := &fakeRoutes{m: map[int64]Route{}}
	w := journal.NewWriter(testDB, nil, nil)
	return &env{
		t: t, ctx: context.Background(), db: testDB, w: w, assets: assets, excl: excl, routes: routes,
		svc: NewService(testDB, w, assets, fakeOrgs{testDB}, excl, routes),
	}
}

func token() string { return fmt.Sprintf("%016x", rand.Uint64()) }

func (e *env) id(q string, args ...any) int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRowContext(e.ctx, q, args...).Scan(&id); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return id
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) org() int64 {
	k := "org-" + token()
	return e.id(`INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, k)
}

func (e *env) network(org int64) int64 {
	k := token()
	return e.id(`INSERT INTO networks (key, kind, name, organization_id) VALUES ($1, 'private', $1, $2) RETURNING id`, "private:"+k, org)
}

func (e *env) node(networkID int64) int64 {
	hash := token() + token() + token() + token()
	return e.id(`INSERT INTO nodes (name, network_id, token_hash) VALUES ($1, $2, $3) RETURNING id`, "n-"+token(), networkID, hash)
}

func (e *env) bridge() int64 {
	return e.id(`INSERT INTO bridges (name) VALUES ($1) RETURNING id`, "b-"+token())
}

func ip(prefix string) string {
	return fmt.Sprintf("%s.%d.%d", prefix, rand.IntN(250)+1, rand.IntN(250)+1)
}

func domain() string { return "d" + token() + ".test" }

func (e *env) entries(kind journal.Kind, id int64) []journal.Committed {
	e.t.Helper()
	out, err := e.w.Entries(e.ctx, journal.Query{Kind: kind, EntityID: journal.ID(id)})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func ops(entries []journal.Committed) []journal.Op {
	out := make([]journal.Op, len(entries))
	for i, c := range entries {
		out[i] = c.Entry.Op
	}
	return out
}

func (e *env) survey(id int64) Survey {
	e.t.Helper()
	s, err := e.svc.Get(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) task(id int64) Task {
	e.t.Helper()
	tasks, err := e.svc.store.queryTasks(e.ctx, e.svc.store.db, `t.id = $1`, id)
	if err != nil || len(tasks) != 1 {
		e.t.Fatalf("node task %d: %v (%v)", id, tasks, err)
	}
	return tasks[0]
}

func (e *env) onlyTask(surveyID int64) Task {
	e.t.Helper()
	ts, err := e.svc.Tasks(e.ctx, surveyID)
	if err != nil || len(ts) != 1 {
		e.t.Fatalf("tasks of survey %d = %+v, %v; want one", surveyID, ts, err)
	}
	return ts[0]
}

func (e *env) member(org, hostID int64) bool {
	e.t.Helper()
	var ok bool
	if err := e.db.QueryRowContext(e.ctx, `SELECT EXISTS (SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2)`, org, hostID).Scan(&ok); err != nil {
		e.t.Fatal(err)
	}
	return ok
}

// lockTo 把任务锁定给节点（节点在别的平面上时只领得到锁定给它的任务）。
func (e *env) lockTo(taskID, nodeID int64) {
	e.exec(`UPDATE node_tasks SET assigned_node_id = $2 WHERE id = $1`, taskID, nodeID)
}

func (e *env) claim(nodeID, networkID int64) []Task {
	e.t.Helper()
	got, err := e.svc.Claim(e.ctx, nodeID, networkID, 10)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *env) create(by journal.Actor, org, networkID int64, target string) Registration {
	e.t.Helper()
	reg, err := e.svc.Create(e.ctx, by, RegisterInput{OrganizationID: org, NetworkID: networkID, RegisterItem: RegisterItem{Target: target}})
	if err != nil {
		e.t.Fatalf("create %s: %v", target, err)
	}
	return reg
}

func (e *env) register(by journal.Actor, org, networkID int64, target string) Registration {
	e.t.Helper()
	reg, err := e.svc.Register(e.ctx, by, RegisterInput{OrganizationID: org, NetworkID: networkID, RegisterItem: RegisterItem{Target: target}})
	if err != nil {
		e.t.Fatalf("register %s: %v", target, err)
	}
	return reg
}

func errKey(err error) string {
	var k interface {
		ErrorKey() (string, map[string]any)
	}
	if errors.As(err, &k) {
		key, _ := k.ErrorKey()
		return key
	}
	return ""
}

func ids(ts []Task) []int64 {
	out := make([]int64, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

// ---- 测试 ----

func TestCreateAdmitsTheHostAndQueuesItsTaskInOneTransaction(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	net := e.network(org)
	alice := journal.User("alice")
	target := ip("10.1")

	reg := e.create(alice, org, net, target)
	if reg.Survey == nil || reg.Survey.Status != StatusQueued || !reg.Created || reg.AlreadyRegistered {
		t.Fatalf("registration = %+v", reg)
	}
	if !e.member(org, reg.Host.ID) {
		t.Fatal("the host did not join the organization")
	}
	task := e.onlyTask(reg.Survey.ID)
	if task.NetworkID != net || task.Key != fmt.Sprintf("net:%d:org:%d:ip:%s", net, org, target) || task.Status != StatusQueued {
		t.Fatalf("task = %+v", task)
	}
	got := e.entries(journal.KindSurvey, reg.Survey.ID)
	if len(got) != 1 || got[0].Entry.Op != journal.OpCreated || got[0].Entry.Actor != alice || got[0].Entry.OrganizationID != org ||
		got[0].Entry.Detail["status"] != StatusQueued || got[0].Entry.Detail["task_id"] != float64(task.ID) {
		t.Fatalf("survey entries = %+v", got)
	}
	if s := e.survey(reg.Survey.ID); s.CreatedBy.Actor() != alice {
		t.Fatalf("stored creator = %+v", s.CreatedBy)
	}

	// 强制重扫：新作业加入同一个在途任务，主机已是成员不再加入
	again := e.create(journal.Session(5, 2, "task:4:1"), org, net, target)
	if again.Survey.ID == reg.Survey.ID || e.onlyTask(again.Survey.ID).ID != task.ID {
		t.Fatalf("the second survey %+v does not share task %d", again.Survey, task.ID)
	}
	if s := e.survey(again.Survey.ID); s.CreatedBy.TeamID != 2 || s.CreatedBy.Label != "task:4:1" {
		t.Fatalf("session creator lost its team and label: %+v", s.CreatedBy)
	}

	// 无主平面：整笔拒绝，主机也不留下
	ownerless := e.network(org)
	e.assets.ownerless[ownerless] = true
	orphan := ip("10.2")
	if _, err := e.svc.Create(e.ctx, alice, RegisterInput{OrganizationID: org, NetworkID: ownerless, RegisterItem: RegisterItem{Target: orphan}}); errKey(err) != "network.ownerless" {
		t.Fatalf("create on an ownerless network = %v", err)
	}
	var n int
	if err := e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM hosts WHERE network_id = $1`, ownerless).Scan(&n); err != nil || n != 0 {
		t.Fatalf("hosts left on the ownerless network = %d, %v", n, err)
	}

	// 独立测绘只许公网；排除规则在动作闸门挡住
	if _, err := e.svc.Create(e.ctx, alice, RegisterInput{NetworkID: net, RegisterItem: RegisterItem{Target: ip("10.3")}}); errKey(err) != "survey.standalonePublicOnly" {
		t.Fatalf("standalone survey on a private network = %v", err)
	}
	blocked := ip("10.4")
	e.excl.exclude(org, blocked)
	if _, err := e.svc.Create(e.ctx, alice, RegisterInput{OrganizationID: org, NetworkID: net, RegisterItem: RegisterItem{Target: blocked}}); errKey(err) != "exclusion.matched" {
		t.Fatalf("create of an excluded target = %v", err)
	}
	if _, err := e.svc.Create(e.ctx, alice, RegisterInput{OrganizationID: 1 << 50, RegisterItem: RegisterItem{Target: ip("198.18")}}); errKey(err) != "organization.notFound" {
		t.Fatalf("create in a missing organization = %v", err)
	}
}

func TestRegisterJoinsOnceAndFinishesAReusedSurveyAtOnce(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	net := e.network(org)
	target := ip("10.5")

	var wg sync.WaitGroup
	regs := make([]Registration, 2)
	errs := make([]error, 2)
	for i := range regs {
		wg.Go(func() {
			regs[i], errs[i] = e.svc.Register(e.ctx, journal.Session(int64(10+i), 0, ""), RegisterInput{OrganizationID: org, NetworkID: net, RegisterItem: RegisterItem{Target: target}})
		})
	}
	wg.Wait()
	var surveys, already int
	for i, r := range regs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if r.Survey != nil {
			surveys++
			if got := e.entries(journal.KindSurvey, r.Survey.ID); !slices.Equal(ops(got), []journal.Op{journal.OpCreated}) {
				t.Fatalf("entries of the registered survey = %v", ops(got))
			}
		}
		if r.AlreadyRegistered {
			already++
		}
	}
	if surveys != 1 || already != 1 {
		t.Fatalf("concurrent registrations = %+v", regs)
	}
	var n int
	if err := e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM surveys WHERE host_id = $1`, regs[0].Host.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("surveys of the host = %d, %v", n, err)
	}

	// 别处测绘过的主机登记进新组织：复用结果，当场结束，只记一条 survey.finished
	scanned := ip("198.18")
	e.exec(`INSERT INTO hosts (network_id, ip, scanned_at) VALUES (1, $1, now())`, scanned)
	other := e.org()
	reg := e.register(journal.User("bob"), other, 0, scanned)
	if reg.Survey == nil || reg.Survey.Status != StatusSucceeded || !e.member(other, reg.Host.ID) {
		t.Fatalf("reused registration = %+v", reg)
	}
	got := e.entries(journal.KindSurvey, reg.Survey.ID)
	if len(got) != 1 || got[0].Entry.Op != journal.OpFinished || got[0].Entry.Detail["created"] != true || got[0].Entry.Detail["reused"] != true ||
		got[0].Entry.Detail["status"] != StatusSucceeded {
		t.Fatalf("entries of the reused survey = %+v", got)
	}
	if ts, _ := e.svc.Tasks(e.ctx, reg.Survey.ID); len(ts) != 0 {
		t.Fatalf("the reused survey queued tasks %+v", ts)
	}
	if again := e.register(journal.User("bob"), other, 0, scanned); !again.AlreadyRegistered || again.Survey != nil {
		t.Fatalf("registering a member again = %+v", again)
	}
}

func TestDeriveAdmitsWhereNotExcludedAndTheChildInheritsTheCreator(t *testing.T) {
	e := newEnv(t)
	orgA, orgB := e.org(), e.org()
	d := domain()
	child := "api." + d
	e.excl.exclude(orgA, child)
	sessA, bob := journal.Session(21, 1, "task:1:1"), journal.User("bob")
	ra := e.register(sessA, orgA, 0, d)
	rb := e.register(bob, orgB, 0, d)
	task := e.onlyTask(ra.Survey.ID)
	if e.onlyTask(rb.Survey.ID).ID != task.ID {
		t.Fatal("the two organizations do not share the domain task")
	}
	nodeNet := e.network(e.org())
	node := e.node(nodeNet)
	e.lockTo(task.ID, node)
	if got := e.claim(node, nodeNet); !slices.Equal(ids(got), []int64{task.ID}) {
		t.Fatalf("claimed %v", ids(got))
	}
	batch := nodeapi.Batch{Hosts: []nodeapi.DerivedHost{{Target: child, Relation: "cname"}}}
	for range 2 { // 批次重发
		if err := e.svc.Ingest(e.ctx, node, task.ID, batch); err != nil {
			t.Fatal(err)
		}
	}
	// 派生主机只加入了组织 B：只有 B 的作业记 survey.reported（列出这台主机与为它建的子作业），重发的一批不记。
	reportedOf := func(surveyID int64) []journal.Committed {
		var out []journal.Committed
		for _, c := range e.entries(journal.KindSurvey, surveyID) {
			if c.Entry.Op == journal.OpReported {
				out = append(out, c)
			}
		}
		return out
	}
	if a := reportedOf(ra.Survey.ID); len(a) != 0 {
		t.Fatalf("organization A got survey.reported %+v for a host it excludes", a)
	}
	repB := reportedOf(rb.Survey.ID)
	if len(repB) != 1 || repB[0].Entry.Actor != bob {
		t.Fatalf("survey.reported of B = %+v, want one on behalf of bob", repB)
	}
	var hostID int64
	if err := e.db.QueryRowContext(e.ctx, `SELECT id FROM hosts WHERE network_id = 1 AND domain = $1`, child).Scan(&hostID); err != nil {
		t.Fatal(err)
	}
	if e.member(orgA, hostID) || !e.member(orgB, hostID) {
		t.Fatalf("membership of the derived host: A %v, B %v", e.member(orgA, hostID), e.member(orgB, hostID))
	}
	if hostEntries := e.entries(journal.KindHost, hostID); len(hostEntries) == 0 || hostEntries[0].Entry.Actor != journal.Node(node) {
		t.Fatalf("the derived host was not recorded as the node's world fact: %+v", hostEntries)
	}
	rows, err := e.db.QueryContext(e.ctx, `SELECT id FROM surveys WHERE host_id = $1`, hostID)
	if err != nil {
		t.Fatal(err)
	}
	children, err := scanIDs(rows)
	if err != nil || len(children) != 1 {
		t.Fatalf("child surveys = %v, %v", children, err)
	}
	c := e.survey(children[0])
	if c.OrganizationID != orgB || c.CreatedBy.Actor() != bob || c.Depth != 1 || c.SourceSurveyID == nil || *c.SourceSurveyID != rb.Survey.ID {
		t.Fatalf("child survey = %+v", c)
	}
	got := e.entries(journal.KindSurvey, c.ID)
	if len(got) != 1 || got[0].Entry.Op != journal.OpCreated || got[0].Entry.Actor != bob || got[0].Entry.Detail["depth"] != float64(1) {
		t.Fatalf("child entries = %+v", got)
	}
	hosts, _ := repB[0].Entry.Detail["hosts"].([]any)
	if len(hosts) != 1 || hosts[0].(map[string]any)["host_id"] != float64(hostID) || hosts[0].(map[string]any)["survey_id"] != float64(c.ID) ||
		hosts[0].(map[string]any)["host"] != child {
		t.Fatalf("survey.reported hosts of B = %+v, want %s with its child survey %d", repB[0].Entry.Detail, child, c.ID)
	}
}

// 只挡测绘的规则：登记照常加入组织，只是不建作业（结果里说明）；强制测绘被拒；派生主机照常加入组织，不为它建子作业。
func TestSurveyOnlyExclusionsAdmitWithoutSurveying(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	bob := journal.User("bob")
	blocked := "bucket.oss." + domain()
	e.excl.excludeFrom(org, blocked, rule.ExclusionActionSurvey)
	reg := e.register(bob, org, 0, blocked)
	if reg.Survey != nil || reg.AlreadyRegistered || !e.member(org, reg.Host.ID) || !strings.Contains(reg.Warning, "not surveyed") {
		t.Fatalf("registration of a survey-excluded host = %+v", reg)
	}
	var n int
	if err := e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM surveys WHERE host_id = $1`, reg.Host.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("surveys of the survey-excluded host = %d, %v", n, err)
	}
	if _, err := e.svc.Create(e.ctx, bob, RegisterInput{OrganizationID: org, RegisterItem: RegisterItem{Target: blocked}}); errKey(err) != "exclusion.matched" {
		t.Fatalf("forced survey of a survey-excluded host = %v", err)
	}
	// 只挡探针的规则不挡测绘
	probed := "vault." + domain()
	e.excl.excludeFrom(org, probed, rule.ExclusionActionProbe)
	if r := e.register(bob, org, 0, probed); r.Survey == nil {
		t.Fatalf("registration of a probe-excluded host = %+v, want a survey", r)
	}

	d := domain()
	child := "oss." + d
	e.excl.excludeFrom(org, child, rule.ExclusionActionSurvey)
	root := e.register(bob, org, 0, d)
	task := e.onlyTask(root.Survey.ID)
	nodeNet := e.network(e.org())
	node := e.node(nodeNet)
	e.lockTo(task.ID, node)
	if got := e.claim(node, nodeNet); !slices.Contains(ids(got), task.ID) {
		t.Fatalf("claimed %v", ids(got))
	}
	if err := e.svc.Ingest(e.ctx, node, task.ID, nodeapi.Batch{Hosts: []nodeapi.DerivedHost{{Target: child, Relation: "cname"}}}); err != nil {
		t.Fatal(err)
	}
	var hostID int64
	if err := e.db.QueryRowContext(e.ctx, `SELECT id FROM hosts WHERE network_id = 1 AND domain = $1`, child).Scan(&hostID); err != nil {
		t.Fatal(err)
	}
	if !e.member(org, hostID) {
		t.Fatal("the survey-excluded derived host did not join the organization")
	}
	if err := e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM surveys WHERE host_id = $1`, hostID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("child surveys of the survey-excluded derived host = %d, %v", n, err)
	}
	var reported []journal.Committed
	for _, c := range e.entries(journal.KindSurvey, root.Survey.ID) {
		if c.Entry.Op == journal.OpReported {
			reported = append(reported, c)
		}
	}
	if len(reported) != 1 || reported[0].Entry.Detail["depth"] != float64(0) {
		t.Fatalf("survey.reported of the root survey = %+v, want one at depth 0", reported)
	}
	// 作业结束：摘要与结束消息列出作业期间由它派生加入组织的主机（派生作业不定时回报，planner 从这里知道它们）
	if err := e.svc.Complete(e.ctx, node, task.ID, nodeapi.Result{}); err != nil {
		t.Fatal(err)
	}
	done := e.survey(root.Survey.ID)
	if !slices.Equal(done.Summary.Joined, []string{child}) || !strings.Contains(done.Text(), "Hosts that joined the organization from it: "+child) {
		t.Fatalf("finished root survey summary = %+v, text %q; want %s joined", done.Summary, done.Text(), child)
	}
}

func TestRunRelocksQueuedTasksWithoutAnyClaim(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	entryNet := e.network(e.org())
	n1, n2 := e.node(entryNet), e.node(entryNet)
	e.routes.set(plane, Route{Reachable: true, EntryNodeID: n1, Steps: json.RawMessage(`[{"resource_id":1}]`)})
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); e.svc.Run(ctx) }()
	defer func() { cancel(); <-done }()

	reg := e.create(journal.User("alice"), org, plane, ip("10.6"))
	task := e.onlyTask(reg.Survey.ID)
	waitFor := func(want int64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur := e.task(task.ID); cur.AssignedNodeID != nil && *cur.AssignedNodeID == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("task %d is not locked to node %d: %+v", task.ID, want, e.task(task.ID))
	}
	waitFor(n1)
	e.routes.set(plane, Route{Reachable: true, EntryNodeID: n2})
	e.svc.RouteSoon() // 入口节点吊销之后的反应
	waitFor(n2)
}

func TestClaimReroutesAStaleRouteWithoutCountingTheAttempt(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	entryNet := e.network(e.org())
	n1, n2 := e.node(entryNet), e.node(entryNet)
	b := e.bridge()
	e.routes.set(plane, Route{Reachable: true, EntryNodeID: n1, BridgeID: &b, BridgeGeneration: 1})
	reg := e.create(journal.User("alice"), org, plane, ip("10.7"))
	e.svc.RouteSoon()
	e.svc.routeQueued(e.ctx)
	task := e.task(e.onlyTask(reg.Survey.ID).ID)
	if task.AssignedNodeID == nil || *task.AssignedNodeID != n1 || task.BridgeGeneration == nil || *task.BridgeGeneration != 1 {
		t.Fatalf("routed task = %+v", task)
	}

	// 网桥改了（代次 2、入口换成 n2）：n1 领到后不下发，退回不计尝试，换上新路线
	e.routes.set(plane, Route{Reachable: true, EntryNodeID: n2, BridgeID: &b, BridgeGeneration: 2})
	if got := e.claim(n1, entryNet); len(got) != 0 {
		t.Fatalf("n1 got the stale task: %+v", got)
	}
	cur := e.task(task.ID)
	if cur.Status != StatusQueued || cur.Attempts != 0 || *cur.AssignedNodeID != n2 || *cur.BridgeGeneration != 2 {
		t.Fatalf("rerouted task = %+v", cur)
	}
	got := e.claim(n2, entryNet)
	if len(got) != 1 || got[0].ID != task.ID || *got[0].BridgeGeneration != 2 || got[0].Attempts != 1 {
		t.Fatalf("n2 claimed %+v", got)
	}

	// 只是代次变了，入口还是领取方：换上新路线照常下发
	e.routes.set(plane, Route{Reachable: true, EntryNodeID: n2, BridgeID: &b, BridgeGeneration: 3})
	if err := e.svc.Release(e.ctx, n2, task.ID); err != nil {
		t.Fatal(err)
	}
	got = e.claim(n2, entryNet)
	if len(got) != 1 || *got[0].BridgeGeneration != 3 {
		t.Fatalf("n2 claimed %+v", got)
	}
}

func TestClaimRechecksExclusionsPerOrganization(t *testing.T) {
	e := newEnv(t)
	orgA, orgB := e.org(), e.org()
	d := domain()
	ra := e.register(journal.User("alice"), orgA, 0, d)
	rb := e.register(journal.User("bob"), orgB, 0, d)
	task := e.onlyTask(ra.Survey.ID)
	nodeNet := e.network(e.org())
	node := e.node(nodeNet)
	e.lockTo(task.ID, node)
	e.excl.exclude(orgA, d) // 入队之后才加的规则

	if got := e.claim(node, nodeNet); !slices.Equal(ids(got), []int64{task.ID}) {
		t.Fatalf("claimed %v; the task still serves organization B", ids(got))
	}
	a, b := e.survey(ra.Survey.ID), e.survey(rb.Survey.ID)
	if a.Status != StatusFailed || !strings.Contains(a.Error, "excluded") || b.Status != StatusRunning {
		t.Fatalf("after the claim: A %s %q, B %s", a.Status, a.Error, b.Status)
	}
	got := e.entries(journal.KindSurvey, a.ID)
	if !slices.Equal(ops(got), []journal.Op{journal.OpCreated, journal.OpStarted, journal.OpFinished}) ||
		got[2].Entry.Detail["excluded"] != true || got[2].Entry.Detail["status"] != StatusFailed || got[2].Entry.Detail["cancelled"] != nil {
		t.Fatalf("entries of A = %+v", got)
	}

	// 两个组织都排除时任务结束，不下发
	if err := e.svc.Release(e.ctx, node, task.ID); err != nil {
		t.Fatal(err)
	}
	e.excl.exclude(orgB, d)
	if got := e.claim(node, nodeNet); len(got) != 0 {
		t.Fatalf("claimed %v though every survey excludes the target", ids(got))
	}
	if cur := e.task(task.ID); cur.Status != StatusFailed || !strings.HasPrefix(cur.Error, "no active survey needs this task") {
		t.Fatalf("task = %s %q", cur.Status, cur.Error)
	}
}

func TestRenewOfAReleasedTaskIsLostAndRecordsNothing(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	reg := e.create(journal.User("alice"), org, plane, ip("10.8"))
	task := e.onlyTask(reg.Survey.ID)
	if got := e.claim(node, plane); len(got) != 1 {
		t.Fatalf("claimed %v", ids(got))
	}
	if _, err := e.svc.Renew(e.ctx, node, task.ID, json.RawMessage(`{"done":1}`)); err != nil {
		t.Fatal(err)
	}
	before := len(e.entries(journal.KindSurvey, reg.Survey.ID))
	if err := e.svc.Release(e.ctx, node, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Renew(e.ctx, node, task.ID, nil); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("renew after release = %v", err)
	}
	if after := len(e.entries(journal.KindSurvey, reg.Survey.ID)); after != before {
		t.Fatalf("release and renew recorded %d entries", after-before)
	}
	if cur := e.task(task.ID); cur.Status != StatusQueued || cur.Attempts != 0 {
		t.Fatalf("released task = %+v", cur)
	}
}

func TestIngestRecordsAsTheNodeAndRollsTheBatchBack(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	target := ip("10.9")
	reg := e.create(journal.User("alice"), org, plane, target)
	task := e.onlyTask(reg.Survey.ID)
	e.claim(node, plane)

	obs := json.RawMessage(fmt.Sprintf(`{"ip":%q,"port":80}`, target))
	if err := e.svc.Ingest(e.ctx, node, task.ID, nodeapi.Batch{Observations: []json.RawMessage{obs}}); err != nil {
		t.Fatal(err)
	}
	asset, err := e.w.Entries(e.ctx, journal.Query{Kind: journal.KindAsset, EntityID: fmt.Sprintf("network-%d", plane)})
	if err != nil || len(asset) != 1 || asset[0].Entry.Actor != journal.Node(node) {
		t.Fatalf("observation entries = %+v, %v", asset, err)
	}
	if cur := e.task(task.ID); string(cur.Result) != `{"observations": 1}` {
		t.Fatalf("task result = %s", cur.Result)
	}
	// 写了新端点的一批为作业的组织记 survey.reported（实体是作业，actor 是发起人）；节点重发同一批什么也不改，不记。
	reported := func() []journal.Committed {
		var out []journal.Committed
		for _, c := range e.entries(journal.KindSurvey, reg.Survey.ID) {
			if c.Entry.Op == journal.OpReported {
				out = append(out, c)
			}
		}
		return out
	}
	got := reported()
	if len(got) != 1 || got[0].Entry.OrganizationID != org || got[0].Entry.Actor != journal.User("alice") {
		t.Fatalf("survey.reported entries = %+v", got)
	}
	d := got[0].Entry.Detail
	assets, _ := d["assets"].([]any)
	if d["host_id"] != float64(reg.Host.ID) || d["task_id"] != float64(task.ID) || d["observations"] != float64(1) || len(assets) != 1 ||
		assets[0].(map[string]any)["label"] != fmt.Sprintf("%s:80", target) || assets[0].(map[string]any)["created"] != true {
		t.Fatalf("survey.reported detail = %+v", d)
	}
	if err := e.svc.Ingest(e.ctx, node, task.ID, nodeapi.Batch{Observations: []json.RawMessage{obs}, Progress: json.RawMessage(`{"done":2}`)}); err != nil {
		t.Fatal(err)
	}
	if n := len(reported()); n != 1 {
		t.Fatalf("a resent batch recorded %d survey.reported entries, want still 1", n)
	}

	// 一条观测不在任务目标上：整批回滚，同批的派生主机也不留下
	derived := domain()
	bad := nodeapi.Batch{
		Hosts:        []nodeapi.DerivedHost{{Target: derived, Relation: "cert"}},
		Observations: []json.RawMessage{json.RawMessage(`{"ip":"10.255.255.254","port":80}`)},
	}
	if err := e.svc.Ingest(e.ctx, node, task.ID, bad); err == nil {
		t.Fatal("a batch with a foreign observation was accepted")
	}
	var n int
	if err := e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM hosts WHERE domain = $1`, derived).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the rolled back batch left %d hosts (%v)", n, err)
	}

	if err := e.svc.Release(e.ctx, node, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Ingest(e.ctx, node, task.ID, nodeapi.Batch{Observations: []json.RawMessage{obs}}); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("ingest without the lease = %v", err)
	}
}

func TestCompleteFinishesTheSurveyOnce(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	reg := e.create(journal.User("alice"), org, plane, ip("10.10"))
	task := e.onlyTask(reg.Survey.ID)
	e.claim(node, plane)
	if err := e.svc.Complete(e.ctx, node, task.ID, nodeapi.Result{}); err != nil {
		t.Fatal(err)
	}
	s := e.survey(reg.Survey.ID)
	if s.Status != StatusSucceeded || s.FinishedAt == nil {
		t.Fatalf("survey = %+v", s)
	}
	got := e.entries(journal.KindSurvey, s.ID)
	if !slices.Equal(ops(got), []journal.Op{journal.OpCreated, journal.OpStarted, journal.OpFinished}) || got[2].Entry.Actor != journal.User("alice") {
		t.Fatalf("entries = %+v", got)
	}
	var scanned bool
	if err := e.db.QueryRowContext(e.ctx, `SELECT scanned_at IS NOT NULL FROM hosts WHERE id = $1`, reg.Host.ID).Scan(&scanned); err != nil || !scanned {
		t.Fatalf("host scanned = %v, %v", scanned, err)
	}
	if err := e.svc.Complete(e.ctx, node, task.ID, nodeapi.Result{}); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("second complete = %v", err)
	}
	if n := len(e.entries(journal.KindSurvey, s.ID)); n != 3 {
		t.Fatalf("entries after the second complete = %d", n)
	}
}

func TestFailEndsTheSurveysExclusiveTasksOnly(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	alice := journal.User("alice")
	j1 := e.create(alice, org, plane, ip("10.11"))
	j2 := e.create(alice, org, plane, ip("10.12"))
	t1, t2 := e.onlyTask(j1.Survey.ID), e.onlyTask(j2.Survey.ID)
	var t3 int64
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		if _, _, _, err := e.svc.store.ensureTaskTx(e.ctx, tx, plane, org, t2.Kind, t2.Payload, []int64{j1.Survey.ID}); err != nil {
			return err
		}
		var err error
		t3, _, _, err = e.svc.store.ensureTaskTx(e.ctx, tx, plane, org, nodeapi.KindIP, nodeapi.Payload{IP: ip("10.13")}, []int64{j1.Survey.ID})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		got, err := e.svc.Claim(e.ctx, node, plane, 1)
		if err != nil || len(got) != 1 || got[0].ID != t1.ID {
			t.Fatalf("claim %d = %v, %v", attempt, ids(got), err)
		}
		if err := e.svc.Fail(e.ctx, node, t1.ID, "boom"); err != nil {
			t.Fatal(err)
		}
	}
	if s := e.survey(j1.Survey.ID); s.Status != StatusFailed || !strings.Contains(s.Error, "failed on all 3 attempts: boom") {
		t.Fatalf("survey 1 = %s %q", s.Status, s.Error)
	}
	if cur := e.task(t3); cur.Status != StatusFailed || !strings.HasPrefix(cur.Error, "no active survey needs this task") {
		t.Fatalf("the exclusive task = %s %q", cur.Status, cur.Error)
	}
	if cur := e.task(t2.ID); cur.Status != StatusQueued {
		t.Fatalf("the shared task = %s", cur.Status)
	}
	if s := e.survey(j2.Survey.ID); s.Status != StatusQueued {
		t.Fatalf("survey 2 = %s", s.Status)
	}
	got := e.entries(journal.KindSurvey, j1.Survey.ID)
	if last := got[len(got)-1].Entry; last.Op != journal.OpFinished || last.Actor != alice || last.Detail["status"] != StatusFailed {
		t.Fatalf("entries of survey 1 = %+v", got)
	}
}

func TestCancelEndsTheWorkTheAuthorizationNoLongerCovers(t *testing.T) {
	e := newEnv(t)
	orgA, orgB := e.org(), e.org()
	plane := e.network(orgA)
	node := e.node(plane)
	alice, bob, admin := journal.User("alice"), journal.User("bob"), journal.User("admin")
	onPlane := e.create(alice, orgA, plane, ip("10.14"))
	planeTask := e.onlyTask(onPlane.Survey.ID)
	if got := e.claim(node, plane); !slices.Equal(ids(got), []int64{planeTask.ID}) {
		t.Fatalf("claimed %v", ids(got))
	}
	d := domain()
	ra := e.register(alice, orgA, 0, d)
	rb := e.register(bob, orgB, 0, d)
	shared := e.onlyTask(ra.Survey.ID)

	// 预览与删除同一组谓词：组织的在途作业与组织平面上的在途任务关联的作业
	preview, _, err := e.svc.OrganizationDeletionPreview(e.ctx, orgA)
	if err != nil || preview["surveys_cancelled"] != 2 {
		t.Fatalf("deletion preview = %v, %v; want 2 surveys cancelled", preview, err)
	}
	var counts map[string]int64
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) (err error) {
		counts, err = e.svc.OrganizationDeletingTx(e.ctx, tx, orgA, admin)
		return err
	}); err != nil || counts["surveys_cancelled"] != preview["surveys_cancelled"] {
		t.Fatalf("deletion counts = %v, %v; want what the preview gave (%v)", counts, err, preview)
	}
	for _, id := range []int64{onPlane.Survey.ID, ra.Survey.ID} {
		s := e.survey(id)
		got := e.entries(journal.KindSurvey, id)
		last := got[len(got)-1].Entry
		if s.Status != StatusFailed || s.Error != "organization deleted" || last.Op != journal.OpFinished || last.Actor != admin || last.Detail["cancelled"] != true {
			t.Fatalf("survey %d after the deletion: %s %q, %+v", id, s.Status, s.Error, last)
		}
	}
	if cur := e.task(planeTask.ID); cur.Status != StatusFailed {
		t.Fatalf("the task on the organization's plane = %s", cur.Status)
	}
	if _, err := e.svc.Renew(e.ctx, node, planeTask.ID, nil); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("renew of the ended task = %v", err)
	}
	if cur, s := e.task(shared.ID), e.survey(rb.Survey.ID); cur.Status != StatusQueued || s.Status != StatusQueued {
		t.Fatalf("the shared task %s and B's survey %s must go on", cur.Status, s.Status)
	}
	again := len(e.entries(journal.KindSurvey, ra.Survey.ID))
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		_, err := e.svc.OrganizationDeletingTx(e.ctx, tx, orgA, admin)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := len(e.entries(journal.KindSurvey, ra.Survey.ID)); n != again {
		t.Fatal("a repeated cancel recorded again")
	}

	// 主机移出组织：B 针对它的作业取消，不再有在途作业的共用任务结束
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		return e.svc.HostsLeavingTx(e.ctx, tx, orgB, []int64{rb.Host.ID}, bob)
	}); err != nil {
		t.Fatal(err)
	}
	if s, cur := e.survey(rb.Survey.ID), e.task(shared.ID); s.Status != StatusFailed || s.Error != "host removed from organization" || cur.Status != StatusFailed {
		t.Fatalf("after the host left: survey %s %q, task %s", s.Status, s.Error, cur.Status)
	}

	// 操作员取消：在途的失败并记 cancelled，已结束的不变
	op := e.create(alice, orgB, 0, ip("198.18"))
	if s, err := e.svc.Cancel(e.ctx, admin, op.Survey.ID); err != nil || s.Status != StatusFailed {
		t.Fatalf("cancel = %+v, %v", s, err)
	}
	if cur := e.task(e.onlyTask(op.Survey.ID).ID); cur.Status != StatusFailed {
		t.Fatalf("the cancelled survey's task = %s", cur.Status)
	}
	n := len(e.entries(journal.KindSurvey, op.Survey.ID))
	if _, err := e.svc.Cancel(e.ctx, admin, op.Survey.ID); err != nil || len(e.entries(journal.KindSurvey, op.Survey.ID)) != n {
		t.Fatalf("cancelling a finished survey = %v", err)
	}
	if _, err := e.svc.Cancel(e.ctx, admin, 1<<50); !errors.As(err, new(NotFoundError)) {
		t.Fatalf("cancel of a missing survey = %v", err)
	}
}

func TestSweepExpiresLeasesAndSettlesWithoutClaims(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	alice := journal.User("alice")
	crashed := e.create(alice, org, plane, ip("10.15"))
	ct := e.onlyTask(crashed.Survey.ID)
	retried := e.create(alice, org, plane, ip("10.16"))
	rt := e.onlyTask(retried.Survey.ID)
	e.claim(node, plane)
	e.exec(`UPDATE node_tasks SET lease_expires_at = now() - interval '1 minute' WHERE id = ANY($1)`, []int64{ct.ID, rt.ID})
	e.exec(`UPDATE node_tasks SET attempts = $2 WHERE id = $1`, ct.ID, MaxAttempts)
	settled := e.create(alice, org, plane, ip("10.17"))
	st := e.onlyTask(settled.Survey.ID)
	e.exec(`UPDATE node_tasks SET status = 'succeeded', finished_at = now() WHERE id = $1`, st.ID)

	if err := e.svc.Sweep(e.ctx); err != nil {
		t.Fatal(err)
	}
	if cur, s := e.task(ct.ID), e.survey(crashed.Survey.ID); cur.Status != StatusFailed || s.Status != StatusFailed || !strings.Contains(s.Error, "lease expired") {
		t.Fatalf("exhausted: task %s, survey %s %q", cur.Status, s.Status, s.Error)
	}
	if cur := e.task(rt.ID); cur.Status != StatusQueued || cur.NodeID != nil {
		t.Fatalf("retried task = %+v", cur)
	}
	if s := e.survey(settled.Survey.ID); s.Status != StatusSucceeded {
		t.Fatalf("unsettled survey = %s", s.Status)
	}
	if got := e.entries(journal.KindSurvey, settled.Survey.ID); ops(got)[len(got)-1] != journal.OpFinished {
		t.Fatalf("entries of the settled survey = %v", ops(got))
	}
	// 没有在途作业的在途任务被结束
	e.exec(`UPDATE surveys SET status = 'failed' WHERE id = $1`, retried.Survey.ID)
	if err := e.svc.Sweep(e.ctx); err != nil {
		t.Fatal(err)
	}
	if cur := e.task(rt.ID); cur.Status != StatusFailed {
		t.Fatalf("stray task = %s", cur.Status)
	}
}

// TestReleaseNodeReturnsAllItsWork：节点吊销、删除或换平面时它持有的任务全部退回，不按领取时刻切分，不计尝试。
func TestReleaseNodeReturnsAllItsWork(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	plane := e.network(org)
	node := e.node(plane)
	old := e.create(journal.User("alice"), org, plane, ip("10.18"))
	e.claim(node, plane)
	fresh := e.create(journal.User("alice"), org, plane, ip("10.19"))
	e.claim(node, plane)

	bob := journal.User("bob") // 吊销或移动节点的操作员，反应替他执行
	n, err := e.svc.ReleaseNode(e.ctx, bob, node, "41")
	if err != nil || n != 2 {
		t.Fatalf("released %d, %v; want both", n, err)
	}
	for _, reg := range []Registration{old, fresh} {
		if cur := e.task(e.onlyTask(reg.Survey.ID).ID); cur.Status != StatusQueued || cur.Attempts != 0 {
			t.Fatalf("a released task = %+v", cur)
		}
		got := e.entries(journal.KindSurvey, reg.Survey.ID)
		last := got[len(got)-1].Entry
		if last.Op != journal.OpRequeued || last.Actor != bob || last.Detail["cause"] != "41" || last.Detail["refund"] != true {
			t.Fatalf("the released survey's last entry = %+v, want requeued by bob with the cause", last)
		}
	}
}

// TestNonPublicTasksArePerOrganizationAndRoutedForIt：非公网平面（如没有单一主人的 local 平面）上两个组织测同一个地址各有一个任务，
// 各按自己组织的路线锁定，不在一个组织的立足点上替另一个组织扫描。
func TestNonPublicTasksArePerOrganizationAndRoutedForIt(t *testing.T) {
	e := newEnv(t)
	a, b := e.org(), e.org()
	owner := e.id(`INSERT INTO hosts (network_id, ip) VALUES (1, $1) RETURNING id`, ip("198.18"))
	local := e.id(`INSERT INTO networks (key, kind, name, owner_host_id) VALUES ($1, 'local', $1, $2) RETURNING id`, "local:test:"+token(), owner)
	target := ip("10.31")
	ta := e.onlyTask(e.create(journal.User("alice"), a, local, target).Survey.ID)
	tb := e.onlyTask(e.create(journal.User("bob"), b, local, target).Survey.ID)
	if ta.ID == tb.ID {
		t.Fatal("two organizations must not share a task on a non-public plane")
	}
	na, nb := e.node(1), e.node(1)
	ba, bb := e.bridge(), e.bridge()
	e.routes.setFor(a, local, Route{Reachable: true, EntryNodeID: na, BridgeID: &ba, BridgeGeneration: 1, Steps: json.RawMessage(`[{"hop":1}]`)})
	e.routes.setFor(b, local, Route{Reachable: true, EntryNodeID: nb, BridgeID: &bb, BridgeGeneration: 1, Steps: json.RawMessage(`[{"hop":1}]`)})
	e.svc.RouteSoon()
	e.svc.routeQueued(e.ctx)
	if got := e.task(ta.ID); got.AssignedNodeID == nil || *got.AssignedNodeID != na || got.BridgeID == nil || *got.BridgeID != ba {
		t.Fatalf("organization a's task must take a's route, got %+v", got)
	}
	if got := e.task(tb.ID); got.AssignedNodeID == nil || *got.AssignedNodeID != nb || got.BridgeID == nil || *got.BridgeID != bb {
		t.Fatalf("organization b's task must take b's route, got %+v", got)
	}
}

func TestRebindMovesTasksAndRefreshesSurveyHostKeys(t *testing.T) {
	e := newEnv(t)
	org := e.org()
	from, to := e.network(org), e.network(org)
	reg := e.create(journal.User("alice"), org, from, ip("10.20"))
	task := e.onlyTask(reg.Survey.ID)
	e.exec(`UPDATE hosts SET network_id = $2 WHERE id = $1`, reg.Host.ID, to) // asset 改了主机的平面与键
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		return e.svc.RebindTx(e.ctx, tx, Merge{Networks: map[int64]int64{from: to}, Rekeyed: []int64{reg.Host.ID}}, journal.User("alice"))
	}); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := e.db.QueryRowContext(e.ctx, `SELECT key FROM hosts WHERE id = $1`, reg.Host.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if s := e.survey(reg.Survey.ID); s.Host != key || key == reg.Host.Key {
		t.Fatalf("survey host = %q, host key %q (was %q)", s.Host, key, reg.Host.Key)
	}
	if cur := e.task(task.ID); cur.NetworkID != to || !strings.HasPrefix(cur.Key, fmt.Sprintf("net:%d:", to)) {
		t.Fatalf("task = %+v", cur)
	}
	entries := e.entries(journal.KindSurvey, reg.Survey.ID)
	if last := entries[len(entries)-1].Entry; last.Op != journal.OpUpdated || last.Actor != journal.User("alice") || fmt.Sprint(last.Detail["fields"]) != "[host]" {
		t.Fatalf("rekey entry of the survey = %+v", last)
	}
}

// 默认网桥为 TUN 模式的组织不测绘公网目标：强制测绘被拒，登记只入库；入队之后才开启 TUN 模式的，在领取时结束它的作业，同一任务照样服务别的组织。
// 私网平面不受影响，策略读不出来时不放行。
func TestTunEgressStopsPublicSurveys(t *testing.T) {
	e := newEnv(t)
	by := journal.User("alice")
	tun, open := e.org(), e.org()
	d := domain()
	ra, rb := e.register(by, tun, 0, d), e.register(by, open, 0, d)
	task := e.onlyTask(ra.Survey.ID)
	e.routes.setTun(tun, true)

	nodeNet := e.network(e.org())
	node := e.node(nodeNet)
	e.lockTo(task.ID, node)
	if got := e.claim(node, nodeNet); !slices.Equal(ids(got), []int64{task.ID}) {
		t.Fatalf("claimed %v; the task still serves the other organization", ids(got))
	}
	if a, b := e.survey(ra.Survey.ID), e.survey(rb.Survey.ID); a.Status != StatusFailed || !strings.Contains(a.Error, "TUN mode") || b.Status != StatusRunning {
		t.Fatalf("after the claim: tun %s %q, open %s", a.Status, a.Error, b.Status)
	}

	in := func(net int64, target string) RegisterInput {
		return RegisterInput{OrganizationID: tun, NetworkID: net, RegisterItem: RegisterItem{Target: target}}
	}
	if _, err := e.svc.Create(e.ctx, by, in(0, domain())); errKey(err) != "survey.tunEgress" {
		t.Fatalf("a forced public survey: %v", err)
	}
	if reg := e.register(by, tun, 0, domain()); !reg.Created || reg.Survey != nil || !strings.Contains(reg.Warning, "not surveyed") {
		t.Fatalf("a public host is registered but not surveyed, got %+v", reg)
	}
	if reg := e.create(by, tun, e.network(tun), ip("10.40")); reg.Survey == nil {
		t.Fatalf("a private plane is still surveyed, got %+v", reg)
	}
	e.routes.policyErr = errors.New("db down")
	if _, err := e.svc.Register(e.ctx, by, in(0, domain())); !errors.Is(err, e.routes.policyErr) {
		t.Fatalf("an unreadable policy must refuse, got %v", err)
	}
}

// .onion 只经组织默认网桥测绘（TUN 模式时也可以）：任务不跨组织共享，只交给路线的入口节点并带上路线；没有路线时拒绝。
func TestOnionSurveysRunOverTheDefaultBridge(t *testing.T) {
	e := newEnv(t)
	by := journal.User("alice")
	a, b := e.org(), e.org()
	onion := token() + token() + ".onion"
	if _, err := e.svc.Create(e.ctx, by, RegisterInput{OrganizationID: a, RegisterItem: RegisterItem{Target: onion}}); errKey(err) != "survey.onionRoute" {
		t.Fatalf("without a route: %v", err)
	}
	if _, err := e.svc.Create(e.ctx, by, RegisterInput{RegisterItem: RegisterItem{Target: onion}}); errKey(err) != "survey.onionRoute" {
		t.Fatalf("without an organization: %v", err)
	}

	nodeNet := e.network(e.org())
	n1, n2 := e.node(nodeNet), e.node(nodeNet)
	br := e.bridge()
	route := Route{Reachable: true, EntryNodeID: n2, BridgeID: &br, BridgeGeneration: 1, Steps: json.RawMessage(`[{"kind":"proxy"}]`), Raw: json.RawMessage(`[{"kind":"proxy","proxy_url":"socks5h://tor:9050"}]`)}
	e.routes.setTun(a, true)
	e.routes.setFor(a, 1, route)
	e.routes.setFor(b, 1, route)
	ta := e.onlyTask(e.create(by, a, 0, onion).Survey.ID)
	tb := e.onlyTask(e.create(by, b, 0, onion).Survey.ID)
	if ta.ID == tb.ID {
		t.Fatal("two organizations must not share an onion task: each goes out over its own bridge")
	}
	e.lockTo(ta.ID, n1)
	if got := e.claim(n1, nodeNet); len(got) != 0 {
		t.Fatalf("node %d claimed %v, the route starts at node %d", n1, ids(got), n2)
	}
	e.svc.RouteSoon()
	e.svc.routeQueued(e.ctx)
	got := e.claim(n2, nodeNet)
	if !slices.Equal(ids(got), []int64{ta.ID, tb.ID}) || string(got[0].RawRoute) != string(route.Raw) {
		t.Fatalf("claimed %+v; want both organizations' tasks with their route", got)
	}

	// 网桥暂不可达（如 Tor 所在节点离线）时任务回到队列等待选路，不判失败，也不被目标平面的其他节点领取。
	tc := e.onlyTask(e.create(by, a, 0, "again."+onion).Survey.ID)
	e.lockTo(tc.ID, n2)
	e.routes.setFor(a, 1, Route{Reason: "node offline"})
	if got := e.claim(n2, nodeNet); len(got) != 0 {
		t.Fatalf("claimed %v without a route", ids(got))
	}
	e.exec(`UPDATE node_tasks SET network_id = $2 WHERE id = $1`, tc.ID, nodeNet)
	if got := e.claim(n1, nodeNet); len(got) != 0 {
		t.Fatalf("a resident node claimed the unrouted onion task %v", ids(got))
	}
	if c := e.task(tc.ID); c.Status != StatusQueued || c.AssignedNodeID != nil {
		t.Fatalf("the unreachable onion task is %s for node %v; want it queued and unassigned", c.Status, c.AssignedNodeID)
	}
}

// 派生出的 .onion 与登记同规则：没有路线（无组织，或组织没有代理出口的默认网桥）时只登记主机，不建作业，否则作业永远排队。
func TestDerivedOnionHostsAreSurveyedOnlyWithARoute(t *testing.T) {
	e := newEnv(t)
	by := journal.User("alice")
	routed, unrouted := e.org(), e.org()
	e.routes.setFor(routed, 1, Route{Reachable: true, EntryNodeID: 1, Steps: json.RawMessage(`[{"kind":"proxy"}]`)})
	node := e.node(1)
	for i, c := range []struct {
		org  int64
		want int
	}{{0, 0}, {unrouted, 0}, {routed, 1}} {
		task := e.onlyTask(e.create(by, c.org, 0, fmt.Sprintf("198.51.%d.%d", rand.IntN(256), 1+rand.IntN(250))).Survey.ID)
		e.lockTo(task.ID, node)
		e.claim(node, 1)
		onion := token() + token() + ".onion"
		if err := e.svc.Ingest(e.ctx, node, task.ID, nodeapi.Batch{Hosts: []nodeapi.DerivedHost{{Target: onion, Relation: "cert"}}}); err != nil {
			t.Fatal(err)
		}
		var hosts, surveys int
		if err := e.db.QueryRowContext(e.ctx, `SELECT (SELECT count(*) FROM hosts WHERE key = $1), (SELECT count(*) FROM surveys WHERE host = $1)`, onion).Scan(&hosts, &surveys); err != nil {
			t.Fatal(err)
		}
		if hosts != 1 || surveys != c.want {
			t.Errorf("case %d (organization %d): %d hosts and %d surveys of %s, want 1 and %d", i, c.org, hosts, surveys, onion, c.want)
		}
	}
}
