package survey

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// AssetsTx 为测绘编排提供事务内的主机与资产读写端口（资产写入自行记录资产流水）。
type AssetsTx interface {
	RegisterHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in HostRegister) (Host, bool, error)
	// AdmitTx 经排除规则与平面归属校验幂等准入主机；命中排除规则时 Excluded 非空，平面不可用时返回 4xx。
	AdmitTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in Admission) (Admitted, error)
	JoinedFromTx(ctx context.Context, tx *journal.Tx, orgID, sourceHostID int64, since time.Time, limit int) ([]string, int, error)
	RelateTx(ctx context.Context, tx *journal.Tx, by journal.Actor, kind string, hostID, targetHostID int64) error
	RecordObservationTx(ctx context.Context, tx *journal.Tx, by journal.Actor, networkID int64, observation json.RawMessage) (Recorded, error)
	MarkScannedTx(ctx context.Context, tx *journal.Tx, hostID int64) error
	MarkProbedTx(ctx context.Context, tx *journal.Tx, hostID int64) error
	FindHostTx(ctx context.Context, tx *journal.Tx, networkID int64, addr string) (Host, bool, error)
	HostTx(ctx context.Context, tx *journal.Tx, id int64) (Host, error)
	MemberTx(ctx context.Context, tx *journal.Tx, organizationID, hostID int64) (bool, error)
	ResolvedTx(ctx context.Context, tx *journal.Tx, domainID int64) ([]Host, error)
	WebPortsTx(ctx context.Context, tx *journal.Tx, hostID int64) ([]int, error)
	HasAssetTx(ctx context.Context, tx *journal.Tx, hostID int64, port int) (bool, error)
	CountAssetsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (int64, error)
	OrganizationNetworksTx(ctx context.Context, tx *journal.Tx, organizationID int64) ([]int64, error)
	OrganizationNetworks(ctx context.Context, organizationID int64) ([]int64, error)
}

type Admission struct {
	OrganizationID int64
	HostID         int64
	SourceHostID   int64
	Origin         string
	Remark         string
}

type Admitted struct {
	Joined   bool
	Excluded *rule.Exclusion
}

type Recorded struct {
	ID       int64
	Kind     string
	Label    string
	Protocol string
	Created  bool
	Changed  bool
}

type Organizations interface {
	OrganizationExists(ctx context.Context, id int64) (bool, error)
}

// Merge 描述平面或主机归并的映射关系；Rekeyed 为编号不变但键发生变更的主机。
type Merge struct {
	Networks map[int64]int64
	Hosts    map[int64]int64
	Rekeyed  []int64
}

// Service 管理测绘作业与节点任务的编排生命周期；仅作业状态跃迁记入流水。
type Service struct {
	store      *store
	journal    *journal.Writer
	assets     AssetsTx
	orgs       Organizations
	exclusions Exclusions
	routes     Routes
	queued     signal

	routeMu  sync.Mutex
	routedAt time.Time
	routeNow atomic.Bool
	wake     chan struct{}
}

// NewService 构造测绘服务；routes 为 nil 时任务仅由目标平面驻场节点领取。
func NewService(db *sql.DB, w *journal.Writer, assets AssetsTx, orgs Organizations, exclusions Exclusions, routes Routes) *Service {
	if w == nil || assets == nil || orgs == nil || exclusions == nil {
		panic("survey: NewService needs the journal, assets, organizations and exclusions")
	}
	s := &Service{store: newStore(db), journal: w, assets: assets, orgs: orgs, exclusions: exclusions, routes: routes, wake: make(chan struct{}, 1)}
	s.routeNow.Store(true)
	return s
}

type wakes struct{ queued, route bool }

func (s *Service) after(w wakes) {
	if w.route {
		s.RouteSoon()
	}
	if w.queued {
		s.queued.notify()
	}
}

func joinWarning(cur, next string) string {
	if cur == "" {
		return next
	}
	return cur + "; " + next
}

func refused(err error) bool {
	var se interface{ HTTPStatus() int }
	return errors.As(err, &se) && se.HTTPStatus() >= 400 && se.HTTPStatus() < 500
}

func taskTarget(t Task) string {
	if t.Kind == nodeapi.KindDomain {
		return t.Payload.Domain
	}
	return t.Payload.IP
}

// routed 报告任务是否需要选路：非公网 ip 任务，以及经组织默认网桥到达的公网 .onion 任务。
func routed(t Task) bool { return (t.Kind == nodeapi.KindIP && t.NetworkID > 1) || onionTask(t) }

func onionTask(t Task) bool { return t.Kind == nodeapi.KindDomain && nodeapi.IsOnion(t.Payload.Domain) }

// egressRefusal 返回不能为组织 org 测绘 host 的原因，Msg 为空表示可以。公网测绘由节点直连，默认网桥为 TUN 模式的组织（org 为 0 时看
// 全局默认）一律不执行；.onion 只经组织默认网桥的代理出口。策略读取失败时返回错误，调用方不得放行。
func (s *Service) egressRefusal(ctx context.Context, org, networkID int64, host string) (InvalidError, error) {
	if nodeapi.IsOnion(host) {
		reason := ""
		switch {
		case networkID > 1:
			reason = "it belongs to the public network"
		case org <= 0:
			reason = "it needs an organization whose default bridge is a Tor proxy"
		case s.routes == nil:
			reason = "no route planner is available"
		default:
			r, err := s.routes.Route(ctx, org, 1)
			if err != nil || r.Reachable {
				return InvalidError{}, err
			}
			reason = r.Reason
		}
		return InvalidError{Msg: fmt.Sprintf("%s cannot be surveyed: %s", host, reason), Key: "survey.onionRoute"}, nil
	}
	if networkID > 1 || s.routes == nil {
		return InvalidError{}, nil
	}
	tun, err := s.routes.TunEgress(ctx, org)
	if err != nil || !tun {
		return InvalidError{}, err
	}
	return InvalidError{
		Msg: fmt.Sprintf("%s cannot be surveyed: the default bridge is in TUN mode, and public surveys connect directly from the nodes", host),
		Key: "survey.tunEgress",
	}, nil
}

// Create 强制为目标创建新测绘作业（不复用既有结果）；OrganizationID 为 0 时为公网独立测绘。
func (s *Service) Create(ctx context.Context, by journal.Actor, in RegisterInput) (Registration, error) {
	return s.register(ctx, by, in, true)
}

// Register 登记主机并在其首次入组织（或首次入全局库）时创建测绘作业；已测绘则当场复用结算，已是成员则返回 AlreadyRegistered。
func (s *Service) Register(ctx context.Context, by journal.Actor, in RegisterInput) (Registration, error) {
	return s.register(ctx, by, in, false)
}

func (s *Service) admissible(ctx context.Context, by journal.Actor, in RegisterInput, action string) (Target, string, error) {
	if !by.Valid() {
		return Target{}, "", invalidf("the survey actor %q/%q is not valid", by.Kind, by.ID)
	}
	if in.OrganizationID < 0 {
		return Target{}, "", invalidf("organization_id cannot be negative")
	}
	t, err := ParseTarget(in.Target)
	if err != nil {
		return Target{}, "", err
	}
	if in.OrganizationID > 0 {
		ok, err := s.orgs.OrganizationExists(ctx, in.OrganizationID)
		if err != nil {
			return Target{}, "", err
		}
		if !ok {
			return Target{}, "", NotFoundError{Msg: fmt.Sprintf("organization %d not found", in.OrganizationID), Key: "organization.notFound"}
		}
	} else if in.NetworkID > 1 {
		return Target{}, "", InvalidError{
			Msg: fmt.Sprintf("a survey without an organization runs on the public network only, not network %d", in.NetworkID),
			Key: "survey.standalonePublicOnly",
		}
	}
	if err := s.gate(ctx, in.OrganizationID, action, t.Host); err != nil {
		return Target{}, "", err
	}
	origin := strings.TrimSpace(in.OriginOf)
	if origin == "" {
		return t, "", nil
	}
	if !t.IsIP {
		return Target{}, "", invalidf("origin_of names the domain whose real server is this IP; the target %s is not an IP", t.Host)
	}
	if origin, err = ParseDomain(origin); err != nil {
		return Target{}, "", err
	}
	return t, origin, s.gate(ctx, in.OrganizationID, action, origin)
}

func (s *Service) gate(ctx context.Context, organizationID int64, action, target string) error {
	m, err := s.exclusions.MatchExclusion(ctx, organizationID, action, target)
	if err != nil {
		return err
	}
	if m != nil {
		return organization.Excluded(target, *m)
	}
	return nil
}

func (s *Service) register(ctx context.Context, by journal.Actor, in RegisterInput, force bool) (Registration, error) {
	// 强制测绘校验 survey 排除规则；登记阶段先校验 all 规则，命中 survey 规则时仍允许登记并跳过测绘。
	action := rule.ExclusionActionAll
	if force {
		action = rule.ExclusionActionSurvey
	}
	t, origin, err := s.admissible(ctx, by, in, action)
	if err != nil {
		return Registration{}, err
	}
	org, netID := in.OrganizationID, max(in.NetworkID, 1)
	refusal, err := s.egressRefusal(ctx, org, netID, t.Host)
	if err != nil {
		return Registration{}, err
	}
	if force && refusal.Msg != "" {
		return Registration{}, refusal
	}
	var (
		reg   Registration
		w     wakes
		jobID int64
	)
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		method, srcHostID := strings.TrimSpace(in.SourceMethod), in.SourceHostID
		var originHostID int64
		if origin != "" {
			dh, _, err := s.assets.RegisterHostTx(ctx, tx, by, HostRegister{NetworkID: netID, Key: origin})
			if err != nil {
				return err
			}
			originHostID, srcHostID, method = dh.ID, dh.ID, MethodOrigin
		}
		h, created, err := s.assets.RegisterHostTx(ctx, tx, by, HostRegister{NetworkID: netID, Key: t.Host, SourceMethod: method, SourceHostID: srcHostID})
		if err != nil {
			return err
		}
		reg.Host, reg.Created = h, created
		if h.Edge {
			reg.Warning = fmt.Sprintf("%s is an edge node of %s (CDN/WAF): its open ports belong to the provider, not to the organization", h.Key, h.CDN)
		}
		if originHostID > 0 {
			if err := s.assets.RelateTx(ctx, tx, by, "origin", originHostID, h.ID); err != nil {
				return err
			}
		}
		fresh := created
		if org > 0 {
			path := journal.OriginRegister
			if force {
				path = journal.OriginSurvey
			}
			adm, err := s.assets.AdmitTx(ctx, tx, by, Admission{OrganizationID: org, HostID: h.ID, SourceHostID: in.SourceHostID, Origin: path, Remark: in.Remark})
			if err != nil {
				return err
			}
			if adm.Excluded != nil {
				return organization.Excluded(t.Host, *adm.Excluded)
			}
			fresh = adm.Joined
		}
		if !force && !fresh {
			reg.AlreadyRegistered = true
			reg.Assets, err = s.assetCountTx(ctx, tx, h, org)
			return err
		}
		if !force {
			m, err := s.exclusions.MatchExclusion(ctx, org, rule.ExclusionActionSurvey, t.Host)
			if err != nil {
				return err
			}
			if m != nil {
				reg.Warning = joinWarning(reg.Warning, organization.Excluded(t.Host, *m).Error()+": registered, not surveyed")
				reg.Assets, err = s.assetCountTx(ctx, tx, h, org)
				return err
			}
			if refusal.Msg != "" {
				reg.Warning = joinWarning(reg.Warning, refusal.Msg+": registered, not surveyed")
				reg.Assets, err = s.assetCountTx(ctx, tx, h, org)
				return err
			}
		}
		job := Survey{OrganizationID: org, HostID: h.ID, Host: h.Key, Port: nullPort(t.Port), CreatedBy: createdBy(by)}
		if job.ID, err = s.store.createTx(ctx, tx, createRow{
			OrganizationID: org, HostID: h.ID, Host: h.Key, Port: t.Port, CreatedBy: job.CreatedBy, Remark: in.Remark,
		}); err != nil {
			return err
		}
		jobID = job.ID
		var taskID int64
		if force {
			taskID, err = s.enqueueTx(ctx, tx, h, t.Port, false, org, job.ID, &w)
		} else {
			taskID, err = s.firstTasksTx(ctx, tx, by, h, t.Port, job, &w)
		}
		if err != nil {
			return err
		}
		if taskID == 0 {
			if _, err := s.finishTx(ctx, tx, job, StatusSucceeded, "", by, map[string]any{"created": true, "reused": true}); err != nil {
				return err
			}
		} else {
			cur, err := s.store.getTx(ctx, tx, job.ID)
			if err != nil {
				return err
			}
			s.recordCreated(tx, by, cur, h.NetworkID, taskID)
		}
		reg.Assets, err = s.assetCountTx(ctx, tx, h, org)
		return err
	})
	if err != nil {
		return Registration{}, err
	}
	s.after(w)
	if jobID > 0 {
		done, err := s.store.Get(ctx, jobID)
		if err != nil {
			return Registration{}, err
		}
		reg.Survey = &done
	}
	return reg, nil
}

// firstTasksTx 为新登记主机决定首个任务：已测绘且无缺失指定端口时复用结果返回 0，否则排入全量或单端口任务。
func (s *Service) firstTasksTx(ctx context.Context, tx *journal.Tx, by journal.Actor, h Host, port int, job Survey, w *wakes) (int64, error) {
	switch {
	case h.IsIP && h.Scanned:
		if port <= 0 {
			return 0, nil
		}
		if has, err := s.assets.HasAssetTx(ctx, tx, h.ID, port); err != nil || has {
			return 0, err
		}
		return s.enqueueTx(ctx, tx, h, port, true, job.OrganizationID, job.ID, w)
	case !h.IsIP && h.Probed:
		if job.OrganizationID > 0 {
			ips, err := s.assets.ResolvedTx(ctx, tx, h.ID)
			if err != nil {
				return 0, err
			}
			for _, ip := range ips {
				if ip.Edge {
					continue
				}
				if _, _, err := s.admitDerivedTx(ctx, tx, by, job.OrganizationID, ip.ID, h.ID, journal.OriginResolve, MethodOrigin); err != nil {
					return 0, err
				}
			}
		}
		if port <= 0 {
			return 0, nil
		}
		if has, err := s.assets.HasAssetTx(ctx, tx, h.ID, port); err != nil || has {
			return 0, err
		}
		return s.enqueueTx(ctx, tx, h, port, true, job.OrganizationID, job.ID, w)
	default:
		return s.enqueueTx(ctx, tx, h, port, false, job.OrganizationID, job.ID, w)
	}
}

func (s *Service) admitDerivedTx(ctx context.Context, tx *journal.Tx, by journal.Actor, organizationID, hostID, sourceHostID int64, origin, remark string) (member, joined bool, err error) {
	adm, err := s.assets.AdmitTx(ctx, tx, by, Admission{OrganizationID: organizationID, HostID: hostID, SourceHostID: sourceHostID, Origin: origin, Remark: remark})
	if refused(err) {
		slog.Info("derived host not admitted", "organization_id", organizationID, "host_id", hostID, "source_host_id", sourceHostID, "err", err)
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return adm.Excluded == nil, adm.Joined, nil
}

func (s *Service) enqueueTx(ctx context.Context, tx *journal.Tx, h Host, port int, onlyPort bool, organizationID, surveyID int64, w *wakes) (int64, error) {
	netID := max(h.NetworkID, 1)
	kind, p := nodeapi.KindIP, nodeapi.Payload{IP: h.bareAddr(), Port: port}
	if !h.IsIP {
		ports, err := s.knownWebPortsTx(ctx, tx, h.ID)
		if err != nil {
			return 0, err
		}
		kind, p = nodeapi.KindDomain, nodeapi.Payload{Domain: h.bareAddr(), Port: port, Ports: ports}
	} else if onlyPort && port > 0 {
		p.Ports = []int{port}
	}
	id, created, _, err := s.store.ensureTaskTx(ctx, tx, netID, organizationID, kind, p, []int64{surveyID})
	if err != nil {
		return 0, err
	}
	if created {
		w.queued = true
		w.route = w.route || routed(Task{Kind: kind, NetworkID: netID, Payload: p})
	}
	return id, nil
}

func (s *Service) knownWebPortsTx(ctx context.Context, tx *journal.Tx, domainID int64) ([]int, error) {
	ips, err := s.assets.ResolvedTx(ctx, tx, domainID)
	if err != nil || len(ips) == 0 {
		return nil, err
	}
	var out []int
	for _, ip := range ips {
		if ip.Edge {
			continue
		}
		ports, err := s.assets.WebPortsTx(ctx, tx, ip.ID)
		if err != nil {
			return nil, err
		}
		for _, p := range ports {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Service) recordCreated(tx *journal.Tx, by journal.Actor, j Survey, networkID, taskID int64) {
	d := map[string]any{"host_id": j.HostID, "network_id": max(networkID, 1), "depth": j.Depth, "task_id": taskID, "status": j.Status}
	if j.Port != nil {
		d["port"] = *j.Port
	}
	if j.SourceSurveyID != nil {
		d["source_survey_id"] = *j.SourceSurveyID
	}
	tx.Record(journal.Entry{OrganizationID: j.OrganizationID, Kind: journal.KindSurvey, EntityID: journal.ID(j.ID), Op: journal.OpCreated, Actor: by, Detail: d})
}

func (s *Service) finishTx(ctx context.Context, tx *journal.Tx, j Survey, status, reason string, by journal.Actor, extra map[string]any) (bool, error) {
	sum, err := s.summarizeTx(ctx, tx, j)
	if err != nil {
		return false, err
	}
	ok, err := s.store.finishSurveyTx(ctx, tx, j.ID, status, reason, sum)
	if err != nil || !ok {
		return false, err
	}
	d := map[string]any{"status": status, "summary": sum}
	if reason != "" {
		d["reason"] = reason
	}
	maps.Copy(d, extra)
	tx.Record(journal.Entry{OrganizationID: j.OrganizationID, Kind: journal.KindSurvey, EntityID: journal.ID(j.ID), Op: journal.OpFinished, Actor: by, Detail: d})
	return true, nil
}

func (s *Service) failJobsTx(ctx context.Context, tx *journal.Tx, jobs []Survey, reason string, by *journal.Actor, extra map[string]any) (int, error) {
	var ids []int64
	for _, j := range jobs {
		actor := j.CreatedBy.Actor()
		if by != nil {
			actor = *by
		}
		ok, err := s.finishTx(ctx, tx, j, StatusFailed, reason, actor, extra)
		if err != nil {
			return 0, err
		}
		if ok {
			ids = append(ids, j.ID)
		}
	}
	_, err := s.store.endOrphansTx(ctx, tx, ids, reason)
	return len(ids), err
}

func (s *Service) settleTx(ctx context.Context, tx *journal.Tx, taskID int64) error {
	jobs, err := s.store.activeSurveysTx(ctx, tx, taskID)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if _, err := s.finishTx(ctx, tx, j, StatusSucceeded, "", j.CreatedBy.Actor(), nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) summarizeTx(ctx context.Context, tx *journal.Tx, j Survey) (Summary, error) {
	h, err := s.assets.HostTx(ctx, tx, j.HostID)
	if err != nil {
		return Summary{}, err
	}
	var sum Summary
	if sum.Derived, err = s.store.derivedCountTx(ctx, tx, j.ID); err != nil {
		return Summary{}, err
	}
	if j.OrganizationID > 0 {
		var total int
		if sum.Joined, total, err = s.assets.JoinedFromTx(ctx, tx, j.OrganizationID, j.HostID, j.CreatedAt, summaryJoined); err != nil {
			return Summary{}, err
		}
		sum.JoinedOmitted = total - len(sum.Joined)
	}
	if sum.Assets, err = s.assetCountTx(ctx, tx, h, j.OrganizationID); err != nil || h.IsIP {
		return sum, err
	}
	ips, err := s.assets.ResolvedTx(ctx, tx, h.ID)
	if err != nil {
		return Summary{}, err
	}
	n, edge := len(ips), 0
	for _, ip := range ips {
		if ip.Edge {
			edge++
			if !slices.Contains(sum.CDN, ip.CDN) {
				sum.CDN = append(sum.CDN, ip.CDN)
			}
		}
	}
	sum.IPs, sum.CDNIPs = &n, &edge
	return sum, nil
}

func (s *Service) assetCountTx(ctx context.Context, tx *journal.Tx, h Host, organizationID int64) (int64, error) {
	ids := []int64{h.ID}
	if !h.IsIP {
		ips, err := s.assets.ResolvedTx(ctx, tx, h.ID)
		if err != nil {
			return 0, err
		}
		for _, ip := range ips {
			if ip.Edge {
				continue
			}
			if organizationID > 0 {
				in, err := s.assets.MemberTx(ctx, tx, organizationID, ip.ID)
				if err != nil {
					return 0, err
				}
				if !in {
					continue
				}
			}
			ids = append(ids, ip.ID)
		}
	}
	return s.assets.CountAssetsTx(ctx, tx, ids)
}

// Cancel 取消在途作业并终止其独占任务（已结束作业为空操作）。
func (s *Service) Cancel(ctx context.Context, by journal.Actor, id int64) (Survey, error) {
	if !by.Valid() {
		return Survey{}, invalidf("the survey actor %q/%q is not valid", by.Kind, by.ID)
	}
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		j, err := s.store.getTx(ctx, tx, id)
		if err != nil || (j.Status != StatusQueued && j.Status != StatusRunning) {
			return err
		}
		_, err = s.cancelTx(ctx, tx, by, []int64{id}, nil, fmt.Sprintf("cancelled by %s %s", by.Kind, by.ID))
		return err
	}); err != nil {
		return Survey{}, err
	}
	return s.store.Get(ctx, id)
}

// OrganizationDeletingTx 在组织删除事务内取消该组织的在途作业，终止其自有平面上的全部在途任务并删除测绘派生配置覆盖。
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, organizationID int64, by journal.Actor) (map[string]int64, error) {
	nets, err := s.assets.OrganizationNetworksTx(ctx, tx, organizationID)
	if err != nil {
		return nil, err
	}
	ids, err := s.store.activeIDs(ctx, tx, organizationID, nil)
	if err != nil {
		return nil, err
	}
	n, err := s.cancelTx(ctx, tx, by, ids, nets, "organization deleted")
	if err != nil {
		return nil, err
	}
	// survey_derivation 无组织外键，须在此显式删除。
	res, err := tx.ExecContext(ctx, `DELETE FROM survey_derivation WHERE organization_id = $1`, organizationID)
	if err != nil {
		return nil, err
	}
	settings, _ := res.RowsAffected()
	return map[string]int64{"surveys_cancelled": int64(n), "survey_derivation": settings}, nil
}

// OrganizationDeletionPreview 以与 OrganizationDeletingTx 一致的谓词只读预览待取消作业及配置覆盖数。
func (s *Service) OrganizationDeletionPreview(ctx context.Context, organizationID int64) (map[string]int64, map[string]any, error) {
	nets, err := s.assets.OrganizationNetworks(ctx, organizationID)
	if err != nil {
		return nil, nil, err
	}
	own, err := s.store.activeIDs(ctx, s.store.db, organizationID, nil)
	if err != nil {
		return nil, nil, err
	}
	more, err := s.store.networkSurveys(ctx, s.store.db, nets)
	if err != nil {
		return nil, nil, err
	}
	ids := slices.Compact(slices.Sorted(slices.Values(append(own, more...))))
	var settings int64
	if err := s.store.db.QueryRowContext(ctx,
		`SELECT count(*) FROM survey_derivation WHERE organization_id = $1`, organizationID).Scan(&settings); err != nil {
		return nil, nil, err
	}
	return map[string]int64{"surveys_cancelled": int64(len(ids)), "survey_derivation": settings}, nil, nil
}

// HostsLeavingTx 在主机移出组织事务内取消该组织针对这些主机的在途作业。
func (s *Service) HostsLeavingTx(ctx context.Context, tx *journal.Tx, organizationID int64, hostIDs []int64, by journal.Actor) error {
	if len(hostIDs) == 0 {
		return nil
	}
	ids, err := s.store.activeIDs(ctx, tx, organizationID, hostIDs)
	if err != nil {
		return err
	}
	_, err = s.cancelTx(ctx, tx, by, ids, nil, "host removed from organization")
	return err
}

// cancelTx 按先任务后作业的加锁顺序终止指定作业与平面上的在途任务（幂等）。
func (s *Service) cancelTx(ctx context.Context, tx *journal.Tx, by journal.Actor, surveyIDs, networkIDs []int64, reason string) (int, error) {
	if len(surveyIDs) == 0 && len(networkIDs) == 0 {
		return 0, nil
	}
	if err := s.store.lockTasksTx(ctx, tx, surveyIDs, networkIDs); err != nil {
		return 0, err
	}
	more, err := s.store.networkSurveys(ctx, tx, networkIDs)
	if err != nil {
		return 0, err
	}
	ids := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(surveyIDs), more...))))
	jobs, err := s.store.querySurveysIn(ctx, tx, `s.id = ANY($1) AND s.status IN `+activeStatuses, ids)
	if err != nil {
		return 0, err
	}
	n, err := s.failJobsTx(ctx, tx, jobs, reason, &by, map[string]any{"cancelled": true})
	if err != nil {
		return 0, err
	}
	return n, s.store.endNetworkTasksTx(ctx, tx, networkIDs, reason)
}

// RebindTx 在平面/主机归并事务内迁移任务所属平面并改写作业指向的主机编号与键，保持运行中任务租约有效。
func (s *Service) RebindTx(ctx context.Context, tx *journal.Tx, m Merge, by journal.Actor) error {
	for _, from := range slices.Sorted(maps.Keys(m.Networks)) {
		if err := s.store.RebindNetworkTx(ctx, tx.Tx, from, m.Networks[from]); err != nil {
			return err
		}
	}
	record := func(refs []surveyRef, detail map[string]any) {
		for _, r := range refs {
			tx.Record(journal.Entry{OrganizationID: r.org, Kind: journal.KindSurvey, EntityID: journal.ID(r.id), Op: journal.OpUpdated, Actor: by, Detail: detail})
		}
	}
	for _, from := range slices.Sorted(maps.Keys(m.Hosts)) {
		to := m.Hosts[from]
		h, err := s.assets.HostTx(ctx, tx, to)
		if err != nil {
			return err
		}
		refs, err := s.store.rebindHostTx(ctx, tx, from, to, h.Key)
		if err != nil {
			return err
		}
		record(refs, map[string]any{"fields": []string{"host_id", "host"}, "merged_from": from})
	}
	for _, id := range slices.Sorted(slices.Values(m.Rekeyed)) {
		h, err := s.assets.HostTx(ctx, tx, id)
		if err != nil {
			return err
		}
		refs, err := s.store.rekeyHostTx(ctx, tx, id, h.Key)
		if err != nil {
			return err
		}
		record(refs, map[string]any{"fields": []string{"host"}})
	}
	return nil
}

// WaitSignal 返回测绘任务队列唤醒通道，供节点长轮询监听。
func (s *Service) WaitSignal() <-chan struct{} { return s.queued.wait() }

// Claim 领取至多 limit 个排队任务并附租约；领取后逐条复核排除规则与非公网任务路线（失配则改道或退回队列并退还尝试次数）。
func (s *Service) Claim(ctx context.Context, nodeID, networkID int64, limit int) ([]Task, error) {
	var tasks []Task
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		ts, started, err := s.store.claimTx(ctx, tx, nodeID, networkID, limit)
		if err != nil {
			return err
		}
		for _, j := range started {
			tx.Record(journal.Entry{OrganizationID: j.OrganizationID, Kind: journal.KindSurvey, EntityID: journal.ID(j.ID), Op: journal.OpStarted,
				Actor: j.CreatedBy.Actor(), Detail: map[string]any{"task_id": j.TaskID, "node_id": nodeID}})
		}
		tasks = ts
		return nil
	}); err != nil {
		return nil, err
	}
	routes := map[routeTarget]Route{}
	out := make([]Task, 0, len(tasks))
	for _, t := range tasks {
		ct, keep, err := s.checkClaimed(ctx, nodeID, t, routes)
		if err != nil {
			slog.Warn("check a claimed survey task failed; releasing it", "task_id", t.ID, "node_id", nodeID, "err", err)
			if rerr := s.store.requeue(ctx, nodeID, t.ID, "released: "+err.Error(), true); rerr != nil && !errors.As(rerr, new(LeaseLostError)) {
				slog.Warn("release a claimed survey task failed", "task_id", t.ID, "node_id", nodeID, "err", rerr)
			}
			s.queued.notify()
			continue
		}
		if keep {
			out = append(out, ct)
		}
	}
	return out, nil
}

func (s *Service) checkClaimed(ctx context.Context, nodeID int64, t Task, routes map[routeTarget]Route) (Task, bool, error) {
	org, serving, err := s.excludeClaimed(ctx, t)
	if err != nil || !serving {
		return t, false, err
	}
	return s.routeClaimed(ctx, nodeID, t, org, routes)
}

func (s *Service) excludeClaimed(ctx context.Context, t Task) (int64, bool, error) {
	jobs, err := s.store.activeSurveys(ctx, t.ID)
	if err != nil || len(jobs) == 0 {
		return 0, false, err
	}
	org := jobs[0].OrganizationID
	target := taskTarget(t)
	type hit struct {
		reason string
		detail map[string]any
	}
	hits := map[int64]hit{}
	excluded := map[string]any{"excluded": true}
	for _, j := range jobs {
		m, err := s.exclusions.MatchExclusion(ctx, j.OrganizationID, rule.ExclusionActionSurvey, target)
		switch {
		case err != nil:
			slog.Warn("match a claimed survey task against the exclusions failed", "task_id", t.ID, "survey_id", j.ID, "err", err)
			hits[j.ID] = hit{"the exclusions could not be read: " + err.Error(), excluded}
		case m != nil:
			hits[j.ID] = hit{organization.Excluded(target, *m).Error(), excluded}
		case !onionTask(t): // .onion 的路线由 routeClaimed 复核，暂不可达时回到队列
			refusal, err := s.egressRefusal(ctx, j.OrganizationID, t.NetworkID, target)
			if err != nil {
				return 0, false, err
			}
			if refusal.Msg != "" {
				hits[j.ID] = hit{reason: refusal.Msg}
			}
		}
	}
	if len(hits) == 0 {
		return org, true, nil
	}
	var ended []int64
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var ids []int64
		var cause string
		for _, j := range jobs {
			h, ok := hits[j.ID]
			if !ok {
				continue
			}
			cause = h.reason
			ok, err := s.finishTx(ctx, tx, j, StatusFailed, h.reason, j.CreatedBy.Actor(), h.detail)
			if err != nil {
				return err
			}
			if ok {
				ids = append(ids, j.ID)
			}
		}
		var err error
		ended, err = s.store.endOrphansTx(ctx, tx, ids, cause)
		return err
	})
	return org, err == nil && !slices.Contains(ended, t.ID), err
}

func (s *Service) routeClaimed(ctx context.Context, nodeID int64, t Task, org int64, routes map[routeTarget]Route) (Task, bool, error) {
	if s.routes == nil || t.AssignedNodeID == nil || !routed(t) {
		return t, true, nil
	}
	rt := routeTarget{networkID: t.NetworkID, organizationID: org}
	r, ok := routes[rt]
	if !ok {
		var err error
		if r, err = s.routes.Route(ctx, org, t.NetworkID); err != nil {
			return t, false, err
		}
		if !r.Reachable {
			r = Route{}
		}
		routes[rt] = r
		if n, err := s.store.routeNetwork(ctx, rt, r); err != nil {
			return t, false, err
		} else if n > 0 {
			s.queued.notify()
		}
	}
	if sameRoute(t, r) {
		t.RawRoute = r.Raw
		return t, true, nil
	}
	keep := r.EntryNodeID == nodeID
	nt, err := s.store.rerouteClaimed(ctx, nodeID, t.ID, r, keep)
	if err != nil {
		return t, false, err
	}
	if keep {
		nt.RawRoute = r.Raw
	} else {
		s.queued.notify()
	}
	return nt, keep, nil
}

func sameRoute(t Task, r Route) bool {
	target, bridge, gen, steps := routeColumns(r)
	return sameID(t.AssignedNodeID, target) && sameID(t.BridgeID, bridge) && sameID(t.BridgeGeneration, gen) && sameSteps(t.Route, json.RawMessage(steps))
}

// sameSteps 按解析后的结构比较路线 JSON，屏蔽 jsonb 与 Go 序列化的键序差异。
func sameSteps(a, b json.RawMessage) bool {
	var x, y any
	if len(a) == 0 {
		a = json.RawMessage("[]")
	}
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

func sameID(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func (s *Service) Renew(ctx context.Context, nodeID, taskID int64, progress json.RawMessage) (Task, error) {
	return s.store.hold(ctx, nodeID, taskID, progress)
}

// Ingest 在单事务内校验租约并幂等写入增量观测与派生主机；有实际变更时记录 survey.reported。
func (s *Service) Ingest(ctx context.Context, nodeID, taskID int64, b nodeapi.Batch) error {
	var w wakes
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		t, err := s.store.lockTaskTx(ctx, tx, nodeID, taskID)
		if err != nil {
			return err
		}
		if err := s.store.renewTx(ctx, tx, t.ID, b.Progress); err != nil {
			return err
		}
		rep := report{observations: len(b.Observations), derived: len(b.Hosts), progress: b.Progress}
		if _, err := s.deriveTx(ctx, tx, nodeID, t, b.Hosts, &w, &rep); err != nil {
			return err
		}
		if err := s.recordTx(ctx, tx, nodeID, t, b.Observations, &rep); err != nil {
			return err
		}
		return s.reportTx(ctx, tx, t, rep)
	})
	if err != nil {
		return err
	}
	s.after(w)
	return nil
}

// Complete 在单事务内校验租约，写入终批数据，标记主机测绘完成时间戳并结算关联在途作业。
func (s *Service) Complete(ctx context.Context, nodeID, taskID int64, r nodeapi.Result) error {
	var w wakes
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		t, err := s.store.lockTaskTx(ctx, tx, nodeID, taskID)
		if err != nil {
			return err
		}
		rep := report{observations: len(r.Observations), derived: len(r.Hosts)}
		derived, err := s.deriveTx(ctx, tx, nodeID, t, r.Hosts, &w, &rep)
		if err != nil {
			return err
		}
		if err := s.recordTx(ctx, tx, nodeID, t, r.Observations, &rep); err != nil {
			return err
		}
		if err := s.reportTx(ctx, tx, t, rep); err != nil {
			return err
		}
		if err := s.markDoneTx(ctx, tx, t); err != nil {
			return err
		}
		if err := s.store.finishTaskTx(ctx, tx, t.ID, StatusSucceeded, derived, ""); err != nil {
			return err
		}
		return s.settleTx(ctx, tx, t.ID)
	})
	if err != nil {
		return err
	}
	s.after(w)
	return nil
}

// markDoneTx 为全端口 ip 任务标记扫描完成，为 domain 任务标记探测完成（限定端口的 ip 任务跳过）。
func (s *Service) markDoneTx(ctx context.Context, tx *journal.Tx, t Task) error {
	if t.Kind == nodeapi.KindIP && len(t.Payload.Ports) > 0 {
		return nil
	}
	h, ok, err := s.assets.FindHostTx(ctx, tx, t.NetworkID, taskTarget(t))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the host %s of node task %d is not in network %d", taskTarget(t), t.ID, t.NetworkID)
	}
	if t.Kind == nodeapi.KindDomain {
		return s.assets.MarkProbedTx(ctx, tx, h.ID)
	}
	return s.assets.MarkScannedTx(ctx, tx, h.ID)
}

// Fail 记录任务执行失败：未满 MaxAttempts 退回队列重试，否则置为失败并终止关联在途作业。
func (s *Service) Fail(ctx context.Context, nodeID, taskID int64, reason string) error {
	reason = cmp.Or(strings.TrimSpace(reason), "the node reported a failure without a reason")
	var t Task
	requeued := false
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		if t, err = s.store.lockTaskTx(ctx, tx, nodeID, taskID); err != nil {
			return err
		}
		if t.Attempts < MaxAttempts {
			requeued = true
			return s.store.requeueTx(ctx, tx, t.ID, reason, false)
		}
		msg := fmt.Sprintf("%s failed on all %d attempts: %s", t.Key, MaxAttempts, reason)
		if err := s.store.finishTaskTx(ctx, tx, t.ID, StatusFailed, nil, msg); err != nil {
			return err
		}
		jobs, err := s.store.activeSurveysTx(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		_, err = s.failJobsTx(ctx, tx, jobs, msg, nil, nil)
		return err
	})
	if err != nil {
		return err
	}
	if requeued {
		if routed(t) {
			s.RouteSoon()
		}
		s.queued.notify()
	}
	return nil
}

// Release 将节点持有的任务交还队列并退还尝试次数。
func (s *Service) Release(ctx context.Context, nodeID, taskID int64) error {
	if err := s.store.requeue(ctx, nodeID, taskID, "released by the node", true); err != nil {
		return err
	}
	s.queued.notify()
	return nil
}

// ReleaseNode 将 nodeID 持有租约的任务全部退回队列（退还尝试次数），为关联在途作业记 survey.requeued 并触发重算路线。
func (s *Service) ReleaseNode(ctx context.Context, by journal.Actor, nodeID int64, cause string) (int64, error) {
	const reason = "released: the node was revoked, deleted or moved"
	var n int64
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		tasks, err := s.store.releaseLeasesTx(ctx, tx, nodeID, reason)
		if err != nil {
			return err
		}
		n = int64(len(tasks))
		served := map[int64][]int64{}
		jobs := map[int64]Survey{}
		for _, id := range tasks {
			active, err := s.store.activeSurveysTx(ctx, tx, id)
			if err != nil {
				return err
			}
			for _, j := range active {
				served[j.ID], jobs[j.ID] = append(served[j.ID], id), j
			}
		}
		for _, id := range slices.Sorted(maps.Keys(served)) {
			tx.Record(journal.Entry{OrganizationID: jobs[id].OrganizationID, Kind: journal.KindSurvey, EntityID: journal.ID(id), Op: journal.OpRequeued,
				Actor: by, Detail: map[string]any{"tasks": served[id], "reason": reason, "refund": true, "node_id": nodeID, "cause": cause}})
		}
		return nil
	})
	if err != nil || n == 0 {
		return n, err
	}
	s.RouteSoon()
	s.queued.notify()
	return n, nil
}

// TaskExclusions 返回任务在节点侧 DNS 解析后需遵守的 CIDR/IP 区间排除规则（多组织共享时取交集）。
func (s *Service) TaskExclusions(ctx context.Context, taskID int64) ([]rule.Exclusion, error) {
	return taskExclusions(ctx, s.store, s.exclusions, taskID)
}

// deriveTx 在上报事务内登记派生主机与关系，经各组织排除规则与准入闸门加入组织，并在满足防环条件时创建子测绘作业。
func (s *Service) deriveTx(ctx context.Context, tx *journal.Tx, nodeID int64, t Task, items []nodeapi.DerivedHost, w *wakes, rep *report) (map[string]any, error) {
	out := map[string]any{}
	if len(items) == 0 {
		return out, nil
	}
	src, ok, err := s.assets.FindHostTx(ctx, tx, t.NetworkID, taskTarget(t))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("the host %s of node task %d is not in network %d", taskTarget(t), t.ID, t.NetworkID)
	}
	jobs, err := s.store.activeSurveysTx(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	node := journal.Node(nodeID)
	seedApex := sourceApex(src)
	spawned := 0
	var registered []string
	seen := map[string]bool{src.bareAddr(): true}
	settingsCache := map[int64]Settings{}
	for _, raw := range items {
		parsed, err := ParseTarget(raw.Target)
		if err != nil || parsed.Port > 0 || seen[parsed.Host] {
			continue
		}
		rel := strings.ToLower(strings.TrimSpace(raw.Relation))
		method := cmp.Or(strings.TrimSpace(raw.Method), rel)
		// 共享证书常携带第三方域名，仅接纳同根域的 cert 派生主机。
		sameApex := !parsed.IsIP && seedApex != "" && Apex(parsed.Host) == seedApex
		if rel == "cert" && seedApex != "" && !sameApex {
			continue
		}
		if t.Kind == nodeapi.KindIP && (rel == "a" || rel == "aaaa" || rel == "cname") {
			continue
		}
		seen[parsed.Host] = true
		allowed := s.allowedJobs(ctx, tx, t.ID, jobs, rule.ExclusionActionAll, parsed.Host)
		if len(jobs) > 0 && len(allowed) == 0 {
			continue
		}
		var sourceSurveyID int64
		if p := pickParentSurvey(allowed); p != nil {
			sourceSurveyID = p.ID
		}
		dh, created, err := s.assets.RegisterHostTx(ctx, tx, node, HostRegister{
			NetworkID: t.NetworkID, Key: parsed.Host, SourceMethod: method, SourceHostID: src.ID, SourceSurveyID: sourceSurveyID,
		})
		if err != nil {
			return nil, fmt.Errorf("register the derived host %s: %w", parsed.Host, err)
		}
		registered = append(registered, dh.Key)
		switch rel {
		case "a", "aaaa", "cname", "cert":
			if err := s.assets.RelateTx(ctx, tx, node, rel, src.ID, dh.ID); err != nil {
				return nil, fmt.Errorf("relate %s %s -> %s: %w", rel, src.Key, dh.Key, err)
			}
		}
		// 隔离 CDN 边缘节点派生扩散：仅将非边缘解析 IP 与同根域派生域名准入组织。
		if (src.IsIP && src.Edge) || !((dh.IsIP && !dh.Edge) || (!dh.IsIP && (sameApex || seedApex == ""))) {
			continue
		}
		member := map[int64]bool{0: true} // 独立测绘仅派生全局主机与子作业
		var members []Survey
		for _, j := range allowed {
			in, decided := member[j.OrganizationID]
			if !decided {
				var joined bool
				if in, joined, err = s.admitDerivedTx(ctx, tx, j.CreatedBy.Actor(), j.OrganizationID, dh.ID, src.ID, journal.OriginDerive, method); err != nil {
					return nil, err
				}
				member[j.OrganizationID] = in
				if joined {
					rep.joined = append(rep.joined, reportedHost{organizationID: j.OrganizationID, hostID: dh.ID, host: dh.Key, method: method})
				}
			}
			if in {
				members = append(members, j)
			}
		}
		// 防环门控：首次建档，非边缘节点，域名守根域且未超出扇出上限。
		if !created || dh.Edge || spawned >= maxDerivedHosts || (!dh.IsIP && seedApex != "" && !sameApex) {
			continue
		}
		parent := pickParentSurvey(members)
		if parent == nil {
			continue
		}
		// 仅拦截 survey 的排除规则允许入组织但跳过自动测绘。
		if len(s.allowedJobs(ctx, tx, t.ID, []Survey{*parent}, rule.ExclusionActionSurvey, parsed.Host)) == 0 {
			continue
		}
		cfg, err := effectiveSettingsCached(ctx, tx, settingsCache, parent.OrganizationID)
		if err != nil {
			return nil, err
		}
		if !cfg.AllowsDerived(dh.IsIP, dh.bareAddr()) || parent.Depth >= cfg.DepthCap() {
			continue
		}
		// .onion 没有路线时作业会永远排队：与登记一样只登记主机。
		if nodeapi.IsOnion(dh.Key) {
			refusal, err := s.egressRefusal(ctx, parent.OrganizationID, t.NetworkID, dh.Key)
			if err != nil {
				slog.Warn("route a derived .onion host failed; not surveying it", "task_id", t.ID, "survey_id", parent.ID, "host", dh.Key, "err", err)
			}
			if err != nil || refusal.Msg != "" {
				continue
			}
		}
		childID, ok, err := s.store.createDerivedTx(ctx, tx, createRow{
			OrganizationID: parent.OrganizationID, HostID: dh.ID, Host: dh.Key, Depth: parent.Depth + 1, SourceSurveyID: parent.ID,
			CreatedBy: parent.CreatedBy, Remark: fmt.Sprintf("%s <- %s", method, src.Key),
		})
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		taskID, err := s.enqueueTx(ctx, tx, dh, 0, false, parent.OrganizationID, childID, w)
		if err != nil {
			return nil, err
		}
		child, err := s.store.getTx(ctx, tx, childID)
		if err != nil {
			return nil, err
		}
		s.recordCreated(tx, parent.CreatedBy.Actor(), child, dh.NetworkID, taskID)
		for i, j := range rep.joined {
			if j.organizationID == child.OrganizationID && j.hostID == dh.ID {
				rep.joined[i].surveyID = child.ID
			}
		}
		spawned++
	}
	if len(registered) > 0 {
		out["derived_hosts"] = registered
	}
	return out, nil
}

// allowedJobs 过滤出未命中组织排除规则的作业；规则读取失败时按命中拒绝。
func (s *Service) allowedJobs(ctx context.Context, tx *journal.Tx, taskID int64, jobs []Survey, action, target string) []Survey {
	out := make([]Survey, 0, len(jobs))
	for _, j := range jobs {
		m, err := s.exclusions.MatchExclusionTx(ctx, tx, j.OrganizationID, action, target)
		if err != nil {
			slog.Warn("match a derived host against the exclusions failed", "task_id", taskID, "survey_id", j.ID, "host", target, "err", err)
			continue
		}
		if m == nil {
			out = append(out, j)
		}
	}
	return out
}

func (s *Service) recordTx(ctx context.Context, tx *journal.Tx, nodeID int64, t Task, observations []json.RawMessage, rep *report) error {
	for i, raw := range observations {
		if err := checkObservation(t, i, raw); err != nil {
			return err
		}
		a, err := s.assets.RecordObservationTx(ctx, tx, journal.Node(nodeID), t.NetworkID, raw)
		if err != nil {
			return fmt.Errorf("observation %d: %w", i, err)
		}
		rep.add(a)
	}
	return s.store.countObservationsTx(ctx, tx, t.ID, len(observations))
}

type report struct {
	observations, derived int
	assets                []Recorded
	joined                []reportedHost
	progress              json.RawMessage
}

type reportedHost struct {
	organizationID, hostID int64
	host, method           string
	surveyID               int64
}

func (r *report) add(a Recorded) {
	if !a.Changed {
		return
	}
	for i := range r.assets {
		if r.assets[i].Kind == a.Kind && r.assets[i].ID == a.ID {
			r.assets[i].Created = r.assets[i].Created || a.Created
			return
		}
	}
	r.assets = append(r.assets, a)
}

const (
	reportItems    = 25
	reportProgress = 1 << 10
)

// reportTx 在存在资产变更或新入组织主机时，为任务关联的每个组织记录一条 survey.reported（以最浅深度供下游区分根/派生作业）。
func (s *Service) reportTx(ctx context.Context, tx *journal.Tx, t Task, rep report) error {
	if len(rep.assets) == 0 && len(rep.joined) == 0 {
		return nil
	}
	jobs, err := s.store.activeSurveysTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	var orgs []int64
	byOrg := map[int64][]Survey{}
	for _, j := range jobs {
		if j.OrganizationID <= 0 {
			continue
		}
		if _, ok := byOrg[j.OrganizationID]; !ok {
			orgs = append(orgs, j.OrganizationID)
		}
		byOrg[j.OrganizationID] = append(byOrg[j.OrganizationID], j)
	}
	if len(orgs) == 0 {
		return nil
	}
	h, ok, err := s.assets.FindHostTx(ctx, tx, t.NetworkID, taskTarget(t))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the host %s of node task %d is not in network %d", taskTarget(t), t.ID, t.NetworkID)
	}
	assets := []map[string]any{}
	omitted := map[string]int{}
	shown := map[bool]int{}
	for _, a := range rep.assets {
		if shown[a.Created] >= reportItems {
			if a.Created {
				omitted["created"]++
			} else {
				omitted["updated"]++
			}
			continue
		}
		shown[a.Created]++
		assets = append(assets, map[string]any{"asset_id": a.ID, "kind": a.Kind, "label": a.Label, "protocol": a.Protocol, "created": a.Created})
	}
	for _, org := range orgs {
		mine := byOrg[org]
		hosts, hostsOmitted := []map[string]any{}, 0
		for _, j := range rep.joined {
			if j.organizationID != org {
				continue
			}
			if len(hosts) >= reportItems {
				hostsOmitted++
				continue
			}
			item := map[string]any{"host_id": j.hostID, "host": j.host, "method": j.method}
			if j.surveyID > 0 {
				item["survey_id"] = j.surveyID
			}
			hosts = append(hosts, item)
		}
		if len(assets) == 0 && len(omitted) == 0 && len(hosts) == 0 && hostsOmitted == 0 {
			continue
		}
		ids := make([]int64, len(mine))
		for i, j := range mine {
			ids[i] = j.ID
		}
		first := slices.MinFunc(mine, func(a, b Survey) int { return cmp.Compare(a.ID, b.ID) })
		shallowest := slices.MinFunc(mine, func(a, b Survey) int { return cmp.Compare(a.Depth, b.Depth) })
		d := map[string]any{
			"host_id": h.ID, "task_id": t.ID, "surveys": ids, "depth": shallowest.Depth, "observations": rep.observations,
			"derived": rep.derived, "assets": assets, "hosts": hosts,
		}
		if len(omitted) > 0 {
			d["assets_omitted"] = omitted
		}
		if hostsOmitted > 0 {
			d["hosts_omitted"] = hostsOmitted
		}
		if len(rep.progress) > 0 && len(rep.progress) <= reportProgress && json.Valid(rep.progress) {
			d["progress"] = rep.progress
		}
		tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindSurvey, EntityID: journal.ID(first.ID), Op: journal.OpReported, Actor: first.CreatedBy.Actor(), Detail: d})
	}
	return nil
}

// Run 驱动后台维护循环：按 sweepEvery 清理过期租约与孤儿任务，并按 routeEvery 或 RouteSoon 唤醒为需要选路的任务选路。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		s.routeQueued(ctx)
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("sweep survey tasks failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

// RouteSoon 触发后台循环立即重算排队任务的路线。
func (s *Service) RouteSoon() {
	s.routeNow.Store(true)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Sweep 回收过期租约任务，补结算已结束全部任务的作业，并清理孤儿在途任务。
func (s *Service) Sweep(ctx context.Context) error {
	requeued := 0
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		failed, n, err := s.store.expireTx(ctx, tx)
		if err != nil {
			return err
		}
		requeued = n
		for _, t := range failed {
			jobs, err := s.store.activeSurveysTx(ctx, tx, t.ID)
			if err != nil {
				return err
			}
			if _, err := s.failJobsTx(ctx, tx, jobs, t.Error, nil, nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if requeued > 0 {
		s.RouteSoon()
		s.queued.notify()
	}
	jobs, err := s.store.unsettled(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
			if j.Tasks.Failed == 0 {
				_, err := s.finishTx(ctx, tx, j, StatusSucceeded, "", j.CreatedBy.Actor(), nil)
				return err
			}
			reason := "a node task of the survey failed"
			tasks, err := s.store.queryTasks(ctx, tx, `EXISTS (SELECT 1 FROM survey_node_tasks l WHERE l.survey_id = $1 AND l.node_task_id = t.id) ORDER BY t.id`, j.ID)
			if err != nil {
				return err
			}
			for _, t := range tasks {
				if t.Status == StatusFailed && t.Error != "" {
					reason = t.Error
					break
				}
			}
			_, err = s.failJobsTx(ctx, tx, []Survey{j}, reason, nil, nil)
			return err
		}); err != nil {
			return err
		}
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		_, err := s.store.endStrayTasksTx(ctx, tx)
		return err
	})
}

// routeQueued 为非公网排队 ip 任务与 .onion 任务计算并写入路由（其他域名任务仅由目标平面驻场节点执行）。
func (s *Service) routeQueued(ctx context.Context) {
	if s.routes == nil || !s.routeMu.TryLock() {
		return
	}
	defer s.routeMu.Unlock()
	if !s.routeNow.Swap(false) && time.Since(s.routedAt) < routeEvery {
		return
	}
	s.routedAt = time.Now()
	targets, err := s.store.queuedRouteTargets(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("list networks of queued survey tasks", "err", err)
		}
		return
	}
	changed := false
	for _, rt := range targets {
		r, err := s.routes.Route(ctx, rt.organizationID, rt.networkID)
		if err != nil {
			slog.Warn("route survey tasks", "network_id", rt.networkID, "organization_id", rt.organizationID, "err", err)
			continue
		}
		if !r.Reachable {
			r = Route{}
		}
		n, err := s.store.routeNetwork(ctx, rt, r)
		if err != nil {
			slog.Warn("store the route of survey tasks", "network_id", rt.networkID, "organization_id", rt.organizationID, "err", err)
			continue
		}
		changed = changed || n > 0
	}
	if changed {
		s.queued.notify()
	}
}

func (s *Service) List(ctx context.Context, f Filter) (httpx.Page[Survey], error) {
	return s.store.List(ctx, f)
}

func (s *Service) Get(ctx context.Context, id int64) (Survey, error) { return s.store.Get(ctx, id) }

func (s *Service) Tasks(ctx context.Context, surveyID int64) ([]Task, error) {
	return s.store.Tasks(ctx, surveyID)
}

func (s *Service) Latest(ctx context.Context, organizationID int64, hostIDs []int64) (map[int64]Survey, error) {
	return s.store.Latest(ctx, organizationID, hostIDs)
}

func (s *Service) ActiveCount(ctx context.Context) (int64, error) { return s.store.ActiveCount(ctx) }

func (s *Service) RunningByOrganization(ctx context.Context) (map[int64]int64, error) {
	return s.store.RunningByOrganization(ctx)
}

func (s *Service) RunningByNode(ctx context.Context) (map[int64]int, error) {
	return s.store.RunningByNode(ctx)
}

type Host struct {
	ID         int64
	NetworkID  int64
	Key        string
	Addr       string
	IsIP       bool
	Edge       bool
	CDN        string
	SourceHost string
	Scanned    bool
	Probed     bool
}

func (h Host) bareAddr() string {
	if h.Addr != "" {
		return h.Addr
	}
	if _, tail, ok := strings.Cut(h.Key, "/"); ok {
		return tail
	}
	return h.Key
}

type HostRegister struct {
	NetworkID      int64
	Key            string
	SourceMethod   string
	SourceHostID   int64
	SourceSurveyID int64
}

type Exclusions interface {
	MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error)
	// MatchExclusionTx 同 MatchExclusion，缓存未命中时在调用方事务内读库。
	MatchExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, action, target string) (*rule.Exclusion, error)
	// ActiveExclusions 返回组织启用中的规则（含已过期的，由调用方过滤过期时间）。
	ActiveExclusions(ctx context.Context, orgID int64) ([]rule.Exclusion, error)
}

// Routes 为测绘任务提供仅由节点执行的选路方案与组织出网策略。
type Routes interface {
	// Route 返回到达平面 networkID 的路线；公网平面（1）仅供 .onion，经组织默认网桥的代理出口。
	Route(ctx context.Context, organizationID, networkID int64) (Route, error)
	// TunEgress 报告组织生效的默认网桥是否为 TUN 模式（组织 0 看全局默认）。
	TunEgress(ctx context.Context, organizationID int64) (bool, error)
}

// Route 描述到达目标平面的节点路线；EntryNodeID 为 0 时由目标平面驻场节点直接领取。
// Steps 为脱敏点链，Raw 为领取时内存传递的未脱敏点链。
type Route struct {
	Reachable        bool
	EntryNodeID      int64
	BridgeID         *int64
	BridgeGeneration int64
	Steps            json.RawMessage
	Raw              json.RawMessage
	Reason           string
}

// routeEvery 与 sweepEvery 控制 Run 后台循环的选路节流与巡检周期。
const (
	routeEvery = 15 * time.Second
	sweepEvery = 2 * time.Second
)

type signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (g *signal) wait() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch == nil {
		g.ch = make(chan struct{})
	}
	return g.ch
}

func (g *signal) notify() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch != nil {
		close(g.ch)
		g.ch = nil
	}
}

type RegisterItem struct {
	Target   string `json:"target" jsonschema:"One IP address or domain; a URL or host:port contributes its host, and a port written in it is always examined. Networks (CIDR) are not accepted"`
	OriginOf string `json:"origin_of,omitempty" jsonschema:"Only for an IP target: the domain whose real server (the origin behind a CDN or proxy) is this IP"`
	Remark   string `json:"remark,omitempty" jsonschema:"Free-text note kept on the organization host entry or survey, such as the evidence for this host: where and how it was found"`
}

type RegisterInput struct {
	OrganizationID int64
	NetworkID      int64
	SourceMethod   string
	SourceHostID   int64
	RegisterItem
}

type Registration struct {
	Host              Host
	Created           bool
	AlreadyRegistered bool
	Survey            *Survey
	Assets            int64
	Warning           string
}

// taskExclusions 计算任务关联的全部在途作业组织共有的 survey CIDR/IP 排除规则（无在途作业时取全局规则）。
func taskExclusions(ctx context.Context, store *store, exclusions Exclusions, taskID int64) ([]rule.Exclusion, error) {
	jobs, err := store.activeSurveys(ctx, taskID)
	if err != nil {
		return nil, err
	}
	orgSet := map[int64]bool{}
	var orgIDs []int64
	for _, j := range jobs {
		if !orgSet[j.OrganizationID] {
			orgSet[j.OrganizationID] = true
			orgIDs = append(orgIDs, j.OrganizationID)
		}
	}
	if len(orgIDs) == 0 {
		orgIDs = []int64{0}
	}

	now := time.Now()
	ipRulesOf := func(orgID int64) ([]rule.Exclusion, error) {
		all, err := exclusions.ActiveExclusions(ctx, orgID)
		if err != nil {
			return nil, err
		}
		var out []rule.Exclusion
		for _, r := range all {
			if (r.Kind != rule.ExclusionKindCIDR && r.Kind != rule.ExclusionKindIPRange) || !r.Stops(rule.ExclusionActionSurvey) {
				continue
			}
			if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
				continue
			}
			out = append(out, r)
		}
		return out, nil
	}

	first, err := ipRulesOf(orgIDs[0])
	if err != nil || len(orgIDs) == 1 || len(first) == 0 {
		return first, err
	}
	keep := make(map[string]rule.Exclusion, len(first))
	for _, r := range first {
		keep[r.Kind+":"+r.Pattern] = r
	}
	for _, oid := range orgIDs[1:] {
		next, err := ipRulesOf(oid)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool, len(next))
		for _, r := range next {
			k := r.Kind + ":" + r.Pattern
			seen[k] = true
			// 动作级别不一致时降级为 survey，保证其他组织的合法主机登记不受阻断。
			if cur, ok := keep[k]; ok && cur.Action != r.Action {
				cur.Action = rule.ExclusionActionSurvey
				keep[k] = cur
			}
		}
		for k := range keep {
			if !seen[k] {
				delete(keep, k)
			}
		}
		if len(keep) == 0 {
			return nil, nil
		}
	}
	out := make([]rule.Exclusion, 0, len(keep))
	for _, r := range first {
		if kept, ok := keep[r.Kind+":"+r.Pattern]; ok {
			out = append(out, kept)
		}
	}
	return out, nil
}

type observationTarget struct {
	IP       string `json:"ip"`
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
}

// checkObservation 校验上报观测归属任务目标主机及允许端口范围。
func checkObservation(t Task, i int, raw json.RawMessage) error {
	var o observationTarget
	if err := json.Unmarshal(raw, &o); err != nil {
		return invalidf("observation %d is not a JSON object: %v", i, err)
	}
	hostname := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o.Hostname)), ".")
	switch t.Kind {
	case nodeapi.KindIP:
		ip, err := netip.ParseAddr(strings.TrimSpace(o.IP))
		if err != nil || ip.Unmap().String() != t.Payload.IP {
			return invalidf("observation %d is for ip %q, the task targets %s", i, o.IP, t.Payload.IP)
		}
		if hostname != "" {
			return invalidf("observation %d names hostname %q; an ip task reports endpoints only", i, o.Hostname)
		}
		if len(t.Payload.Ports) > 0 && !slices.Contains(t.Payload.Ports, o.Port) {
			return invalidf("observation %d is for port %d, the task probes %v", i, o.Port, t.Payload.Ports)
		}
	case nodeapi.KindDomain:
		if hostname != t.Payload.Domain {
			return invalidf("observation %d is for hostname %q, the task surveys %s", i, o.Hostname, t.Payload.Domain)
		}
		if strings.TrimSpace(o.IP) != "" {
			if ip, err := netip.ParseAddr(strings.TrimSpace(o.IP)); err != nil || ip.Zone() != "" {
				return invalidf("observation %d has invalid serving ip %q", i, o.IP)
			}
		}
	default:
		return invalidf("unsupported task kind %q", t.Kind)
	}
	return nil
}

func sourceApex(src Host) string {
	if !src.IsIP {
		return Apex(src.bareAddr())
	}
	if src.SourceHost != "" {
		sh := src.SourceHost
		if _, tail, ok := strings.Cut(sh, "/"); ok {
			sh = tail
		}
		if d, err := ParseDomain(sh); err == nil {
			return Apex(d)
		}
	}
	return ""
}

func pickParentSurvey(jobs []Survey) *Survey {
	var best *Survey
	for i := range jobs {
		if best == nil || jobs[i].Depth < best.Depth {
			best = &jobs[i]
		}
	}
	return best
}
