package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
)

type NodeState struct {
	ID        int64
	Name      string
	NetworkID int64
	Status    string
	Deleted   bool
	Online    bool
}

// ResourceInfo 为选路与跳板校验使用的资源元数据（不含明文口令）。
type ResourceInfo struct {
	ID             int64
	OrganizationID int64
	Kind           string
	Status         string
	Address        string
	HostKey        string
	HostID         int64
	NetworkID      int64
	Route          []Hop
	Label          string
}

// Directory 批量读取跨领域元数据（不含密钥）；UsableNetworks 定义作用域可用网络平面的唯一谓词（组织 0 仅含公网）。
type Directory interface {
	Networks(ctx context.Context, ids []int64) (map[int64]NetworkInfo, error)
	UsableNetworks(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error)
	Nodes(ctx context.Context, ids []int64) (map[int64]NodeState, error)
	Resources(ctx context.Context, ids []int64) (map[int64]ResourceInfo, error)
	HostPlanes(ctx context.Context, hostIDs []int64) (map[int64][]int64, error)
}

// Topology 提供选路所需的跨领域只读拓扑（不含密钥）。
type Topology interface {
	Hosts(ctx context.Context, ids []int64) (map[int64]HostInfo, error)
	HostInNetwork(ctx context.Context, networkID int64, addr string) (*HostInfo, error)
	// HostsByAddress 返回公网与组织私网中匹配 addr 的主机，公网在前。
	HostsByAddress(ctx context.Context, orgID int64, addr string) ([]HostInfo, error)
	VisibleNetworks(ctx context.Context, orgID int64) ([]NetworkInfo, error)
	AllNodes(ctx context.Context) (map[int64]NodeState, error)
	// SSHLogins 返回组织全部有效 SSH 资源（不分页），按编号升序。
	SSHLogins(ctx context.Context, orgID int64) ([]ResourceInfo, error)
}

type Exclusions interface {
	MatchExclusion(ctx context.Context, organizationID int64, action, target string) (*rule.Exclusion, error)
}

// Facts 在反向隧道状态变化时推送进程内控制台通知。
type Facts interface {
	BridgesChanged(organizationID int64)
}

type Ports struct {
	Directory  Directory
	Topology   Topology
	Exclusions Exclusions
	Facts      Facts
}

// Service 管理网桥与单资源覆盖路由的读写，事务流水记录及进程内路由缓存，连接池与网关连接回收。
type Service struct {
	*state
	journal     *journal.Writer
	dir         Directory
	topo        Topology
	exclusions  Exclusions
	facts       Facts
	gatewayAddr string
	// AllowLoopbackExit 仅用于测试放行直连回环目标。
	AllowLoopbackExit bool

	listening atomic.Bool
}

// NewService 构造网桥服务并初始化节点反向隧道枢纽；gatewayAddr 为空时关闭外部网关监听。
func NewService(db *sql.DB, w *journal.Writer, resolver Resolver, gatewayAddr string, p Ports) *Service {
	if w == nil || resolver == nil || p.Directory == nil || p.Topology == nil || p.Exclusions == nil || p.Facts == nil {
		panic("bridge.NewService: the journal writer, resolver and every port are required")
	}
	s := &Service{
		state: newState(newStore(db), NewTunnelHub(), resolver), journal: w, dir: p.Directory, topo: p.Topology, exclusions: p.Exclusions,
		facts: p.Facts, gatewayAddr: strings.TrimSpace(gatewayAddr),
	}
	s.hub.SetOnDisconnect(func(nodeID int64) {
		s.closePooled(func(pc *pooledChain) bool { return pc.nodeID == nodeID })
	})
	s.hub.Watch(func(nodeID int64) { go s.tunnelChanged(nodeID) })
	return s
}

func operatorOnly(msg string) error { return InvalidError{Msg: msg, Key: "bridge.operatorOnly"} }

func entry(b Bridge, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: b.OrganizationID, Kind: journal.KindBridge, EntityID: journal.ID(b.ID), Op: op, Actor: actor, Detail: detail}
}

func recordCleared(tx *journal.Tx, actor journal.Actor, orgID int64, ids []int64, cause string) {
	for _, id := range ids {
		tx.Record(journal.Entry{OrganizationID: orgID, Kind: journal.KindBridge, EntityID: journal.ID(id), Op: journal.OpUpdated, Actor: actor,
			Detail: map[string]any{"fields": map[string]any{"is_default": map[string]any{"from": true, "to": false}}, "default_changed": true, "cause": cause}})
	}
}

// Create 创建网桥并在设为默认时同事务清除同作用域既有默认标记。
// 非操作员仅可创建组织网桥（强制 Expose=false，禁止设默认与严格模式），且首跳受本地/元数据地址防护（checkFirstHop）。
func (s *Service) Create(ctx context.Context, actor journal.Actor, in CreateInput) (Bridge, error) {
	if !actor.Operator() {
		switch {
		case in.OrganizationID <= 0:
			return Bridge{}, operatorOnly("only an operator can create a global bridge")
		case in.IsDefault || in.Strict:
			return Bridge{}, operatorOnly("only an operator can set a bridge as the default or make it strict")
		}
		in.Expose = false
	}
	if in.OrganizationID < 0 {
		return Bridge{}, invalidf("organization_id must be >= 0")
	}
	name, err := NormalizeName(in.Name)
	if err != nil {
		return Bridge{}, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	hops, err := ValidateHops(in.Hops)
	if err != nil {
		return Bridge{}, err
	}
	if err := s.validateRefs(ctx, in.OrganizationID, hops); err != nil {
		return Bridge{}, err
	}
	if err := s.checkFirstHop(ctx, actor, hops); err != nil {
		return Bridge{}, err
	}
	var id int64
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var cleared []int64
		if in.IsDefault {
			if cleared, err = clearDefaultTx(ctx, tx, in.OrganizationID, 0); err != nil {
				return err
			}
		}
		if id, err = insertTx(ctx, tx, row{OrganizationID: in.OrganizationID,
			Name: name, Hops: hops, IsDefault: in.IsDefault, Strict: in.Strict, Expose: in.Expose, Enabled: enabled,
			Remark: strings.TrimSpace(in.Remark)}); err != nil {
			return err
		}
		detail := map[string]any{"name": name, "is_default": in.IsDefault}
		if in.IsDefault {
			detail["default_changed"] = true
		}
		tx.Record(journal.Entry{OrganizationID: in.OrganizationID, Kind: journal.KindBridge, EntityID: journal.ID(id), Op: journal.OpCreated, Actor: actor,
			Detail: detail})
		recordCleared(tx, actor, in.OrganizationID, cleared, journal.ID(id))
		return nil
	})
	if err != nil {
		return Bridge{}, err
	}
	s.routes.invalidate()
	return s.Get(ctx, 0, id)
}

// checkFirstHop 阻断非操作员写入的首跳（代理或 SSH 资源，由本机直拨）指向宿主机回环，局部或云元数据地址；节点首跳经远端出网。
// 全部点链写入口（网桥创建与更新，资源覆盖路由）共用；拨号期由 dialer.OpenChain 对首跳域名单次解析防 DNS 重绑定。
func (s *Service) checkFirstHop(ctx context.Context, actor journal.Actor, hops []Hop) error {
	if actor.Operator() || len(hops) == 0 {
		return nil
	}
	var host string
	switch h := hops[0]; h.Kind {
	case HopProxy:
		u, err := dialer.ValidateProxyURL(h.ProxyURL)
		if err != nil {
			return hopsInvalidf("hop 0: %v", err)
		}
		host = u.Hostname()
	case HopResource:
		got, err := s.dir.Resources(ctx, []int64{h.ResourceID})
		if err != nil {
			return err
		}
		r := got[h.ResourceID]
		raw := h.Address
		if raw == "" {
			raw = r.Address
		}
		if host, _, _ = dialer.ResourceAddress(dialer.HopSSH, raw, r.HostKey); strings.Contains(host, "/") {
			return nil // 非公网平面主机键，不在本机网络平面
		}
	default:
		return nil
	}
	if _, err := dialer.CheckLocalHost(ctx, host, dialer.SafeLocalOptions{}); err != nil {
		return InvalidError{Msg: fmt.Sprintf("hop 0 host blocked: %v", err), Key: "bridge.firstHopBlocked"}
	}
	return nil
}

// Update 在事务内加行锁按字段补丁更新网桥（作用域不可变更）。
// 无字段变化时跳过写入与流水；任意变更均递增代次，其中跳链或状态变化额外标记 route_changed。
func (s *Service) Update(ctx context.Context, actor journal.Actor, id int64, in UpdateInput) (Bridge, error) {
	if !actor.Operator() && (in.IsDefault != nil || in.Strict != nil || in.Expose != nil) {
		return Bridge{}, operatorOnly("only an operator can change is_default, strict or expose")
	}
	cur, err := s.store.GetRaw(ctx, id)
	if err != nil {
		return Bridge{}, err
	}
	if in.Hops != nil {
		next, err := applyUpdate(cur, in)
		if err != nil {
			return Bridge{}, err
		}
		if err := s.validateRefs(ctx, cur.OrganizationID, next.Hops); err != nil {
			return Bridge{}, err
		}
		if err := s.checkFirstHop(ctx, actor, next.Hops); err != nil {
			return Bridge{}, err
		}
	}
	var before, after Bridge
	var fields map[string]any
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		locked, err := lockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		next, err := applyUpdate(locked, in)
		if err != nil {
			return err
		}
		if fields = diffBridge(locked, next); len(fields) == 0 {
			return nil
		}
		before, after = locked, next
		var cleared []int64
		if next.IsDefault && !locked.IsDefault {
			if cleared, err = clearDefaultTx(ctx, tx, locked.OrganizationID, id); err != nil {
				return err
			}
		}
		if err := updateTx(ctx, tx, locked, next); err != nil {
			return err
		}
		tx.Record(entry(locked, journal.OpUpdated, actor, map[string]any{"fields": fields, "route_changed": routeChanged(fields),
			"default_changed": fields["is_default"] != nil}))
		recordCleared(tx, actor, locked.OrganizationID, cleared, journal.ID(id))
		return nil
	})
	if err != nil {
		return Bridge{}, err
	}
	if len(fields) > 0 {
		s.routes.invalidate()
		if routeChanged(fields) {
			s.evictPooled(id)
		}
		if (before.Expose && !after.Expose) || (before.Enabled && !after.Enabled) {
			s.closeGateway(id)
		}
	}
	return s.Get(ctx, 0, id)
}

func routeChanged(fields map[string]any) bool {
	return fields["hops"] != nil || fields["enabled"] != nil
}

func applyUpdate(cur Bridge, in UpdateInput) (Bridge, error) {
	next := cur
	next.Hops = cloneHops(cur.Hops)
	if in.Name != nil {
		name, err := NormalizeName(*in.Name)
		if err != nil {
			return Bridge{}, err
		}
		next.Name = name
	}
	if in.Hops != nil {
		hops, err := ValidateHops(preserveMaskedProxySecrets(cur.Hops, *in.Hops))
		if err != nil {
			return Bridge{}, err
		}
		next.Hops = hops
	}
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.IsDefault != nil {
		next.IsDefault = *in.IsDefault
	}
	if in.Strict != nil {
		next.Strict = *in.Strict
	}
	if in.Expose != nil {
		next.Expose = *in.Expose
	}
	if in.Remark != nil {
		next.Remark = strings.TrimSpace(*in.Remark)
	}
	return next, nil
}

// diffBridge 生成字段差异供流水记录；hops 仅记录变更标记与跳数，避免代理口令落入流水。
func diffBridge(cur, next Bridge) map[string]any {
	out := map[string]any{}
	add := func(k string, from, to any) { out[k] = map[string]any{"from": from, "to": to} }
	if cur.Name != next.Name {
		add("name", cur.Name, next.Name)
	}
	if !sameHops(cur.Hops, next.Hops) {
		out["hops"] = map[string]any{"changed": true, "count": len(next.Hops)}
	}
	if cur.IsDefault != next.IsDefault {
		add("is_default", cur.IsDefault, next.IsDefault)
	}
	if cur.Strict != next.Strict {
		add("strict", cur.Strict, next.Strict)
	}
	if cur.Expose != next.Expose {
		add("expose", cur.Expose, next.Expose)
	}
	if cur.Enabled != next.Enabled {
		add("enabled", cur.Enabled, next.Enabled)
	}
	if cur.Remark != next.Remark {
		out["remark"] = map[string]any{"changed": true}
	}
	return out
}

// Delete 软删网桥以保留历史引用名称；orgID > 0 时限定组织归属，默认网桥仅操作员可删。
func (s *Service) Delete(ctx context.Context, actor journal.Actor, orgID, id int64) error {
	cur, err := s.store.GetRaw(ctx, id)
	if err != nil {
		return err
	}
	if orgID > 0 && cur.OrganizationID != orgID {
		return notFoundf("bridge %d not found in organization %d", id, orgID)
	}
	if !actor.Operator() && cur.IsDefault {
		return operatorOnly(fmt.Sprintf("bridge %q is the default bridge; only an operator can delete it", cur.Name))
	}
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		return s.deleteTx(ctx, tx, actor, cur, "")
	})
	if err != nil {
		return err
	}
	s.afterRemoval(cur.ID)
	return nil
}

func (s *Service) deleteTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, b Bridge, cause string) error {
	if err := softDeleteTx(ctx, tx, b.ID); err != nil {
		return err
	}
	detail := map[string]any{}
	if b.IsDefault {
		detail["default_changed"] = true
	}
	if cause != "" {
		detail["cause"] = cause
	}
	tx.Record(entry(b, journal.OpDeleted, actor, detail))
	return nil
}

func (s *Service) afterRemoval(ids ...int64) {
	s.routes.invalidate()
	for _, id := range ids {
		s.evictPooled(id)
		s.closeGateway(id)
	}
}

// RotateToken 轮换外部网关令牌（代次加一）并断开该网桥的外部网关活连接。
func (s *Service) RotateToken(ctx context.Context, actor journal.Actor, id int64) (TokenView, error) {
	var b Bridge
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE bridges SET auth_token = $2, generation = generation + 1 WHERE id = $1 AND deleted_at IS NULL`, id, newAuthToken())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return notFoundf("bridge %d not found", id)
		}
		if b, err = getTx(ctx, tx, id); err != nil {
			return err
		}
		tx.Record(entry(b, journal.OpTokenRotated, actor, nil))
		return nil
	})
	if err != nil {
		return TokenView{}, err
	}
	s.routes.invalidate()
	s.closeGateway(id)
	return tokenView(b, s.gatewayAddr), nil
}

// GetToken 返回外部网关令牌与接入地址，并记录 bridge.token_read 审计流水。
func (s *Service) GetToken(ctx context.Context, actor journal.Actor, id int64) (TokenView, error) {
	b, err := s.store.GetRaw(ctx, id)
	if err != nil {
		return TokenView{}, err
	}
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		tx.Record(entry(b, journal.OpTokenRead, actor, nil))
		return nil
	}); err != nil {
		return TokenView{}, err
	}
	return tokenView(b, s.gatewayAddr), nil
}

// Test 校验网桥跳板链连通性与入口代理握手（停用网桥亦可测试），并在指定 target 时先校验排除规则；tor 为真时经它查询 Tor 项目的接口，
// 出口不是 Tor 按失败返回。记录 bridge.tested 审计流水。
func (s *Service) Test(ctx context.Context, actor journal.Actor, orgID, id int64, target string, tor bool) (TestResult, error) {
	b, err := s.store.GetRaw(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	if orgID > 0 && b.OrganizationID != 0 && b.OrganizationID != orgID {
		return TestResult{}, notFoundf("bridge %d not found in organization %d", id, orgID)
	}
	target = strings.TrimSpace(target)
	res := TestResult{BridgeID: b.ID, Target: target, ExitKind: b.ExitKind()}
	scope := orgID
	if scope == 0 {
		scope = b.OrganizationID
	}
	var refused error
	if !actor.Operator() {
		refused = s.checkNamed(ctx, scope, b)
	}
	if refused == nil && target != "" {
		host := target
		if h, _, err := net.SplitHostPort(target); err == nil {
			host = h
		}
		m, err := s.exclusions.MatchExclusion(ctx, scope, rule.ExclusionActionAll, strings.Trim(host, "[]"))
		switch {
		case err != nil:
			refused = fmt.Errorf("read the exclusions of organization %d: %w", scope, err)
		case m != nil:
			refused = organization.Excluded(target, *m)
		}
	}
	if refused != nil {
		res.Error = refused.Error()
	} else {
		res = s.runTest(ctx, b, target, tor)
	}
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		tx.Record(entry(b, journal.OpTested, actor, map[string]any{"target": target, "ok": res.OK, "error": res.Error}))
		return nil
	}); err != nil {
		return TestResult{}, err
	}
	if refused != nil {
		return TestResult{}, refused
	}
	return res, nil
}

func (s *Service) runTest(ctx context.Context, b Bridge, target string, tor bool) TestResult {
	started := time.Now()
	res := TestResult{BridgeID: b.ID, Target: target, ExitKind: b.ExitKind()}
	tctx, cancel := context.WithTimeout(ctx, dialer.ProxyConnectTimeout)
	defer cancel()
	err := s.entryUsable(tctx, b)
	if err == nil {
		err = s.checkProxy(tctx, b)
		if ctx.Err() == nil {
			s.noteProxy(b, err)
		}
	}
	var chain *dialer.Chain
	if err == nil {
		chain, err = s.openChain(tctx, b)
	}
	if err == nil {
		defer chain.Close()
		if target != "" {
			var conn net.Conn
			if conn, err = chain.DialContext(tctx, "tcp", target); err == nil {
				_ = conn.Close()
			}
		}
		if err == nil && tor {
			if res.Tor, err = torExit(tctx, chain.DialContext); err == nil && !res.Tor.IsTor {
				err = fmt.Errorf("the exit %s is not a Tor exit", res.Tor.IP)
			}
		}
	}
	res.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.OK = true
	return res
}

// NodeMoved 在节点变更，吊销或删除后失效选路缓存并关闭经该节点的复用链。
func (s *Service) NodeMoved(_ context.Context, nodeID int64) error {
	s.routes.invalidate()
	s.closePooled(func(pc *pooledChain) bool { return pc.nodeID == nodeID })
	return nil
}

const orgBridges = `organization_id = $1 AND deleted_at IS NULL`

// OrganizationDeletingTx 在组织删除事务内物理删除该组织全部网桥行（含软删行），并为存活网桥记录 bridge.deleted。
// 借用该组织资源作跳的全局网桥予以保留并计入 unavailable_global_bridges；提交后由 CloseOrganizationPool 回收复用链。
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, actor journal.Actor) (map[string]int64, error) {
	if orgID <= 0 {
		return nil, nil
	}
	ids, err := int64s(tx.QueryContext(ctx, `SELECT id FROM bridges WHERE `+orgBridges+` ORDER BY id FOR UPDATE`, orgID))
	if err != nil {
		return nil, err
	}
	borrowing, err := s.borrowingGlobalBridges(ctx, tx, orgID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bridges WHERE organization_id = $1`, orgID); err != nil {
		return nil, err
	}
	for _, id := range ids {
		tx.Record(journal.Entry{OrganizationID: orgID, Kind: journal.KindBridge, EntityID: journal.ID(id), Op: journal.OpDeleted, Actor: actor,
			Detail: map[string]any{"cause": "organization"}})
	}
	return map[string]int64{"bridges": int64(len(ids)), "unavailable_global_bridges": int64(len(borrowing))}, nil
}

type BorrowingBridge struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

// OrganizationDeletionPreview 以与 OrganizationDeletingTx 一致的谓词只读预览待删网桥及受影响的全局网桥。
func (s *Service) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	if orgID <= 0 {
		return nil, nil, nil
	}
	var n int64
	if err := s.store.db.QueryRowContext(ctx, `SELECT count(*) FROM bridges WHERE `+orgBridges, orgID).Scan(&n); err != nil {
		return nil, nil, err
	}
	borrowing, err := s.borrowingGlobalBridges(ctx, s.store.db, orgID)
	if err != nil {
		return nil, nil, err
	}
	return map[string]int64{"bridges": n, "unavailable_global_bridges": int64(len(borrowing))},
		map[string]any{"unavailable_global_bridges": borrowing}, nil
}

func (s *Service) borrowingGlobalBridges(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, orgID int64) ([]BorrowingBridge, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT b.id, b.name, b.is_default, (h->>'resource_id')::bigint
		FROM bridges b, jsonb_array_elements(b.hops) h
		WHERE b.organization_id = 0 AND b.deleted_at IS NULL AND h->>'kind' = 'resource'
		ORDER BY b.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type hop struct {
		bridge   BorrowingBridge
		resource int64
	}
	var hops []hop
	var resourceIDs []int64
	for rows.Next() {
		var h hop
		if err := rows.Scan(&h.bridge.ID, &h.bridge.Name, &h.bridge.IsDefault, &h.resource); err != nil {
			return nil, err
		}
		hops, resourceIDs = append(hops, h), append(resourceIDs, h.resource)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil || len(hops) == 0 {
		return []BorrowingBridge{}, err
	}
	resources, err := s.dir.Resources(ctx, resourceIDs)
	if err != nil {
		return nil, err
	}
	out := []BorrowingBridge{}
	for _, h := range hops {
		if c, ok := resources[h.resource]; ok && c.OrganizationID == orgID && (len(out) == 0 || out[len(out)-1].ID != h.bridge.ID) {
			out = append(out, h.bridge)
		}
	}
	return out, nil
}

// CloseOrganizationPool 在组织删除后失效选路缓存，并关闭该组织网桥以及引用已删除资源的全局网桥复用链。
func (s *Service) CloseOrganizationPool(ctx context.Context, orgID int64) (int, error) {
	s.routes.invalidate()
	n := s.closePooled(func(pc *pooledChain) bool { return pc.orgID == orgID })
	s.poolMu.Lock()
	var ids []int64
	for _, pc := range s.pool {
		ids = append(ids, pc.resourceIDs...)
	}
	s.poolMu.Unlock()
	if len(ids) == 0 {
		return n, nil
	}
	live, err := s.dir.Resources(ctx, ids)
	if err != nil {
		return n, err
	}
	return n + s.closePooled(func(pc *pooledChain) bool {
		return slices.ContainsFunc(pc.resourceIDs, func(id int64) bool { _, ok := live[id]; return !ok })
	}), nil
}

func (s *Service) RoutedResources(ctx context.Context, organizationID int64) ([]int64, error) {
	return s.store.routedResources(ctx, organizationID)
}

// ResourceRoutes 批量返回已脱敏的单资源覆盖路由。
func (s *Service) ResourceRoutes(ctx context.Context, ids []int64) (map[int64][]Hop, error) {
	raw, err := s.store.resourceRoutesRaw(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]Hop, len(raw))
	for id, hops := range raw {
		out[id] = RedactHops(hops)
	}
	return out, nil
}

func (s *Service) resourceTarget(ctx context.Context, scope, resourceID int64) (ResourceInfo, error) {
	if resourceID <= 0 {
		return ResourceInfo{}, notFoundf("resource %d not found", resourceID)
	}
	got, err := s.dir.Resources(ctx, []int64{resourceID})
	if err != nil {
		return ResourceInfo{}, err
	}
	r, ok := got[resourceID]
	if !ok || (scope > 0 && r.OrganizationID != scope) {
		return ResourceInfo{}, notFoundf("resource %d not found", resourceID)
	}
	return r, nil
}

func (s *Service) validateResourceRoute(ctx context.Context, orgID, self int64, hops []Hop) ([]Hop, error) {
	out, err := ValidateHops(hops)
	if err != nil {
		return nil, err
	}
	if self > 0 && slices.ContainsFunc(out, func(h Hop) bool { return h.Kind == HopResource && h.ResourceID == self }) {
		return nil, InvalidError{Msg: fmt.Sprintf("the route of resource %d cannot pass through the resource itself", self), Key: "bridge.routeThroughItself"}
	}
	return out, s.validateRefs(ctx, orgID, out)
}

func (s *Service) saveResourceRoute(ctx context.Context, actor journal.Actor, orgID, resourceID int64, hops []Hop) error {
	raw, err := json.Marshal(hops)
	if err != nil {
		return err
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var curRaw []byte
		err := tx.QueryRowContext(ctx, `SELECT hops FROM resource_routes WHERE resource_id = $1 FOR UPDATE`, resourceID).Scan(&curRaw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			var cur []Hop
			if json.Unmarshal(curRaw, &cur) == nil && slices.Equal(cur, hops) {
				return nil
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO resource_routes (resource_id, organization_id, hops)
			VALUES ($1, $2, $3::jsonb)
			ON CONFLICT (resource_id) DO UPDATE SET hops = EXCLUDED.hops`, resourceID, orgID, string(raw)); err != nil {
			return err
		}
		tx.Record(journal.Entry{
			OrganizationID: orgID,
			Kind:           journal.KindResource,
			EntityID:       journal.ID(resourceID),
			Op:             journal.OpUpdated,
			Actor:          actor,
			Detail:         map[string]any{"fields": []string{"route"}},
		})
		return nil
	})
}

// PinResourceRoute 为资源设置单资源覆盖路由，返回脱敏后的规范化点链。
func (s *Service) PinResourceRoute(ctx context.Context, actor journal.Actor, scope, resourceID int64, hops []Hop) ([]Hop, error) {
	res, err := s.resourceTarget(ctx, scope, resourceID)
	if err != nil {
		return nil, err
	}
	out, err := s.validateResourceRoute(ctx, res.OrganizationID, resourceID, hops)
	if err != nil {
		return nil, err
	}
	if err := s.checkFirstHop(ctx, actor, out); err != nil {
		return nil, err
	}
	if err := s.saveResourceRoute(ctx, actor, res.OrganizationID, resourceID, out); err != nil {
		return nil, err
	}
	return RedactHops(out), nil
}

// CopyBridgeToResource 复制存活网桥当前点链（含原始代理口令）作为资源的独立覆盖路由副本，返回脱敏后的点链。
func (s *Service) CopyBridgeToResource(ctx context.Context, actor journal.Actor, scope, resourceID, bridgeID int64) ([]Hop, error) {
	res, err := s.resourceTarget(ctx, scope, resourceID)
	if err != nil {
		return nil, err
	}
	b, err := s.store.GetRaw(ctx, bridgeID)
	if err != nil {
		return nil, err
	}
	if b.OrganizationID != 0 && b.OrganizationID != res.OrganizationID {
		return nil, notFoundf("bridge %d is not a bridge of organization %d or a global one", bridgeID, res.OrganizationID)
	}
	out, err := s.validateResourceRoute(ctx, res.OrganizationID, resourceID, b.Hops)
	if err != nil {
		return nil, err
	}
	if err := s.saveResourceRoute(ctx, actor, res.OrganizationID, resourceID, out); err != nil {
		return nil, err
	}
	return RedactHops(out), nil
}

// ClearResourceRoute 清除资源的覆盖路由；未配置时为空操作。
func (s *Service) ClearResourceRoute(ctx context.Context, actor journal.Actor, scope, resourceID int64) error {
	res, err := s.resourceTarget(ctx, scope, resourceID)
	if err != nil {
		return err
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var orgID int64
		err := tx.QueryRowContext(ctx, `DELETE FROM resource_routes WHERE resource_id = $1 RETURNING organization_id`, resourceID).Scan(&orgID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tx.Record(journal.Entry{
			OrganizationID: res.OrganizationID,
			Kind:           journal.KindResource,
			EntityID:       journal.ID(resourceID),
			Op:             journal.OpUpdated,
			Actor:          actor,
			Detail:         map[string]any{"fields": []string{"route"}, "route_cleared": true},
		})
		return nil
	})
}

// RebindResourceTx 在资源归并事务内将 bridges 与 resource_routes 中对 fromID 的引用改写为 toID 并剪环。
// 若 toID 无覆盖路由则继承改写后的 fromID 路由；若改写后指向自身则清除并记 route_cleared。
func (s *Service) RebindResourceTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromID, toID int64) error {
	if fromID <= 0 || toID <= 0 || fromID == toID {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT b.id, b.organization_id, b.deleted_at IS NULL, b.hops FROM bridges b
		WHERE b.hops @> jsonb_build_array(jsonb_build_object('kind', 'resource', 'resource_id', $1::bigint))
		ORDER BY b.id FOR UPDATE`, fromID)
	if err != nil {
		return err
	}
	type found struct {
		b    Bridge
		live bool
	}
	var list []found
	for rows.Next() {
		var f found
		var raw []byte
		if err := rows.Scan(&f.b.ID, &f.b.OrganizationID, &f.live, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &f.b.Hops); err != nil {
			rows.Close()
			return err
		}
		list = append(list, f)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, f := range list {
		hops := rebindHops(f.b.Hops, fromID, toID)
		raw, err := json.Marshal(hops)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE bridges SET hops = $2::jsonb, generation = generation + (deleted_at IS NULL)::int WHERE id = $1`,
			f.b.ID, string(raw)); err != nil {
			return err
		}
		if f.live {
			tx.Record(entry(f.b, journal.OpUpdated, actor, map[string]any{
				"fields":        map[string]any{"hops": map[string]any{"changed": true, "count": len(hops)}},
				"route_changed": true, "default_changed": false, "cause": "merge"}))
		}
	}
	return s.rebindResourceRoutesTx(ctx, tx, actor, fromID, toID)
}

func hopsPassThroughResource(hops []Hop, id int64) bool {
	return slices.ContainsFunc(hops, func(h Hop) bool { return h.Kind == HopResource && h.ResourceID == id })
}

func (s *Service) rebindResourceRoutesTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromID, toID int64) error {
	pairRows, err := tx.QueryContext(ctx, `
		SELECT resource_id, organization_id, hops FROM resource_routes
		WHERE resource_id IN ($1, $2) ORDER BY resource_id FOR UPDATE`, fromID, toID)
	if err != nil {
		return err
	}
	type rrRow struct {
		resID, orgID int64
		hops         []Hop
	}
	var dropRR, keepRR *rrRow
	for pairRows.Next() {
		var r rrRow
		var raw []byte
		if err := pairRows.Scan(&r.resID, &r.orgID, &raw); err != nil {
			pairRows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &r.hops); err != nil {
			pairRows.Close()
			return err
		}
		if r.resID == fromID {
			cp := r
			dropRR = &cp
		} else if r.resID == toID {
			cp := r
			keepRR = &cp
		}
	}
	if err := errors.Join(pairRows.Err(), pairRows.Close()); err != nil {
		return err
	}
	if dropRR != nil {
		if keepRR == nil && !hopsPassThroughResource(dropRR.hops, toID) {
			inherited := rebindHops(dropRR.hops, fromID, toID)
			if !hopsPassThroughResource(inherited, toID) {
				raw, err := json.Marshal(inherited)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO resource_routes (resource_id, organization_id, hops) VALUES ($1, $2, $3::jsonb)`,
					toID, dropRR.orgID, string(raw)); err != nil {
					return err
				}
				tx.Record(journal.Entry{
					OrganizationID: dropRR.orgID,
					Kind:           journal.KindResource,
					EntityID:       journal.ID(toID),
					Op:             journal.OpUpdated,
					Actor:          actor,
					Detail:         map[string]any{"fields": []string{"route"}, "merged_resource": fromID},
				})
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM resource_routes WHERE resource_id = $1`, fromID); err != nil {
			return err
		}
	}

	refRows, err := tx.QueryContext(ctx, `
		SELECT resource_id, organization_id, hops FROM resource_routes
		WHERE hops @> jsonb_build_array(jsonb_build_object('kind', 'resource', 'resource_id', $1::bigint))
		ORDER BY resource_id FOR UPDATE`, fromID)
	if err != nil {
		return err
	}
	var refs []rrRow
	var refIDs []int64
	for refRows.Next() {
		var r rrRow
		var raw []byte
		if err := refRows.Scan(&r.resID, &r.orgID, &raw); err != nil {
			refRows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &r.hops); err != nil {
			refRows.Close()
			return err
		}
		refs = append(refs, r)
		refIDs = append(refIDs, r.resID)
	}
	if err := errors.Join(refRows.Err(), refRows.Close()); err != nil {
		return err
	}
	if len(refs) == 0 {
		return nil
	}
	live, err := s.dir.Resources(ctx, refIDs)
	if err != nil {
		return err
	}
	for _, r := range refs {
		cleared := r.resID == toID
		if cleared {
			if _, err := tx.ExecContext(ctx, `DELETE FROM resource_routes WHERE resource_id = $1`, r.resID); err != nil {
				return err
			}
		} else {
			hops := rebindHops(r.hops, fromID, toID)
			raw, err := json.Marshal(hops)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE resource_routes SET hops = $2::jsonb WHERE resource_id = $1`, r.resID, string(raw)); err != nil {
				return err
			}
		}
		if _, ok := live[r.resID]; !ok {
			continue
		}
		detail := map[string]any{"fields": []string{"route"}, "merged_resource": fromID}
		if cleared {
			detail["route_cleared"] = true
		}
		tx.Record(journal.Entry{
			OrganizationID: r.orgID,
			Kind:           journal.KindResource,
			EntityID:       journal.ID(r.resID),
			Op:             journal.OpUpdated,
			Actor:          actor,
			Detail:         detail,
		})
	}
	return nil
}

// rebindHops 将 hops 中的资源跳 from 替换为 to，并在同一资源重复出现时裁去中间环路。
func rebindHops(hops []Hop, from, to int64) []Hop {
	out := cloneHops(hops)
	for i := range out {
		if out[i].Kind == HopResource && out[i].ResourceID == from {
			out[i].ResourceID = to
		}
	}
	for i := 0; i < len(out); i++ {
		if out[i].Kind != HopResource {
			continue
		}
		for j := len(out) - 1; j > i; j-- {
			if out[j].Kind == HopResource && out[j].ResourceID == out[i].ResourceID {
				out = append(out[:i+1], out[j+1:]...)
				break
			}
		}
	}
	return out
}

// validateRefs 校验组织存在性，节点跳状态及平面归属（UsableNetworks），以及 SSH 资源跳归属。
func (s *Service) validateRefs(ctx context.Context, orgID int64, hops []Hop) error {
	if orgID > 0 {
		ok, err := s.resolver.OrganizationExists(ctx, orgID)
		if err != nil {
			return err
		}
		if !ok {
			return notFoundf("organization %d not found", orgID)
		}
	}
	var nodeIDs, resourceIDs []int64
	for _, h := range hops {
		switch h.Kind {
		case HopNode:
			nodeIDs = append(nodeIDs, h.NodeID)
		case HopResource:
			resourceIDs = append(resourceIDs, h.ResourceID)
		}
	}
	nodes, err := s.dir.Nodes(ctx, nodeIDs)
	if err != nil {
		return err
	}
	var planes []int64
	for _, n := range nodes {
		planes = append(planes, max(n.NetworkID, 1))
	}
	usable, err := s.dir.UsableNetworks(ctx, orgID, planes)
	if err != nil {
		return err
	}
	resources, err := s.dir.Resources(ctx, resourceIDs)
	if err != nil {
		return err
	}
	for i, h := range hops {
		switch h.Kind {
		case HopNode:
			n, ok := nodes[h.NodeID]
			switch {
			case !ok || n.Deleted:
				return hopsInvalidf("hop %d: node %d not found", i, h.NodeID)
			case n.Status != "active":
				return hopsInvalidf("hop %d: node %q is revoked", i, n.Name)
			case !usable[max(n.NetworkID, 1)] && orgID == 0:
				return hopsInvalidf("hop %d: private-network node %q cannot be used in a global bridge", i, n.Name)
			case !usable[max(n.NetworkID, 1)]:
				return hopsInvalidf("hop %d: node %q stands on a network organization %d cannot use", i, n.Name, orgID)
			}
		case HopResource:
			c, ok := resources[h.ResourceID]
			switch {
			case !ok:
				return hopsInvalidf("hop %d: resource %d not found", i, h.ResourceID)
			case !dialer.ResourceServesHop(dialer.HopSSH, c.Kind):
				return hopsInvalidf("hop %d: resource %d has kind %q (only ssh resources are supported as bridge hops)", i, h.ResourceID, c.Kind)
			case orgID > 0 && c.OrganizationID != orgID:
				return hopsInvalidf("hop %d: resource %d does not belong to organization %d", i, h.ResourceID, orgID)
			}
		}
	}
	return nil
}

// entryUsable 在拨号前校验节点首跳处于活跃状态且位于网桥作用域可用平面（结果入选路缓存，失败关闭）。
func (s *Service) entryUsable(ctx context.Context, b Bridge) error {
	if len(b.Hops) == 0 || b.Hops[0].Kind != HopNode {
		return nil
	}
	nodeID := b.Hops[0].NodeID
	k := routeKey{orgID: b.OrganizationID, ref: "\x00node:" + strconv.FormatInt(nodeID, 10)}
	e, gen, hit := s.routes.get(k)
	ok := e.ok
	if !hit {
		nodes, err := s.dir.Nodes(ctx, []int64{nodeID})
		if err != nil {
			return err
		}
		if n, found := nodes[nodeID]; found && !n.Deleted && n.Status == "active" {
			usable, err := s.dir.UsableNetworks(ctx, b.OrganizationID, []int64{max(n.NetworkID, 1)})
			if err != nil {
				return err
			}
			ok = usable[max(n.NetworkID, 1)]
		}
		s.routes.put(gen, k, Bridge{}, ok)
	}
	if !ok {
		why := "stands on a network the bridge's scope cannot use"
		nodes, err := s.dir.Nodes(ctx, []int64{nodeID})
		if err != nil {
			return err
		}
		switch n, found := nodes[nodeID]; {
		case !found || n.Deleted:
			why = "no longer exists"
		case n.Status != "active":
			why = "is " + n.Status
		}
		return UnavailableError{Msg: fmt.Sprintf("bridge %q starts at node %d, which %s", b.Name, nodeID, why)}
	}
	return nil
}

func (s *Service) tunnelChanged(nodeID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	orgs, err := int64s(s.store.db.QueryContext(ctx, `
		SELECT DISTINCT organization_id FROM bridges
		WHERE deleted_at IS NULL AND hops->0->>'kind' = 'node' AND (hops->0->>'node_id')::bigint = $1`, nodeID))
	if err != nil {
		slog.Warn("list the bridges of a node tunnel failed", "node_id", nodeID, "err", err)
		return
	}
	for _, org := range orgs {
		s.facts.BridgesChanged(org)
	}
}
