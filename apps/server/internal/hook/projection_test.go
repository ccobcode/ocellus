package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/httpx"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/survey"
)

// world 是投影读到的此刻状态（测试替身）：组织、主机与成员关系，资产，资源，漏洞与测绘作业。
type world struct {
	orgs      map[int64]bool
	hosts     map[int64]asset.HostRow
	members   map[int64]map[int64][]int64 // 组织 -> 主机 -> 派生来源主机
	assets    map[int64]asset.Asset
	resources map[int64]resource.Resource
	finds     map[int64]finding.Finding
	surveys   map[int64]survey.Survey
	probes    map[int64]journal.Actor // 探针 -> 发起人
}

func newWorld(orgs ...int64) *world {
	w := &world{orgs: map[int64]bool{}, hosts: map[int64]asset.HostRow{}, members: map[int64]map[int64][]int64{},
		assets: map[int64]asset.Asset{}, resources: map[int64]resource.Resource{}, finds: map[int64]finding.Finding{},
		surveys: map[int64]survey.Survey{}, probes: map[int64]journal.Actor{}}
	for _, o := range orgs {
		w.orgs[o] = true
		w.members[o] = map[int64][]int64{}
	}
	return w
}

func (w *world) host(id int64, key string, orgs ...int64) {
	w.hosts[id] = asset.HostRow{Host: asset.Host{ID: id, Key: key, Kind: "ip"}}
	for _, o := range orgs {
		w.members[o][id] = nil
	}
}

func (w *world) asset(id, hostID int64, port int) {
	w.assets[id] = asset.Asset{ID: id, Kind: "endpoint", HostID: hostID, Host: w.hosts[hostID].Key, Port: port, Transport: "tcp", Protocol: "ssh"}
}

func (w *world) readers() MotiveReaders {
	return MotiveReaders{Hosts: fakeHosts{w}, Resources: fakeResources{w}, Findings: fakeFindings{w}, Surveys: fakeSurveys{w},
		Organizations: fakeOrganizations{w}, Probes: fakeOriginators{w}}
}

type fakeOriginators struct{ w *world }

func (f fakeOriginators) Originator(_ context.Context, a journal.Actor) (journal.Actor, error) {
	if id, ok := probe.BackfillProbeID(a); ok {
		if o, ok := f.w.probes[id]; ok {
			return o, nil
		}
	}
	return a, nil
}

type fakeHosts struct{ w *world }

func (f fakeHosts) HostRow(_ context.Context, hostID, org int64) (asset.HostRow, error) {
	row, ok := f.w.hosts[hostID]
	if !ok {
		return asset.HostRow{}, asset.NotFoundError{Msg: "host not found"}
	}
	if src, member := f.w.members[org][hostID]; member {
		row.Membership = &asset.HostMembership{Source: asset.SourceRegistered, Sources: []string{}, SourceIDs: src}
		if len(src) > 0 {
			row.Membership.Source = asset.SourceDerived
		}
		for _, s := range src {
			row.Membership.Sources = append(row.Membership.Sources, f.w.hosts[s].Key)
		}
	}
	return row, nil
}

func (f fakeHosts) HostAssets(_ context.Context, hostID int64, _ int) ([]asset.Asset, int64, error) {
	var out []asset.Asset
	for _, a := range f.w.assets {
		if a.HostID == hostID {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b asset.Asset) int { return a.Port - b.Port })
	return out, int64(len(out)), nil
}

func (f fakeHosts) Asset(_ context.Context, id int64) (asset.Asset, error) {
	if a, ok := f.w.assets[id]; ok {
		return a, nil
	}
	return asset.Asset{}, asset.NotFoundError{Msg: "asset not found"}
}

func (f fakeHosts) ListHosts(ctx context.Context, q asset.HostFilter) (httpx.Page[asset.HostRow], error) {
	var ids []int64
	for id := range f.w.members[q.OrganizationID] {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var rows []asset.HostRow
	for _, id := range ids {
		row, _ := f.HostRow(ctx, id, q.OrganizationID)
		rows = append(rows, row)
	}
	return page(rows, q.Limit, q.Offset), nil
}

func page[T any](all []T, limit, offset int) httpx.Page[T] {
	p := httpx.Page[T]{Items: []T{}, Total: len(all)}
	if offset < len(all) {
		p.Items = all[offset:min(len(all), offset+limit)]
	}
	return p
}

type fakeResources struct{ w *world }

func (f fakeResources) Get(_ context.Context, _, id int64) (resource.Resource, error) {
	if c, ok := f.w.resources[id]; ok {
		return c, nil
	}
	return resource.Resource{}, resource.ErrNotFound
}

func (f fakeResources) List(_ context.Context, _ int64, q resource.Filter) (httpx.Page[resource.Resource], error) {
	var out []resource.Resource
	for _, c := range f.w.resources {
		if c.OrganizationID == q.OrganizationID {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b resource.Resource) int { return int(b.ID - a.ID) })
	return page(out, q.Limit, q.Offset), nil
}

type fakeFindings struct{ w *world }

func (f fakeFindings) Get(_ context.Context, _, id int64) (finding.Finding, error) {
	if x, ok := f.w.finds[id]; ok {
		return x, nil
	}
	return finding.Finding{}, finding.ErrNotFound
}

func (f fakeFindings) List(_ context.Context, _ int64, q finding.Filter) (httpx.Page[finding.Finding], error) {
	var out []finding.Finding
	for _, x := range f.w.finds {
		if x.OrganizationID == q.OrganizationID && (len(q.AssetIDs) == 0 || slices.ContainsFunc(x.AssetIDs, func(a int64) bool { return slices.Contains(q.AssetIDs, a) })) {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(a, b finding.Finding) int { return int(b.ID - a.ID) })
	return page(out, q.Limit, q.Offset), nil
}

type fakeSurveys struct{ w *world }

func (f fakeSurveys) Get(_ context.Context, id int64) (survey.Survey, error) {
	if s, ok := f.w.surveys[id]; ok {
		return s, nil
	}
	return survey.Survey{}, survey.NotFoundError{Msg: "survey not found"}
}

type fakeOrganizations struct{ w *world }

func (f fakeOrganizations) Get(_ context.Context, id int64) (organization.Organization, error) {
	if f.w.orgs[id] {
		return organization.Organization{ID: id}, nil
	}
	return organization.Organization{}, organization.ErrNotFound
}

// motiveRecorder 是进程内插件路由的替身：记下每个请求，按 answer 回答（缺省 200）。
type motiveRecorder struct {
	mu     sync.Mutex
	paths  []string
	reqs   []motiveRequest
	status int
}

// 插件路由处理前一律读完请求体：不带请求体的调用（读目标与任务）也要给它可读的 Body。
func TestCallMotiveWithoutABodyGivesTheHandlerOneToRead(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<10)); err != nil || len(body) != 0 {
			t.Errorf("body = %q, %v", body, err)
		}
		httpx.OK(w, motiveItems[motiveGoal]{Items: []motiveGoal{{Code: "G1"}}})
	})
	got, err := callMotive[motiveItems[motiveGoal]](context.Background(), func() http.Handler { return h }, http.MethodGet, 1, "goals", nil)
	if err != nil || len(got.Items) != 1 || got.Items[0].Code != "G1" {
		t.Fatalf("goals = %+v, %v", got, err)
	}
}

func (m *motiveRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req motiveRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	m.paths = append(m.paths, r.URL.Path)
	m.reqs = append(m.reqs, req)
	status := m.status
	m.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"code":%d,"data":{"applied":%d,"rejected":[],"signaled":0,"woke":false}}`, status, len(req.Items))
}

// committed 造一条已提交的流水（detail 走一遍 JSON，同从库里读出的形状）。
func committed(id, org int64, kind journal.Kind, entity int64, op journal.Op, actor journal.Actor, detail map[string]any) journal.Committed {
	raw, _ := json.Marshal(detail)
	var d map[string]any
	_ = json.Unmarshal(raw, &d)
	if d == nil {
		d = map[string]any{}
	}
	return journal.Committed{ID: id, Entry: journal.Entry{OrganizationID: org, Kind: kind, EntityID: journal.ID(entity), Op: op, Actor: actor, Detail: d}}
}

func project(t *testing.T, w *world, org int64, batch MotiveBatch) ([]motiveRequest, error) {
	t.Helper()
	rec := &motiveRecorder{}
	err := NewMotiveSync(w.readers(), func() http.Handler { return rec }).Sync(context.Background(), org, batch)
	for _, p := range rec.paths {
		if want := fmt.Sprintf("/plugins/motive/workspaces/%d/ocellus-batch", org); p != want {
			t.Fatalf("posted to %s, want %s", p, want)
		}
	}
	return rec.reqs, err
}

// ops 把一个请求的投影条目写成 "<op> <节点>[ -> <into>]"。
func ops(req motiveRequest) []string {
	var out []string
	for _, it := range req.Items {
		s := it.Op + " " + it.NodeID
		if it.Into != "" {
			s += " -> " + it.Into
		}
		out = append(out, s)
	}
	return out
}

func item(req motiveRequest, node string) motiveItem {
	for _, it := range req.Items {
		if it.NodeID == node && it.Op != "merge" {
			return it
		}
	}
	return motiveItem{}
}

func links(it motiveItem) []string {
	var out []string
	for _, l := range it.Links {
		out = append(out, l.Source+" -"+l.Kind+"-> "+l.Target)
	}
	return out
}

func ptr(v int64) *int64 { return &v }

var session = journal.Session(88, 3, "task:t4:2")

func TestProjectResourceLifecycle(t *testing.T) {
	w := newWorld(1)
	w.host(5, "10.0.0.5", 1)
	w.resources[9] = resource.Resource{ID: 9, OrganizationID: 1, Kind: "ssh", Status: "valid"}
	w.resources[12] = resource.Resource{ID: 12, OrganizationID: 1, Kind: "ssh", Title: "root", Address: "10.0.0.5:22", Username: "root",
		HasSecret: true, Status: "valid", Source: "probe", SourceMethod: "file", HostID: ptr(5), SourceHostID: ptr(5),
		SourceResourceID: ptr(9), Remark: "not projected", Extra: map[string]any{"passphrase": "never"}}
	created := committed(5521, 1, journal.KindResource, 12, journal.OpCreated, session, map[string]any{"refs": map[string]any{"basis": []string{"l3"}}})
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{created}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || !reflect.DeepEqual(ops(reqs[0]), []string{"upsert ocellus:resource:12"}) {
		t.Fatalf("requests = %+v, want one resource upsert", reqs)
	}
	it := item(reqs[0], "ocellus:resource:12")
	wantPayload := map[string]any{"ocellus_id": float64(12), "kind": "ssh", "title": "root", "address": "10.0.0.5:22", "username": "root",
		"has_secret": true, "source": "probe", "source_method": "file"}
	if !reflect.DeepEqual(it.Payload, wantPayload) || it.Status != "valid" || it.Summary != "root" || it.NodeType != "resource" {
		t.Fatalf("resource stub = %+v, want the secret-free payload", it)
	}
	if got := links(it); !reflect.DeepEqual(got, []string{"ocellus:host:5 -asset_ref-> ocellus:resource:12", "ocellus:resource:12 -basis-> ocellus:resource:9"}) {
		t.Fatalf("resource links = %v", got)
	}
	if it.Origin == nil || it.Origin.Actor != toMotiveActor(session) || !reflect.DeepEqual(it.Origin.Refs, map[string]any{"basis": []any{"l3"}}) {
		t.Fatalf("resource origin = %+v, want the session and its references", it.Origin)
	}
	wantSignal := []motiveSignal{{Key: "ocellus:journal:5521", Kind: "resource.created", NodeID: "ocellus:resource:12", Actor: toMotiveActor(session)}}
	if !reflect.DeepEqual(reqs[0].Signals, wantSignal) {
		t.Fatalf("signals = %+v, want %+v", reqs[0].Signals, wantSignal)
	}
	raw, _ := json.Marshal(reqs)
	if strings.Contains(string(raw), "never") || strings.Contains(string(raw), "not projected") {
		t.Fatalf("the request carries unprojected or secret fields: %s", raw)
	}

	// 状态变了：upsert + resource.changed；只改了标题：upsert，不发信号。
	status := committed(5522, 1, journal.KindResource, 12, journal.OpUpdated, journal.User("admin"),
		map[string]any{"fields": []string{"status", "secret"}, "status": map[string]any{"from": "valid", "to": "invalid"}})
	title := committed(5523, 1, journal.KindResource, 12, journal.OpUpdated, journal.User("admin"), map[string]any{"fields": []string{"title"}})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{status, title}})
	if len(reqs[0].Signals) != 1 || reqs[0].Signals[0].Kind != "resource.changed" || reqs[0].Signals[0].Content != "Status valid -> invalid; Secret rotated" ||
		reqs[0].Signals[0].Key != "ocellus:journal:5522" || item(reqs[0], "ocellus:resource:12").Origin != nil {
		t.Fatalf("update request = %+v, want one changed signal for the usable fields and no origin", reqs[0])
	}

	// 删了：delete + resource.changed（不带节点，内容带删除前的名字）。
	delete(w.resources, 12)
	deleted := committed(5524, 1, journal.KindResource, 12, journal.OpDeleted, journal.User("admin"), map[string]any{"label": "root"})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{created, deleted}})
	want := []motiveSignal{{Key: "ocellus:journal:5524", Kind: "resource.changed", Actor: toMotiveActor(journal.User("admin")), Content: `Deleted resource "root"`}}
	if !reflect.DeepEqual(ops(reqs[0]), []string{"delete ocellus:resource:12"}) || !reflect.DeepEqual(reqs[0].Signals, want) {
		t.Fatalf("delete request = %+v, want the delete and only the deletion signal (the created one is stale)", reqs[0])
	}

	// 属于别的组织的行（或被改到别的组织）：当作不可见，删桩。
	w.resources[13] = resource.Resource{ID: 13, OrganizationID: 2, Kind: "ssh", Status: "valid"}
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{committed(5525, 1, journal.KindResource, 13, journal.OpUpdated, session, nil)}})
	if !reflect.DeepEqual(ops(reqs[0]), []string{"delete ocellus:resource:13"}) {
		t.Fatalf("foreign resource request = %+v, want a delete", reqs[0])
	}
}

func TestProjectFindingLifecycle(t *testing.T) {
	w := newWorld(1, 2)
	w.host(5, "10.0.0.5", 1)
	w.host(6, "10.0.0.6", 2)
	w.asset(40, 5, 22)
	w.asset(41, 6, 22) // 主机不是组织 1 的成员
	w.finds[7] = finding.Finding{ID: 7, OrganizationID: 1, Title: "SQLi", Severity: "high", Category: "sqli", Summary: "s", BodyMD: "body",
		AssetIDs: []int64{40, 41}, HostIDs: []int64{5}, Status: "draft"}
	created := committed(10, 1, journal.KindFinding, 7, journal.OpCreated, session, map[string]any{"refs": map[string]any{"concludes": []string{"h2"}}})
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{created}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:asset:40", "upsert ocellus:finding:7", "delete ocellus:asset:41"}) {
		t.Fatalf("finding items = %v, want the visible asset upserted and the invisible one deleted", got)
	}
	f := item(reqs[0], "ocellus:finding:7")
	if f.Payload["team_id"] != float64(3) && f.Payload["team_id"] != int64(3) || f.Payload["body_md"] != nil || f.Status != "draft" {
		t.Fatalf("finding stub = %+v, want the origin's team and no body", f)
	}
	if got := links(f); !reflect.DeepEqual(got, []string{"ocellus:asset:40 -asset_ref-> ocellus:finding:7", "ocellus:asset:41 -asset_ref-> ocellus:finding:7",
		"ocellus:host:5 -asset_ref-> ocellus:finding:7"}) {
		t.Fatalf("finding links = %v, want the affected assets and hosts", got)
	}
	if a := item(reqs[0], "ocellus:asset:40"); !reflect.DeepEqual(links(a), []string{"ocellus:host:5 -has_asset-> ocellus:asset:40"}) || a.Summary != "10.0.0.5:22 ssh" {
		t.Fatalf("asset stub = %+v", a)
	}
	if len(reqs[0].Signals) != 1 || reqs[0].Signals[0].Kind != "finding.created" {
		t.Fatalf("signals = %+v, want finding.created", reqs[0].Signals)
	}

	w.finds[7] = finding.Finding{ID: 7, OrganizationID: 1, Title: "SQLi", Status: "false_positive"}
	refuted := committed(11, 1, journal.KindFinding, 7, journal.OpStatusChanged, session, map[string]any{"from": "draft", "to": "false_positive", "remark": "WAF"})
	confirmed := committed(12, 1, journal.KindFinding, 7, journal.OpStatusChanged, session, map[string]any{"from": "draft", "to": "confirmed"})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{refuted, confirmed}})
	if len(reqs[0].Signals) != 1 || reqs[0].Signals[0].Kind != "finding.refuted" || reqs[0].Signals[0].Content != "WAF" ||
		item(reqs[0], "ocellus:finding:7").Payload["team_id"] != nil {
		t.Fatalf("status request = %+v, want one refuted signal and no team without origin", reqs[0])
	}

	delete(w.finds, 7)
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{committed(13, 1, journal.KindFinding, 7, journal.OpDeleted, journal.User("admin"), map[string]any{"status": "draft"})}})
	if !reflect.DeepEqual(ops(reqs[0]), []string{"delete ocellus:finding:7"}) || len(reqs[0].Signals) != 0 {
		t.Fatalf("delete request = %+v, want the delete without a refuted signal", reqs[0])
	}
}

func TestProjectHostsAssetsMergesAndSurveys(t *testing.T) {
	w := newWorld(1)
	w.host(4, "example.test", 1)
	w.host(5, "10.0.0.5", 1)
	w.members[1][5] = []int64{4}
	w.asset(40, 5, 22)
	w.asset(41, 5, 80)
	joined := committed(1, 1, journal.KindHost, 5, journal.OpJoined, session, nil)
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{joined}})
	if err != nil {
		t.Fatal(err)
	}
	h := item(reqs[0], "ocellus:host:5")
	if h.Op != "upsert" || h.Origin == nil || h.Status != "" || h.Payload["source"] != "derived" || h.Payload["asset_count"] != float64(2) ||
		!reflect.DeepEqual(links(h), []string{"ocellus:host:4 -resolves-> ocellus:host:5"}) {
		t.Fatalf("joined host = %+v, want the derived host with its origin, assets and resolves link and no status", h)
	}
	if assets, _ := h.Payload["assets"].([]any); len(assets) != 2 {
		t.Fatalf("host assets = %v, want both", h.Payload["assets"])
	}

	// 资产改了（全局条目）：主机 upsert，资产 refresh；资产删了：资产 delete。
	updated := committed(2, 0, journal.KindAsset, 40, journal.OpUpdated, journal.Node(3), map[string]any{"host_id": 5, "fields": []string{"protocol"}})
	delete(w.assets, 41)
	removed := committed(3, 0, journal.KindAsset, 41, journal.OpDeleted, journal.User("admin"), map[string]any{"host_id": 5})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{updated, removed}})
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:host:5", "refresh ocellus:asset:40", "delete ocellus:asset:41"}) {
		t.Fatalf("asset items = %v", got)
	}

	// 主机离开组织：delete。
	delete(w.members[1], 5)
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{committed(4, 1, journal.KindHost, 5, journal.OpLeft, journal.User("admin"), nil)}})
	if !reflect.DeepEqual(ops(reqs[0]), []string{"delete ocellus:host:5", "delete ocellus:asset:40"}) {
		t.Fatalf("left items = %v", ops(reqs[0]))
	}

	// 归并（主机 6 并进 5，资产 60 并进 40）：merge 在前，然后留下的主机 upsert，资产 refresh。
	w.members[1][5] = nil
	merged := committed(5, 0, journal.KindHost, 6, journal.OpMerged, journal.User("admin"), map[string]any{"into": 5, "assets": [][]int64{{60, 40}}})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{merged}})
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"merge ocellus:host:6 -> ocellus:host:5", "merge ocellus:asset:60 -> ocellus:asset:40",
		"upsert ocellus:host:5", "refresh ocellus:asset:40"}) {
		t.Fatalf("merge items = %v", got)
	}

	// 测绘结束：主机 upsert + host.surveyed（内容是作业的结语）；取消的不发；主机已不是成员的不发。
	w.surveys[30] = survey.Survey{ID: 30, OrganizationID: 1, HostID: 5, Host: "10.0.0.5", Status: survey.StatusSucceeded, Summary: survey.Summary{Assets: 1}}
	finished := committed(6, 1, journal.KindSurvey, 30, journal.OpFinished, session, map[string]any{"status": "succeeded"})
	cancelled := committed(7, 1, journal.KindSurvey, 30, journal.OpFinished, session, map[string]any{"status": "failed", "cancelled": true})
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{finished, cancelled}})
	want := []motiveSignal{{Key: "ocellus:journal:6", Kind: "host.surveyed", NodeID: "ocellus:host:5", Actor: toMotiveActor(session), Content: w.surveys[30].Text()}}
	if !reflect.DeepEqual(ops(reqs[0]), []string{"upsert ocellus:host:5"}) || !reflect.DeepEqual(reqs[0].Signals, want) {
		t.Fatalf("survey request = %+v, want the host upsert and one host.surveyed", reqs[0])
	}
	delete(w.members[1], 5)
	reqs, _ = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{finished}})
	if len(reqs[0].Signals) != 0 {
		t.Fatalf("survey of a host that left signaled %+v", reqs[0].Signals)
	}
}

// 主机离开组织时它上面的资产桩一并删去（资产的可见性就是主机的成员关系，与重同步的 keep 一致），不只是散资产；重新加入时本组织漏洞
// 引用的资产桩回来（重同步同样会建它们），别的资产不建。
func TestProjectHostVisibilityCarriesItsAssets(t *testing.T) {
	w := newWorld(1)
	w.host(5, "10.0.0.5")
	w.asset(40, 5, 22)
	w.asset(41, 5, 80)
	w.finds[7] = finding.Finding{ID: 7, OrganizationID: 1, Title: "x", AssetIDs: []int64{40}, Status: "confirmed"}
	left := committed(1, 1, journal.KindHost, 5, journal.OpLeft, journal.User("admin"), nil)
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{left}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"delete ocellus:host:5", "delete ocellus:asset:40", "delete ocellus:asset:41"}) {
		t.Fatalf("left items = %v, want the host and every asset on it deleted", got)
	}
	w.members[1][5] = nil
	joined := committed(2, 1, journal.KindHost, 5, journal.OpJoined, journal.User("admin"), nil)
	if reqs, err = project(t, w, 1, MotiveBatch{Entries: []journal.Committed{joined}}); err != nil {
		t.Fatal(err)
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:host:5", "upsert ocellus:asset:40"}) {
		t.Fatalf("joined items = %v, want the host and the asset a finding of the organization references", got)
	}
}

// 测绘的一次回报（survey.reported）是测绘主机上的 survey.batch，探针的结局（probe.finished）是待测资源上的 probe.finished：信号带着
// 条目 detail 换成的回报内容（主机编号换成节点，略去的条数在 omitted）；探针回填写的资源只投影；取消的探针不发。
func TestProjectSurveyBatchesAndProbeOutcomes(t *testing.T) {
	w := newWorld(1)
	w.host(5, "10.0.0.5", 1)
	w.host(6, "10.0.0.6", 1)
	w.resources[12] = resource.Resource{ID: 12, OrganizationID: 1, Kind: "ssh", Status: "valid"}
	w.resources[13] = resource.Resource{ID: 13, OrganizationID: 1, Kind: "postgresql", Status: "unknown"}
	reported := committed(10, 1, journal.KindSurvey, 30, journal.OpReported, session, map[string]any{
		"host_id": 5, "task_id": 7, "surveys": []int64{30}, "observations": 2, "derived": 1,
		"assets":         []map[string]any{{"asset_id": 40, "kind": "endpoint", "label": "10.0.0.5:22", "protocol": "ssh", "created": true}},
		"assets_omitted": map[string]any{"updated": 3},
		"hosts":          []map[string]any{{"host_id": 6, "host": "10.0.0.6", "method": "dns", "survey_id": 31}},
		"progress":       map[string]any{"done": 1},
	})
	finished := committed(11, 1, journal.KindProbe, 41, journal.OpFinished, session, map[string]any{
		"status": "succeeded", "valid": true, "resource_id": 12, "summary": "SSH root@10.0.0.5", "resources": []int64{13},
		"known_resources": 2, "networks": []string{"local:host:5"},
	})
	probeActor := probe.BackfillActor(41)
	w.probes[41] = session
	extracted := committed(12, 1, journal.KindResource, 13, journal.OpCreated, probeActor, map[string]any{"source_resource_id": 12})
	outcome := committed(13, 1, journal.KindResource, 12, journal.OpUpdated, probeActor,
		map[string]any{"fields": []string{"status"}, "status": map[string]any{"from": "unknown", "to": "valid"}})
	failed := committed(14, 1, journal.KindProbe, 42, journal.OpFinished, journal.User("admin"), map[string]any{"status": "failed", "reason": "timeout", "resource_id": 12})
	cancelled := committed(15, 1, journal.KindProbe, 43, journal.OpFinished, journal.User("admin"), map[string]any{"status": "failed", "cancelled": true, "resource_id": 12})
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{reported, extracted, outcome, finished, failed, cancelled}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:host:5", "upsert ocellus:resource:13", "upsert ocellus:resource:12"}) {
		t.Fatalf("items = %v, want the surveyed host and both resources", got)
	}
	var kinds []string
	for _, sig := range reqs[0].Signals {
		kinds = append(kinds, sig.Kind+" "+sig.NodeID+" "+sig.Key)
	}
	if !reflect.DeepEqual(kinds, []string{"survey.batch ocellus:host:5 ocellus:journal:10", "probe.finished ocellus:resource:12 ocellus:journal:11",
		"probe.finished ocellus:resource:12 ocellus:journal:14"}) {
		t.Fatalf("signals = %v, want the batch and the two outcomes only", kinds)
	}
	jsonOf := func(v any) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	if got, want := jsonOf(reqs[0].Signals[0].Report), `{"assets":[{"created":true,"kind":"endpoint","label":"10.0.0.5:22","protocol":"ssh"}],"derived":1,`+
		`"hosts":[{"host":"10.0.0.6","method":"dns","node_id":"ocellus:host:6","survey_id":31}],"observations":2,"omitted":{"assets_merged":3},`+
		`"progress":{"done":1},"surveys":[30],"task_id":7}`; got != want {
		t.Fatalf("survey.batch report = %s, want %s", got, want)
	}
	if got, want := jsonOf(reqs[0].Signals[1].Report), `{"known_resources":2,`+
		`"networks":["local:host:5"],"outcome":"valid","probe_id":41,"resources":["ocellus:resource:13"],"status":"succeeded","summary":"SSH root@10.0.0.5"}`; got != want {
		t.Fatalf("probe.finished report = %s, want %s", got, want)
	}
	if got, want := jsonOf(reqs[0].Signals[2].Report), `{"error":"timeout","outcome":"failed","probe_id":42,"status":"failed"}`; got != want {
		t.Fatalf("failed probe report = %s, want %s", got, want)
	}
	// 探针回填抽出的资源归在发起这次探针的会话名下，不归 system。
	if o := item(reqs[0], "ocellus:resource:13").Origin; o == nil || o.Actor != toMotiveActor(session) {
		t.Fatalf("an extracted resource's origin = %+v, want the session that started the probe", o)
	}
}

// 只有派生作业的回报（depth 大于 0）只刷新测绘主机的桩，不给 planner 发批次；派生作业结束时的 host.surveyed 照常发。
func TestProjectDerivedSurveyReportsOnlyAtTheEnd(t *testing.T) {
	w := newWorld(1)
	w.host(6, "10.0.0.6", 1)
	w.surveys[31] = survey.Survey{ID: 31, OrganizationID: 1, HostID: 6, Host: "10.0.0.6", Depth: 1, Status: survey.StatusSucceeded}
	reported := committed(20, 1, journal.KindSurvey, 31, journal.OpReported, session, map[string]any{
		"host_id": 6, "task_id": 8, "surveys": []int64{31}, "depth": 1, "observations": 1,
		"assets": []map[string]any{{"asset_id": 41, "kind": "endpoint", "label": "10.0.0.6:443", "protocol": "https", "created": true}},
	})
	finished := committed(21, 1, journal.KindSurvey, 31, journal.OpFinished, session, map[string]any{"status": "succeeded"})
	reqs, err := project(t, w, 1, MotiveBatch{Entries: []journal.Committed{reported, finished}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:host:6"}) {
		t.Fatalf("items = %v, want the surveyed host", got)
	}
	var kinds []string
	for _, sig := range reqs[0].Signals {
		kinds = append(kinds, sig.Kind+" "+sig.NodeID+" "+sig.Key)
	}
	if !reflect.DeepEqual(kinds, []string{"host.surveyed ocellus:host:6 ocellus:journal:21"}) {
		t.Fatalf("signals = %v, want only the derived survey's end", kinds)
	}
}

// 重同步：组织此刻可见的全部桩，只按状态（不带 origin，同批普通行的创建条目除外），keep 是这几种桩应在的全集（含成员主机上的全部
// 资产）；同批的普通行照常出信号。
func TestProjectResyncRebuildsTheWholeOrganization(t *testing.T) {
	w := newWorld(1, 2)
	w.host(5, "10.0.0.5", 1)
	w.host(6, "10.0.0.6", 2)
	w.asset(40, 5, 22)
	w.asset(41, 5, 80)
	w.resources[12] = resource.Resource{ID: 12, OrganizationID: 1, Kind: "ssh", Status: "valid"}
	w.resources[13] = resource.Resource{ID: 13, OrganizationID: 2, Kind: "ssh", Status: "valid"}
	w.finds[7] = finding.Finding{ID: 7, OrganizationID: 1, Title: "x", AssetIDs: []int64{40}, Status: "confirmed"}
	normal := committed(91, 1, journal.KindFinding, 7, journal.OpCreated, journal.User("admin"), nil)
	reqs, err := project(t, w, 1, MotiveBatch{Resync: true, Entries: []journal.Committed{normal}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want one", len(reqs))
	}
	if got := ops(reqs[0]); !reflect.DeepEqual(got, []string{"upsert ocellus:host:5", "upsert ocellus:asset:40", "upsert ocellus:resource:12", "upsert ocellus:finding:7"}) {
		t.Fatalf("resync items = %v", got)
	}
	if o := item(reqs[0], "ocellus:resource:12").Origin; o != nil {
		t.Fatalf("resync resource origin = %+v, want none: a resync rebuilds from state only", o)
	}
	if o := item(reqs[0], "ocellus:finding:7").Origin; o == nil || o.Actor != toMotiveActor(journal.User("admin")) {
		t.Fatalf("finding origin = %+v, want the batch's own creation entry", o)
	}
	keep := reqs[0].Keep
	if keep == nil || !reflect.DeepEqual(keep.NodeIDs, []string{"ocellus:asset:40", "ocellus:asset:41", "ocellus:finding:7", "ocellus:host:5", "ocellus:resource:12"}) {
		t.Fatalf("keep = %+v", keep)
	}
	if len(reqs[0].Signals) != 1 || reqs[0].Signals[0].Key != "ocellus:journal:91" {
		t.Fatalf("signals = %+v, want the ordinary row's finding.created", reqs[0].Signals)
	}
}

// 至多 motiveChunk 条一块，信号与 keep 只在最后一块。
func TestProjectChunksAndPutsSignalsLast(t *testing.T) {
	w := newWorld(1)
	var entries []journal.Committed
	for i := int64(1); i <= motiveChunk+50; i++ {
		w.resources[i] = resource.Resource{ID: i, OrganizationID: 1, Kind: "ssh", Status: "valid"}
		entries = append(entries, committed(i, 1, journal.KindResource, i, journal.OpCreated, session, nil))
	}
	reqs, err := project(t, w, 1, MotiveBatch{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 2 || len(reqs[0].Items) != motiveChunk || len(reqs[0].Signals) != 0 || len(reqs[1].Items) != 50 || len(reqs[1].Signals) != motiveChunk+50 {
		t.Fatalf("chunks = %d/%d items, %d/%d signals", len(reqs[0].Items), len(reqs[1].Items), len(reqs[0].Signals), len(reqs[1].Signals))
	}
}

// 404 时组织在是 Motive 不在，组织不在是组织已删；组织已删时不投；别的失败是暂时的；没有插件路由按 Motive 不在。
func TestProjectOutcomes(t *testing.T) {
	w := newWorld(1)
	w.resources[12] = resource.Resource{ID: 12, OrganizationID: 1, Kind: "ssh", Status: "valid"}
	batch := MotiveBatch{Entries: []journal.Committed{committed(1, 1, journal.KindResource, 12, journal.OpCreated, session, nil)}}
	for _, tc := range []struct {
		name   string
		status int
		gone   bool
		want   error
		calls  int
	}{
		{"absent", http.StatusNotFound, false, ErrMotiveAbsent, 1},
		{"gone before", http.StatusOK, true, ErrOrganizationGone, 0},
		{"busy", http.StatusInternalServerError, false, nil, 1},
	} {
		w.orgs[1] = !tc.gone
		rec := &motiveRecorder{status: tc.status}
		err := NewMotiveSync(w.readers(), func() http.Handler { return rec }).Sync(context.Background(), 1, batch)
		switch {
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		case tc.want == nil && (err == nil || errors.Is(err, ErrMotiveAbsent) || errors.Is(err, ErrOrganizationGone)):
			t.Errorf("%s: err = %v, want a temporary failure", tc.name, err)
		}
		if len(rec.reqs) != tc.calls {
			t.Errorf("%s: %d requests, want %d", tc.name, len(rec.reqs), tc.calls)
		}
	}
	w.orgs[1] = true
	if err := NewMotiveSync(w.readers(), func() http.Handler { return nil }).Sync(context.Background(), 1, batch); !errors.Is(err, ErrMotiveAbsent) {
		t.Errorf("without a plugin route: err = %v, want ErrMotiveAbsent", err)
	}
	// 只有不出任何东西的行（取消的测绘）：不发请求。
	rec := &motiveRecorder{}
	cancelled := committed(2, 1, journal.KindSurvey, 30, journal.OpFinished, session, map[string]any{"cancelled": true})
	if err := NewMotiveSync(w.readers(), func() http.Handler { return rec }).Sync(context.Background(), 1, MotiveBatch{Entries: []journal.Committed{cancelled}}); err != nil || len(rec.reqs) != 0 {
		t.Errorf("empty batch: err = %v, %d requests, want none", err, len(rec.reqs))
	}
}
