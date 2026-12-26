package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/survey"
)

// MotiveReaders 定义 Motive 投影所需的各领域只读端口。
type MotiveReaders struct {
	Hosts         MotiveHosts
	Resources     MotiveResources
	Findings      MotiveFindings
	Surveys       MotiveSurveys
	Organizations MotiveOrganizations
	Probes        MotiveProbes
}

// MotiveHosts 读取主机（含组织成员关系，非成员时 Membership 为 nil）与资产。
type MotiveHosts interface {
	HostRow(ctx context.Context, hostID, organizationID int64) (asset.HostRow, error)
	HostAssets(ctx context.Context, hostID int64, limit int) ([]asset.Asset, int64, error)
	Asset(ctx context.Context, id int64) (asset.Asset, error)
	ListHosts(ctx context.Context, f asset.HostFilter) (httpx.Page[asset.HostRow], error)
}

type MotiveResources interface {
	Get(ctx context.Context, scope, id int64) (resource.Resource, error)
	List(ctx context.Context, scope int64, f resource.Filter) (httpx.Page[resource.Resource], error)
}

type MotiveFindings interface {
	Get(ctx context.Context, scope, id int64) (finding.Finding, error)
	List(ctx context.Context, scope int64, f finding.Filter) (httpx.Page[finding.Finding], error)
}

type MotiveSurveys interface {
	Get(ctx context.Context, id int64) (survey.Survey, error)
}

// MotiveProbes 解析探针回填署名对应的原始发起人。
type MotiveProbes interface {
	Originator(ctx context.Context, a journal.Actor) (journal.Actor, error)
}

type MotiveOrganizations interface {
	Get(ctx context.Context, id int64) (organization.Organization, error)
}

const (
	// motivePath 是 Motive 接收批次的路由后缀（POST /plugins/motive/workspaces/<org>/<motivePath>）。
	motivePath     = "ocellus-batch"
	motiveChunk    = 200
	listPage       = 200
	findingRefuted = "false_positive"
)

// NewMotiveSync 构造进程内 MotiveSync；plugins 返回 nil 时视为 Motive 不可用。
func NewMotiveSync(r MotiveReaders, plugins func() http.Handler) MotiveSync {
	return &motiveSync{r: r, plugins: plugins}
}

type motiveSync struct {
	r       MotiveReaders
	plugins func() http.Handler
}

type motiveRequest struct {
	Items   []motiveItem   `json:"items"`
	Signals []motiveSignal `json:"signals"`
	Keep    *motiveKeep    `json:"keep"`
}

// motiveItem 为单个投影操作（upsert、refresh、delete、merge）；Links 为该桩完整出边，Origin 仅在初次入组织时携带。
type motiveItem struct {
	Op        string         `json:"op"`
	NodeID    string         `json:"node_id"`
	Into      string         `json:"into,omitempty"`
	NodeType  string         `json:"node_type,omitempty"`
	Key       string         `json:"key,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Status    string         `json:"status,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
	DetailRef *DetailRef     `json:"detail_ref,omitempty"`
	Links     []motiveLink   `json:"links,omitempty"`
	Origin    *motiveOrigin  `json:"origin,omitempty"`
}

type motiveLink struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// motiveOrigin 携带记录首次入组织时的发起人与会话图引用（basis、concludes）。
type motiveOrigin struct {
	Actor motiveActor    `json:"actor"`
	Refs  map[string]any `json:"refs,omitempty"`
}

// motiveSignal 为发往 planner 的事实信号，Key 按 ocellus:journal:<id> 去重。
type motiveSignal struct {
	Key     string         `json:"key"`
	Kind    string         `json:"kind"`
	NodeID  string         `json:"node_id"`
	Actor   motiveActor    `json:"actor"`
	Content string         `json:"content"`
	Report  map[string]any `json:"report,omitempty"`
}

// motiveKeep 声明重同步后应保留的节点全集，其余同类型桩由 Motive 删除。
type motiveKeep struct {
	Types   []string `json:"types"`
	NodeIDs []string `json:"node_ids"`
}

type motiveAnswer struct {
	Applied  int `json:"applied"`
	Rejected []struct {
		Index  int    `json:"index"`
		NodeID string `json:"node_id"`
		Error  string `json:"error"`
	} `json:"rejected"`
	Signaled int  `json:"signaled"`
	Woke     bool `json:"woke"`
}

// Sync 按当前状态组装批次并分块投递；全部成功才确认，投影幂等且信号按键去重。
func (m *motiveSync) Sync(ctx context.Context, organizationID int64, batch MotiveBatch) error {
	if organizationID <= 0 {
		return ErrOrganizationGone
	}
	if gone, err := m.gone(ctx, organizationID); err != nil {
		return err
	} else if gone {
		return ErrOrganizationGone
	}
	p := &plan{
		r: m.r, org: organizationID,
		hosts: map[int64]*hostState{}, assets: map[int64]*asset.Asset{}, assetOp: map[int64]string{},
		resources: map[int64]*resource.Resource{}, findings: map[int64]*finding.Finding{},
		origins: map[string]*motiveOrigin{}, originators: map[int64]journal.Actor{}, sources: map[string][]int64{},
	}
	if batch.Resync {
		if err := p.resync(ctx); err != nil {
			return err
		}
	}
	for _, c := range batch.Entries {
		if err := p.entry(ctx, c); err != nil {
			return err
		}
	}
	reqs, err := p.build(ctx)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		ans, err := m.post(ctx, organizationID, req)
		if err != nil {
			return err
		}
		for _, r := range ans.Rejected {
			slog.Warn("motive rejected a projection item", "organization_id", organizationID, "node_id", r.NodeID,
				"journal_ids", p.sources[r.NodeID], "err", r.Error)
		}
	}
	return nil
}

func (m *motiveSync) Ping(ctx context.Context, organizationID int64) error {
	_, err := m.post(ctx, organizationID, motiveRequest{Items: []motiveItem{}, Signals: []motiveSignal{}})
	return err
}

func (m *motiveSync) gone(ctx context.Context, organizationID int64) (bool, error) {
	_, err := m.r.Organizations.Get(ctx, organizationID)
	if missing(err) {
		return true, nil
	}
	return false, err
}

// post 通过进程内插件路由投递批次：404 时按组织是否存在区分 ErrOrganizationGone 与 ErrMotiveAbsent。
func (m *motiveSync) post(ctx context.Context, organizationID int64, req motiveRequest) (motiveAnswer, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return motiveAnswer{}, err
	}
	answer, err := callMotive[motiveAnswer](ctx, m.plugins, http.MethodPost, organizationID, motivePath, bytes.NewReader(raw))
	if errors.Is(err, errMotiveNotFound) {
		gone, err := m.gone(ctx, organizationID)
		switch {
		case err != nil:
			return motiveAnswer{}, err
		case gone:
			return motiveAnswer{}, ErrOrganizationGone
		}
		return motiveAnswer{}, ErrMotiveAbsent
	}
	return answer, err
}

// errMotiveNotFound 为 Motive 路由回答 404：插件未运行，或组织已不存在。
var errMotiveNotFound = errors.New("motive answered 404")

// callMotive 在进程内调用组织的 Motive 路由并解出回答；插件处理器未就绪时返回 ErrMotiveAbsent。
func callMotive[T any](ctx context.Context, plugins func() http.Handler, method string, organizationID int64, path string, body io.Reader) (T, error) {
	var env struct {
		Data T `json:"data"`
	}
	var h http.Handler
	if plugins != nil {
		h = plugins()
	}
	if h == nil {
		return env.Data, ErrMotiveAbsent
	}
	r, err := http.NewRequestWithContext(ctx, method, "/plugins/motive/workspaces/"+strconv.FormatInt(organizationID, 10)+"/"+path, body)
	if err != nil {
		return env.Data, err
	}
	if r.Body == nil {
		r.Body = http.NoBody // 直接交给服务端处理器，服务端请求的 Body 恒非空
	}
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	switch rec.Code {
	case http.StatusOK:
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			return env.Data, fmt.Errorf("decode the motive answer: %w", err)
		}
		return env.Data, nil
	case http.StatusNotFound:
		return env.Data, errMotiveNotFound
	}
	text := strings.TrimSpace(rec.Body.String())
	if len(text) > 500 {
		text = strings.ToValidUTF8(text[:500], "")
	}
	return env.Data, fmt.Errorf("motive answered %d: %s", rec.Code, text)
}

func missing(err error) bool {
	if err == nil {
		return false
	}
	var status interface{ HTTPStatus() int }
	return errors.Is(err, resource.ErrNotFound) || errors.Is(err, finding.ErrNotFound) || errors.Is(err, organization.ErrNotFound) ||
		(errors.As(err, &status) && status.HTTPStatus() == http.StatusNotFound)
}

// plan 按状态式投影组装单组织批次：收集目标，合并与信号后读取当前真值，不可见目标转为 delete。
type plan struct {
	r   MotiveReaders
	org int64

	resyncing   bool
	merges      []motiveItem
	hostOrder   []int64
	joined      []int64
	hosts       map[int64]*hostState // nil 表示非本组织成员
	assetIDs    []int64
	assetOp     map[int64]string // upsert 或 refresh
	assets      map[int64]*asset.Asset
	resourceIDs []int64
	resources   map[int64]*resource.Resource
	findIDs     []int64
	findings    map[int64]*finding.Finding
	origins     map[string]*motiveOrigin
	originators map[int64]journal.Actor
	signals     []pendingSignal
	sources     map[string][]int64
}

type hostState struct {
	row    asset.HostRow
	assets []asset.Asset
	total  int64
	loaded bool
}

// pendingSignal 仅在 needs 节点可见（或 needs 为空）时发出。
type pendingSignal struct {
	signal  motiveSignal
	needs   string
	content func() string
}

func (p *plan) source(nodeID string, c journal.Committed) {
	if c.ID > 0 && !slices.Contains(p.sources[nodeID], c.ID) {
		p.sources[nodeID] = append(p.sources[nodeID], c.ID)
	}
}

func (p *plan) addHost(id int64) {
	if id > 0 && !slices.Contains(p.hostOrder, id) {
		p.hostOrder = append(p.hostOrder, id)
	}
}

// addAsset 登记资产目标，upsert 优先于 refresh。
func (p *plan) addAsset(id int64, op string) {
	if id <= 0 {
		return
	}
	if _, ok := p.assetOp[id]; !ok {
		p.assetIDs = append(p.assetIDs, id)
	}
	if op == "upsert" || p.assetOp[id] == "" {
		p.assetOp[id] = op
	}
}

func (p *plan) addResource(id int64) {
	if id > 0 && !slices.Contains(p.resourceIDs, id) {
		p.resourceIDs = append(p.resourceIDs, id)
	}
}

func (p *plan) addFinding(id int64) {
	if id > 0 && !slices.Contains(p.findIDs, id) {
		p.findIDs = append(p.findIDs, id)
	}
}

func (p *plan) signal(c journal.Committed, kind, nodeID, needs string, content func() string) *motiveSignal {
	p.signals = append(p.signals, pendingSignal{
		signal: motiveSignal{Key: "ocellus:journal:" + strconv.FormatInt(c.ID, 10), Kind: kind, NodeID: nodeID, Actor: toMotiveActor(c.Entry.Actor)},
		needs:  needs, content: content,
	})
	return &p.signals[len(p.signals)-1].signal
}

// origin 构造条目来源，将探针回填署名还原为原始发起人。
func (p *plan) origin(ctx context.Context, c journal.Committed) (*motiveOrigin, error) {
	actor := c.Entry.Actor
	if id, ok := probe.BackfillProbeID(actor); ok && p.r.Probes != nil {
		if cached, ok := p.originators[id]; ok {
			actor = cached
		} else {
			resolved, err := p.r.Probes.Originator(ctx, actor)
			if err != nil {
				return nil, err
			}
			p.originators[id] = resolved
			actor = resolved
		}
	}
	o := &motiveOrigin{Actor: toMotiveActor(actor)}
	if refs, ok := c.Entry.Detail["refs"].(map[string]any); ok && len(refs) > 0 {
		o.Refs = refs
	}
	return o, nil
}

func (p *plan) setOrigin(ctx context.Context, node string, c journal.Committed) error {
	o, err := p.origin(ctx, c)
	if err != nil {
		return err
	}
	p.origins[node] = o
	return nil
}

var usability = []struct{ field, text string }{
	{"status", ""}, {"secret", "Secret rotated"}, {"address", "Address changed"}, {"username", "Username changed"}, {"kind", "Kind changed"},
}

func resourceChange(d map[string]any) string {
	fields := stringList(d["fields"])
	var parts []string
	for _, u := range usability {
		if !slices.Contains(fields, u.field) {
			continue
		}
		if u.field == "status" {
			st, _ := d["status"].(map[string]any)
			from, to := fmt.Sprint(st["from"]), fmt.Sprint(st["to"])
			if st == nil {
				parts = append(parts, "Status changed")
			} else {
				parts = append(parts, "Status "+from+" -> "+to)
			}
			continue
		}
		parts = append(parts, u.text)
	}
	return strings.Join(parts, "; ")
}

func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func entityID(c journal.Committed) int64 {
	id, _ := strconv.ParseInt(c.Entry.EntityID, 10, 64)
	return id
}

// signalKind 返回流水对应的 planner 信号类型（见 @docs/internals/integration.md）；跳过探针回填资源，取消结局与派生测绘批次。
func signalKind(e journal.Entry) string {
	_, byProbe := probe.BackfillProbeID(e.Actor)
	cancelled, _ := e.Detail["cancelled"].(bool)
	switch {
	case e.Kind == journal.KindResource && e.Op == journal.OpCreated && !byProbe:
		return "resource.created"
	case e.Kind == journal.KindResource && e.Op == journal.OpDeleted,
		e.Kind == journal.KindResource && e.Op == journal.OpUpdated && !byProbe && resourceChange(e.Detail) != "":
		return "resource.changed"
	case e.Kind == journal.KindFinding && e.Op == journal.OpCreated:
		return "finding.created"
	case e.Kind == journal.KindFinding && e.Op == journal.OpStatusChanged && e.Detail["to"] == findingRefuted:
		return "finding.refuted"
	case e.Kind == journal.KindSurvey && e.Op == journal.OpReported && detailID(e.Detail, "host_id") > 0 && detailID(e.Detail, "depth") == 0:
		return "survey.batch"
	case e.Kind == journal.KindSurvey && e.Op == journal.OpFinished && !cancelled:
		return "host.surveyed"
	case e.Kind == journal.KindProbe && e.Op == journal.OpFinished && !cancelled && detailID(e.Detail, "resource_id") > 0:
		return "probe.finished"
	}
	return ""
}

func (p *plan) entry(ctx context.Context, c journal.Committed) error {
	e := c.Entry
	id := entityID(c)
	kind := signalKind(e)
	switch e.Kind {
	case journal.KindHost:
		if e.Op == journal.OpMerged {
			into := detailID(e.Detail, "into")
			if into <= 0 || id <= 0 {
				return nil
			}
			p.merges = append(p.merges, motiveItem{Op: "merge", NodeID: NodeID("host", id), Into: NodeID("host", into)})
			p.source(NodeID("host", into), c)
			for _, pair := range assetPairs(e.Detail["assets"]) {
				p.merges = append(p.merges, motiveItem{Op: "merge", NodeID: NodeID("asset", pair[0]), Into: NodeID("asset", pair[1])})
				p.addAsset(pair[1], "refresh")
			}
			p.addHost(into)
			return nil
		}
		p.addHost(id)
		p.source(NodeID("host", id), c)
		if e.Op == journal.OpJoined && e.OrganizationID == p.org {
			if err := p.setOrigin(ctx, NodeID("host", id), c); err != nil {
				return err
			}
			p.joined = append(p.joined, id)
		}
	case journal.KindAsset:
		p.addHost(detailID(e.Detail, "host_id"))
		p.addAsset(id, "refresh")
		p.source(NodeID("asset", id), c)
	case journal.KindResource:
		node := NodeID("resource", id)
		p.addResource(id)
		p.source(node, c)
		if e.Op == journal.OpCreated {
			if err := p.setOrigin(ctx, node, c); err != nil {
				return err
			}
		} else if e.Op == journal.OpUpdated {
			if refs, ok := e.Detail["refs"].(map[string]any); ok && len(refs) > 0 {
				if cur := p.origins[node]; cur != nil {
					if cur.Refs == nil {
						cur.Refs = map[string]any{}
					}
					if added := stringList(refs["basis"]); len(added) > 0 {
						merged := stringList(cur.Refs["basis"])
						for _, r := range added {
							if !slices.Contains(merged, r) {
								merged = append(merged, r)
							}
						}
						cur.Refs["basis"] = merged
					}
				} else {
					if err := p.setOrigin(ctx, node, c); err != nil {
						return err
					}
				}
			}
		}
		switch {
		case kind == "":
		case e.Op == journal.OpDeleted:
			label, _ := e.Detail["label"].(string)
			if strings.TrimSpace(label) == "" {
				label = node
			}
			p.signal(c, kind, "", "", func() string { return `Deleted resource "` + label + `"` })
		case e.Op == journal.OpUpdated:
			text := resourceChange(e.Detail)
			p.signal(c, kind, node, node, func() string { return text })
		default:
			p.signal(c, kind, node, node, nil)
		}
	case journal.KindFinding:
		node := NodeID("finding", id)
		p.addFinding(id)
		p.source(node, c)
		if e.Op == journal.OpCreated {
			if err := p.setOrigin(ctx, node, c); err != nil {
				return err
			}
		}
		switch kind {
		case "finding.refuted":
			remark, _ := e.Detail["remark"].(string)
			p.signal(c, kind, node, node, func() string { return remark })
		case "finding.created":
			p.signal(c, kind, node, node, nil)
		}
	case journal.KindSurvey:
		switch {
		case e.Op == journal.OpReported && detailID(e.Detail, "host_id") > 0:
			// 回报刷新主机桩；派生作业不发 survey.batch。
			host := detailID(e.Detail, "host_id")
			node := NodeID("host", host)
			p.addHost(host)
			p.source(node, c)
			if kind == "survey.batch" {
				p.signal(c, kind, node, node, nil).Report = surveyBatch(e.Detail)
			}
		case kind == "host.surveyed":
			s, err := p.r.Surveys.Get(ctx, id)
			if missing(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if s.OrganizationID != p.org || s.HostID <= 0 {
				return nil
			}
			node := NodeID("host", s.HostID)
			p.addHost(s.HostID)
			p.source(node, c)
			p.signal(c, kind, node, node, s.Text)
		}
	case journal.KindProbe:
		if kind == "" {
			return nil
		}
		resource := detailID(e.Detail, "resource_id")
		node := NodeID("resource", resource)
		p.addResource(resource)
		p.source(node, c)
		p.signal(c, kind, node, node, nil).Report = probeFinished(id, e.Detail)
	}
	return nil
}

func surveyBatch(d map[string]any) map[string]any {
	out := map[string]any{
		"task_id": d["task_id"], "surveys": d["surveys"], "observations": d["observations"], "derived": d["derived"],
		"assets": reportAssets(d["assets"]), "hosts": reportHosts(d["hosts"]),
	}
	if v, ok := d["progress"]; ok {
		out["progress"] = v
	}
	if o := reportOmitted(d); len(o) > 0 {
		out["omitted"] = o
	}
	return out
}

func probeFinished(probe int64, d map[string]any) map[string]any {
	status, _ := d["status"].(string)
	outcome := "failed"
	if status != "failed" {
		outcome = "invalid"
		if valid, _ := d["valid"].(bool); valid {
			outcome = "valid"
		}
	}
	out := map[string]any{"probe_id": probe, "status": status, "outcome": outcome}
	for _, k := range []struct{ from, to string }{{"summary", "summary"}, {"reason", "error"}, {"known_resources", "known_resources"}, {"networks", "networks"}} {
		if v, ok := d[k.from]; ok {
			out[k.to] = v
		}
	}
	if ids, ok := d["resources"].([]any); ok {
		nodes := make([]string, 0, len(ids))
		for _, v := range ids {
			if id, _ := v.(float64); id > 0 {
				nodes = append(nodes, NodeID("resource", int64(id)))
			}
		}
		out["resources"] = nodes
	}
	if v, ok := d["assets"]; ok {
		out["assets"] = reportAssets(v)
	}
	if v, ok := d["hosts"]; ok {
		out["hosts"] = reportHosts(v)
	}
	if o := reportOmitted(d); len(o) > 0 {
		out["omitted"] = o
	}
	return out
}

func reportAssets(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		a, _ := x.(map[string]any)
		item := map[string]any{"label": a["label"], "protocol": a["protocol"], "created": a["created"]}
		if kind, ok := a["kind"]; ok {
			item["kind"] = kind
		}
		out = append(out, item)
	}
	return out
}

func reportHosts(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		h, _ := x.(map[string]any)
		item := map[string]any{"node_id": NodeID("host", detailID(h, "host_id")), "host": h["host"]}
		for _, k := range []string{"method", "survey_id"} {
			if v, ok := h[k]; ok {
				item[k] = v
			}
		}
		out = append(out, item)
	}
	return out
}

func reportOmitted(d map[string]any) map[string]int64 {
	out := map[string]int64{}
	if a, ok := d["assets_omitted"].(map[string]any); ok {
		if n := detailID(a, "created"); n > 0 {
			out["assets_new"] = n
		}
		if n := detailID(a, "updated"); n > 0 {
			out["assets_merged"] = n
		}
	}
	for _, k := range []string{"hosts", "resources", "networks"} {
		if n := detailID(d, k+"_omitted"); n > 0 {
			out[k] = n
		}
	}
	return out
}

func assetPairs(v any) [][2]int64 {
	list, _ := v.([]any)
	var out [][2]int64
	for _, x := range list {
		pair, _ := x.([]any)
		if len(pair) != 2 {
			continue
		}
		from, _ := pair[0].(float64)
		to, _ := pair[1].(float64)
		if from > 0 && to > 0 {
			out = append(out, [2]int64{int64(from), int64(to)})
		}
	}
	return out
}

// resync 加载组织当前全部主机，资源与漏洞为投影目标，不携带 origin 以保留既有桩归因。
func (p *plan) resync(ctx context.Context) error {
	p.resyncing = true
	hosts, err := everyPage(func(limit, offset int) (httpx.Page[asset.HostRow], error) {
		return p.r.Hosts.ListHosts(ctx, asset.HostFilter{OrganizationID: p.org, Limit: limit, Offset: offset})
	})
	if err != nil {
		return err
	}
	for _, row := range hosts {
		if row.Membership == nil {
			continue
		}
		p.hosts[row.ID] = &hostState{row: row}
		p.addHost(row.ID)
	}
	resources, err := everyPage(func(limit, offset int) (httpx.Page[resource.Resource], error) {
		return p.r.Resources.List(ctx, p.org, resource.Filter{OrganizationID: p.org, Limit: limit, Offset: offset})
	})
	if err != nil {
		return err
	}
	for _, c := range resources {
		p.resources[c.ID] = &c
		p.addResource(c.ID)
	}
	finds, err := everyPage(func(limit, offset int) (httpx.Page[finding.Finding], error) {
		return p.r.Findings.List(ctx, p.org, finding.Filter{OrganizationID: p.org, Limit: limit, Offset: offset})
	})
	if err != nil {
		return err
	}
	for _, f := range finds {
		p.findings[f.ID] = &f
		p.addFinding(f.ID)
	}
	return nil
}

// everyPage 读取全部分页；翻页期间 Total 变化时从头重试，至多 3 次。
func everyPage[T any](list func(limit, offset int) (httpx.Page[T], error)) ([]T, error) {
	for attempt := 1; ; attempt++ {
		var out []T
		total, stable := -1, true
		for offset := 0; ; offset += listPage {
			page, err := list(listPage, offset)
			if err != nil {
				return nil, err
			}
			if total < 0 {
				total = page.Total
			} else if page.Total != total {
				stable = false
			}
			out = append(out, page.Items...)
			if len(page.Items) < listPage {
				break
			}
		}
		if stable || attempt == 3 {
			return out, nil
		}
	}
}

func (p *plan) host(ctx context.Context, id int64) (*hostState, error) {
	if h, ok := p.hosts[id]; ok {
		return h, nil
	}
	row, err := p.r.Hosts.HostRow(ctx, id, p.org)
	if missing(err) {
		p.hosts[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Membership == nil {
		p.hosts[id] = nil
		return nil, nil
	}
	h := &hostState{row: row}
	p.hosts[id] = h
	return h, nil
}

func (p *plan) asset(ctx context.Context, id int64) (*asset.Asset, error) {
	if a, ok := p.assets[id]; ok {
		return a, nil
	}
	a, err := p.r.Hosts.Asset(ctx, id)
	if missing(err) {
		p.assets[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h, err := p.host(ctx, a.HostID)
	if err != nil {
		return nil, err
	}
	if h == nil {
		p.assets[id] = nil
		return nil, nil
	}
	p.assets[id] = &a
	return &a, nil
}

func (p *plan) resource(ctx context.Context, id int64) (*resource.Resource, error) {
	if c, ok := p.resources[id]; ok {
		return c, nil
	}
	c, err := p.r.Resources.Get(ctx, p.org, id)
	if missing(err) || (err == nil && c.OrganizationID != p.org) {
		p.resources[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.resources[id] = &c
	return &c, nil
}

func (p *plan) finding(ctx context.Context, id int64) (*finding.Finding, error) {
	if f, ok := p.findings[id]; ok {
		return f, nil
	}
	f, err := p.r.Findings.Get(ctx, p.org, id)
	if missing(err) || (err == nil && f.OrganizationID != p.org) {
		p.findings[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.findings[id] = &f
	return &f, nil
}

// rejoined 为本批加入组织的主机补回被本组织漏洞引用的资产 upsert。
func (p *plan) rejoined(ctx context.Context) error {
	if p.resyncing {
		return nil
	}
	var ids []int64
	for _, id := range p.joined {
		if h := p.hosts[id]; h != nil {
			for _, a := range h.assets {
				ids = append(ids, a.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	finds, err := everyPage(func(limit, offset int) (httpx.Page[finding.Finding], error) {
		return p.r.Findings.List(ctx, p.org, finding.Filter{OrganizationID: p.org, AssetIDs: ids, Limit: limit, Offset: offset})
	})
	if err != nil {
		return err
	}
	for _, f := range finds {
		for _, a := range f.AssetIDs {
			if slices.Contains(ids, a) {
				p.addAsset(a, "upsert")
			}
		}
	}
	return nil
}

// build 读取当前状态并按 merge，upsert/refresh，delete 分块组装请求，信号与 keep 置于末块。
func (p *plan) build(ctx context.Context) ([]motiveRequest, error) {
	var upserts, deletes []motiveItem
	visible, deleted := map[string]bool{}, map[string]bool{}
	del := func(node string) {
		if !deleted[node] {
			deleted[node] = true
			deletes = append(deletes, motiveItem{Op: "delete", NodeID: node})
		}
	}

	// 先读资源与漏洞，将漏洞引用的资产加入 upsert。
	var resourceItems, findItems []motiveItem
	for _, id := range p.resourceIDs {
		c, err := p.resource(ctx, id)
		if err != nil {
			return nil, err
		}
		node := NodeID("resource", id)
		if c == nil {
			del(node)
			continue
		}
		visible[node] = true
		resourceItems = append(resourceItems, resourceItem(*c, p.origins[node]))
	}
	for _, id := range p.findIDs {
		f, err := p.finding(ctx, id)
		if err != nil {
			return nil, err
		}
		node := NodeID("finding", id)
		if f == nil {
			del(node)
			continue
		}
		visible[node] = true
		findItems = append(findItems, findingItem(*f, p.origins[node]))
		for _, a := range f.AssetIDs {
			p.addAsset(a, "upsert")
		}
	}
	for _, id := range p.hostOrder {
		h, err := p.host(ctx, id)
		if err != nil {
			return nil, err
		}
		node := NodeID("host", id)
		if h == nil {
			// 主机不可见时一并删除其全部资产桩。
			del(node)
			assets, _, err := p.r.Hosts.HostAssets(ctx, id, 0)
			if err != nil {
				return nil, err
			}
			for _, a := range assets {
				del(NodeID("asset", a.ID))
			}
			continue
		}
		if !h.loaded {
			if h.assets, h.total, err = p.r.Hosts.HostAssets(ctx, id, 0); err != nil {
				return nil, err
			}
			h.loaded = true
		}
		visible[node] = true
		upserts = append(upserts, hostItem(h, p.origins[node]))
	}
	if err := p.rejoined(ctx); err != nil {
		return nil, err
	}
	for _, id := range p.assetIDs {
		a, err := p.asset(ctx, id)
		if err != nil {
			return nil, err
		}
		node := NodeID("asset", id)
		if a == nil {
			del(node)
			continue
		}
		visible[node] = true
		upserts = append(upserts, assetItem(*a, p.assetOp[id]))
	}
	upserts = append(append(upserts, resourceItems...), findItems...)

	var signals []motiveSignal
	for _, s := range p.signals {
		if s.needs != "" && !visible[s.needs] {
			continue
		}
		sig := s.signal
		if s.content != nil {
			sig.Content = s.content()
		}
		signals = append(signals, sig)
	}
	var keep *motiveKeep
	if p.resyncing {
		keep = &motiveKeep{Types: []string{"host", "asset", "resource", "finding"}, NodeIDs: []string{}}
		for node := range visible {
			keep.NodeIDs = append(keep.NodeIDs, node)
		}
		for _, h := range p.hosts {
			if h == nil {
				continue
			}
			for _, a := range h.assets {
				if node := NodeID("asset", a.ID); !visible[node] {
					keep.NodeIDs = append(keep.NodeIDs, node)
				}
			}
		}
		slices.Sort(keep.NodeIDs)
		keep.NodeIDs = slices.Compact(keep.NodeIDs)
	}

	items := append(append(slices.Clone(p.merges), upserts...), deletes...)
	if len(items) == 0 && len(signals) == 0 && keep == nil {
		return nil, nil
	}
	var reqs []motiveRequest
	for len(items) > motiveChunk {
		reqs = append(reqs, motiveRequest{Items: items[:motiveChunk], Signals: []motiveSignal{}})
		items = items[motiveChunk:]
	}
	if signals == nil {
		signals = []motiveSignal{}
	}
	if items == nil {
		items = []motiveItem{}
	}
	return append(reqs, motiveRequest{Items: items, Signals: signals, Keep: keep}), nil
}

func NodeID(kind string, id int64) string { return "ocellus:" + kind + ":" + strconv.FormatInt(id, 10) }

type DetailRef struct {
	Source string `json:"source"`
	Type   string `json:"type"`
	ID     int64  `json:"id,omitempty"`
	Tool   string `json:"tool"`
}

func hostStub(row asset.HostRow, items []asset.Asset, total int64) (map[string]any, []string) {
	assets := make([]map[string]any, len(items))
	for i, a := range items {
		assets[i] = map[string]any{
			"id": a.ID, "kind": a.Kind, "label": a.Ref().Label, "port": a.Port, "transport": a.Transport,
			"protocol": a.Protocol, "title": a.HTTPTitle,
		}
	}
	payload := map[string]any{
		"host":        row.Key,
		"kind":        row.Kind,
		"source":      "",
		"sources":     []string{},
		"cdn":         nil,
		"cdn_kind":    nil,
		"asset_count": total,
		"assets":      assets,
	}
	if row.CDN != "" {
		payload["cdn"], payload["cdn_kind"] = row.CDN, row.CDNKind
	}
	var from []string
	if row.Membership != nil {
		payload["source"], payload["sources"] = row.Membership.Source, row.Membership.Sources
		for _, id := range row.Membership.SourceIDs {
			from = append(from, NodeID("host", id))
		}
	}
	return payload, from
}

func stub(op, kind string, id int64, summary, status, tool string, payload map[string]any) motiveItem {
	node := NodeID(kind, id)
	return motiveItem{
		Op: op, NodeID: node, NodeType: kind, Key: node, Summary: summary, Status: status, Payload: payload,
		DetailRef: &DetailRef{Source: "ocellus", Type: kind, ID: id, Tool: tool},
	}
}

func hostItem(h *hostState, o *motiveOrigin) motiveItem {
	payload, from := hostStub(h.row, h.assets, h.total)
	it := stub("upsert", "host", h.row.ID, h.row.Key, "", "ocellus__host_get", payload)
	for _, src := range from {
		it.Links = append(it.Links, motiveLink{Kind: "resolves", Source: src, Target: it.NodeID})
	}
	it.Origin = o
	return it
}

// assetItem 构造资产桩；资产仅在被引用时 upsert，其余改动只 refresh。
func assetItem(a asset.Asset, op string) motiveItem {
	it := stub(op, "asset", a.ID, strings.TrimSpace(a.Ref().Label+" "+a.Protocol), "active", "ocellus__asset_get", map[string]any{
		"asset_id": a.ID, "kind": a.Kind, "host": a.Host, "port": a.Port, "transport": a.Transport, "protocol": a.Protocol, "title": a.HTTPTitle,
	})
	it.Links = []motiveLink{{Kind: "has_asset", Source: NodeID("host", a.HostID), Target: it.NodeID}}
	return it
}

func resourceItem(c resource.Resource, o *motiveOrigin) motiveItem {
	it := stub("upsert", "resource", c.ID, c.DisplayLabel(), c.Status, "ocellus__resource_get", map[string]any{
		"ocellus_id": c.ID, "kind": c.Kind, "title": c.Title, "address": c.Address, "username": c.Username, "has_secret": c.HasSecret,
		"source": c.Source, "source_method": c.SourceMethod,
	})
	var hosts []int64
	for _, h := range []*int64{c.HostID, c.SourceHostID} {
		if h != nil && *h > 0 && !slices.Contains(hosts, *h) {
			hosts = append(hosts, *h)
			it.Links = append(it.Links, motiveLink{Kind: "asset_ref", Source: NodeID("host", *h), Target: it.NodeID})
		}
	}
	if c.SourceResourceID != nil && *c.SourceResourceID > 0 && *c.SourceResourceID != c.ID {
		it.Links = append(it.Links, motiveLink{Kind: "basis", Source: it.NodeID, Target: NodeID("resource", *c.SourceResourceID)})
	}
	it.Origin = o
	return it
}

// findingItem 构造漏洞桩；team_id 仅随 origin 携带。
func findingItem(f finding.Finding, o *motiveOrigin) motiveItem {
	payload := map[string]any{
		"ocellus_id": f.ID, "title": f.Title, "severity": f.Severity, "category": f.Category, "summary": f.Summary,
		"derivation_reason": f.DerivationReason, "expkit_rule_id": f.ExpkitRuleID,
	}
	if o != nil && o.Actor.TeamID > 0 {
		payload["team_id"] = o.Actor.TeamID
	}
	it := stub("upsert", "finding", f.ID, f.Title, f.Status, "ocellus__finding_get", payload)
	for _, a := range f.AssetIDs {
		it.Links = append(it.Links, motiveLink{Kind: "asset_ref", Source: NodeID("asset", a), Target: it.NodeID})
	}
	for _, h := range f.HostIDs {
		it.Links = append(it.Links, motiveLink{Kind: "asset_ref", Source: NodeID("host", h), Target: it.NodeID})
	}
	it.Origin = o
	return it
}
