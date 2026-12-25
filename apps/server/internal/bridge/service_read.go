package bridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func (s *Service) List(ctx context.Context, f Filter) (httpx.Page[Bridge], error) {
	page, err := s.store.List(ctx, f)
	if err != nil {
		return httpx.Page[Bridge]{}, err
	}
	page.Items, err = s.present(ctx, page.Items)
	return page, err
}

// Get 返回脱敏后的网桥视图；orgID > 0 时限定匹配该组织或全局网桥。
func (s *Service) Get(ctx context.Context, orgID, id int64) (Bridge, error) {
	b, err := s.store.GetRaw(ctx, id)
	if err != nil {
		return Bridge{}, err
	}
	if orgID > 0 && b.OrganizationID != 0 && b.OrganizationID != orgID {
		return Bridge{}, notFoundf("bridge %d not found in organization %d", id, orgID)
	}
	return s.presentOne(ctx, b)
}

// Find 按编号或名称查找 orgID 可见的网桥（名称优先匹配本组织，其次全局）。
func (s *Service) Find(ctx context.Context, orgID int64, ref string) (Bridge, error) {
	b, err := s.lookup(ctx, orgID, ref)
	if err != nil {
		return Bridge{}, err
	}
	return s.presentOne(ctx, b)
}

// GetRaw 返回未脱敏的存活网桥（含代理口令与 auth_token），仅用于内部选路与拨号。
func (s *Service) GetRaw(ctx context.Context, id int64) (Bridge, error) {
	return s.store.GetRaw(ctx, id)
}

// ListForOrg 返回 orgID 可用的全部存活网桥（含停用行），按本组织默认，全局默认，本组织，全局，编号排序。
func (s *Service) ListForOrg(ctx context.Context, orgID int64) ([]Bridge, error) {
	rows, err := s.store.db.QueryContext(ctx, `
		SELECT `+bridgeCols+` FROM bridges b
		WHERE b.deleted_at IS NULL AND b.organization_id IN ($1, 0)
		ORDER BY (b.organization_id = $1 AND b.is_default) DESC, (b.organization_id = 0 AND b.is_default) DESC,
			(b.organization_id = $1) DESC, b.id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bridge{}
	for rows.Next() {
		b, err := scanBridge(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Effective 返回作用域的生效默认网桥（本组织默认优先于全局默认，均不论启停状态）。
func (s *Service) Effective(ctx context.Context, orgID int64) (EffectiveView, error) {
	view := EffectiveView{OrganizationID: orgID}
	g, gok, err := s.store.defaultRaw(ctx, 0)
	if err != nil {
		return EffectiveView{}, err
	}
	if gok {
		p, err := s.presentOne(ctx, g)
		if err != nil {
			return EffectiveView{}, err
		}
		view.Global = &p
	}
	view.Effective = view.Global
	if orgID > 0 {
		view.Inherited = true
		c, ok, err := s.store.defaultRaw(ctx, orgID)
		if err != nil {
			return EffectiveView{}, err
		}
		if ok {
			p, err := s.presentOne(ctx, c)
			if err != nil {
				return EffectiveView{}, err
			}
			view.Custom, view.Effective, view.Inherited = &p, &p, false
		}
	}
	return view, nil
}

// Names 批量返回网桥名称（含已软删行）。
func (s *Service) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, name FROM bridges WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, ids)
}

func (s *Service) Health(ctx context.Context) Health {
	h := Health{ListenAddr: s.gatewayAddr, Listening: s.listening.Load(), ConnectedNodes: s.hub.Count()}
	if enabled, exposed, err := s.store.Counts(ctx); err == nil {
		h.EnabledBridges, h.ExposedBridges = enabled, exposed
	}
	return h
}

func (s *Service) Hub() *TunnelHub { return s.hub }

func (s *Service) presentOne(ctx context.Context, b Bridge) (Bridge, error) {
	out, err := s.present(ctx, []Bridge{b})
	if err != nil {
		return Bridge{}, err
	}
	return out[0], nil
}

// present 批量填充网桥的 Reach，Ready 与未就绪原因，实际资源跳地址并脱敏代理口令。
func (s *Service) present(ctx context.Context, items []Bridge) ([]Bridge, error) {
	chains := make([][]Hop, len(items))
	for i, b := range items {
		chains[i] = b.Hops
	}
	nodes, resources, err := s.pointFacts(ctx, chains...)
	if err != nil {
		return nil, err
	}
	var hostIDs []int64
	for _, b := range items {
		if len(b.Hops) > 0 && b.Hops[len(b.Hops)-1].Kind == HopResource {
			if c, ok := resources[b.Hops[len(b.Hops)-1].ResourceID]; ok && c.HostID > 0 {
				hostIDs = append(hostIDs, c.HostID)
			}
		}
	}
	planes, err := s.dir.HostPlanes(ctx, hostIDs)
	if err != nil {
		return nil, err
	}
	rawReach := make(map[int64][]int64, len(items))
	checkPlanes := map[int64][]int64{}
	for _, b := range items {
		if len(b.Hops) == 0 {
			continue
		}
		if b.Hops[0].Kind == HopNode {
			if n, ok := nodes[b.Hops[0].NodeID]; ok {
				checkPlanes[b.OrganizationID] = append(checkPlanes[b.OrganizationID], max(n.NetworkID, PublicNetworkID))
			}
		}
		r, _ := tailReach(b.Hops, nodes, readFacts(resources, planes))
		rawReach[b.ID] = r
		checkPlanes[b.OrganizationID] = append(checkPlanes[b.OrganizationID], r...)
	}
	usable := map[int64]map[int64]bool{}
	for org, ids := range checkPlanes {
		if usable[org], err = s.dir.UsableNetworks(ctx, org, ids); err != nil {
			return nil, err
		}
	}
	out := make([]Bridge, len(items))
	for i, b := range items {
		u := usable[b.OrganizationID]
		r := slices.DeleteFunc(slices.Clone(rawReach[b.ID]), func(p int64) bool { return !u[p] })
		if r == nil {
			r = []int64{}
		}
		b.Reach = r
		if b.Enabled {
			if b.Problem = chainProblem(b.what(), b.Hops, nodes, resources, u); b.Problem == "" {
				b.Problem = s.proxyProblem(b)
			}
		}
		b.Ready = b.Enabled && b.Problem == ""
		b.Hops = RedactHops(b.Hops)
		b.GatewayUser = b.ExternalUser()
		for j := range b.Hops {
			h := &b.Hops[j]
			switch h.Kind {
			case HopResource:
				if c, ok := resources[h.ResourceID]; ok {
					h.Address = resourceHopAddress(*h, SSHResourceInfo{Address: c.Address, HostKey: c.HostKey})
				}
			case HopProxy:
				if h.Label == "" {
					h.Label = h.ProxyURL
				}
			}
		}
		out[i] = b
	}
	return out, nil
}

func (st *store) defaultRaw(ctx context.Context, orgID int64) (Bridge, bool, error) {
	b, err := scanBridge(st.db.QueryRowContext(ctx, `
		SELECT `+bridgeCols+` FROM bridges b WHERE b.organization_id = $1 AND b.is_default AND b.deleted_at IS NULL LIMIT 1`, orgID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Bridge{}, false, nil
	}
	return b, err == nil, err
}

func (s *Service) effectiveDefault(ctx context.Context, orgID int64) (Bridge, bool, error) {
	k := routeKey{orgID: orgID, ref: failClosedDefault}
	e, gen, hit := s.routes.get(k)
	if hit {
		return e.b, e.ok, nil
	}
	b, ok, err := s.store.defaultRaw(ctx, orgID)
	if err == nil && !ok && orgID > 0 {
		b, ok, err = s.store.defaultRaw(ctx, 0)
	}
	if err != nil {
		return Bridge{}, false, err
	}
	s.routes.put(gen, k, b, ok)
	return b, ok, nil
}

const failClosedDefault = "\x00default"

// DialForOrg 经指定网桥或组织生效默认网桥拨号；默认网桥遵循失败关闭，仅当组织与全局均未配置默认网桥时经 SafeLocalDial 直连。
func (s *Service) DialForOrg(ctx context.Context, orgID int64, bridgeRef, network, addr string) (net.Conn, error) {
	if ref := strings.TrimSpace(bridgeRef); ref != "" {
		b, err := s.resolveNamed(ctx, orgID, ref)
		if err != nil {
			return nil, err
		}
		return s.dialUsable(ctx, b, network, addr)
	}
	b, ok, err := s.effectiveDefault(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if !ok {
		base := (&net.Dialer{Timeout: dialer.DefaultConnectTimeout, KeepAlive: 30 * time.Second}).DialContext
		return dialer.SafeLocalDial(base, dialer.SafeLocalOptions{AllowLoopback: s.AllowLoopbackExit})(ctx, network, addr)
	}
	if !b.Enabled {
		return nil, UnavailableError{Msg: fmt.Sprintf("default bridge %q is disabled: outbound traffic is blocked until it is enabled or no longer the default", b.Name)}
	}
	return s.dialUsable(ctx, b, network, addr)
}

func (s *Service) dialUsable(ctx context.Context, b Bridge, network, addr string) (net.Conn, error) {
	if err := s.entryUsable(ctx, b); err != nil {
		return nil, err
	}
	return s.dialBridge(ctx, b, network, addr)
}

// OrgPolicy 返回组织容器的出网策略；读取失败时返回错误，调用方须拒绝执行，不得按无默认网桥直连。
func (s *Service) OrgPolicy(ctx context.Context, orgID int64) (Policy, error) {
	b, ok, err := s.effectiveDefault(ctx, orgID)
	if err != nil || !ok {
		return Policy{}, err
	}
	return Policy{HasDefault: true, Strict: b.Strict}, nil
}

func (s *Service) resolveNamed(ctx context.Context, orgID int64, ref string) (Bridge, error) {
	b, err := s.resolveEnabled(ctx, orgID, ref)
	if err != nil {
		return Bridge{}, err
	}
	return b, s.checkNamed(ctx, orgID, b)
}

// FindNamed 按编号或名称查找组织可点名的网桥（见 checkNamed），含停用的；返回的点链未脱敏，仅限进程内使用。
func (s *Service) FindNamed(ctx context.Context, orgID int64, ref string) (Bridge, error) {
	b, err := s.lookup(ctx, orgID, ref)
	if err != nil {
		return Bridge{}, err
	}
	return b, s.checkNamed(ctx, orgID, b)
}

// checkNamed 校验组织内可否点名网桥 b（库中的原始记录）：默认网桥为严格隔离时公网出口只走默认网桥，其他网桥须通向私网平面
// （宿主机的 local 平面不算）且不另开公网连接（见 withinStrict）。结果入选路缓存，读取失败时拒绝。
func (s *Service) checkNamed(ctx context.Context, orgID int64, b Bridge) error {
	d, ok, err := s.effectiveDefault(ctx, orgID)
	if err != nil || !ok || !d.Strict || d.ID == b.ID {
		return err
	}
	k := routeKey{orgID: orgID, ref: fmt.Sprintf("\x00within:%d:%d", b.ID, b.Generation)}
	e, gen, hit := s.routes.get(k)
	within := e.ok
	if !hit {
		if within, err = s.staysWithin(ctx, orgID, d, b); err != nil {
			return err
		}
		s.routes.put(gen, k, Bridge{}, within)
	}
	if !within {
		return InvalidError{
			Msg: fmt.Sprintf("default bridge %q is strict: bridge %q must lead to a private network of the organization, and either start with the hops of the default bridge or enter from a private network (a node on it, or an SSH resource at a private IP)",
				d.Name, b.Name),
			Key:  "bridge.strictExit",
			Args: map[string]any{"name": b.Name, "default": d.Name},
		}
	}
	return nil
}

func (s *Service) staysWithin(ctx context.Context, orgID int64, strict, b Bridge) (bool, error) {
	if len(b.Hops) == 0 {
		return false, nil
	}
	nodes, err := s.dir.Nodes(ctx, []int64{b.Hops[0].NodeID})
	if err != nil {
		return false, err
	}
	resources, err := s.dir.Resources(ctx, []int64{b.Hops[0].ResourceID})
	if err != nil || !withinStrict(b.Hops, strict.Hops, nodes, resources) {
		return false, err
	}
	reach, err := s.Reach(ctx, []Bridge{b})
	if err != nil {
		return false, err
	}
	if reach, err = s.ReachWithin(ctx, orgID, reach); err != nil {
		return false, err
	}
	nets, err := s.dir.Networks(ctx, reach[b.ID])
	if err != nil {
		return false, err
	}
	for _, n := range nets {
		if n.Kind == "private" {
			return true, nil
		}
	}
	return false, nil
}

// EvictResource 在 SSH 资源 resourceID 变更后关闭引用它的复用链并清空选路缓存。
func (s *Service) EvictResource(resourceID int64) {
	if resourceID > 0 {
		s.routes.invalidate()
		s.closePooled(func(pc *pooledChain) bool { return slices.Contains(pc.resourceIDs, resourceID) })
	}
}

func (s *Service) CloseAllPooled() { s.closePooled(func(*pooledChain) bool { return true }) }

// RunPoolJanitor 每分钟回收闲置的复用链，并检测启用网桥的入口代理是否应答（启动时先检测一次）。
func (s *Service) RunPoolJanitor(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	s.checkProxies(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.sweepIdle(pooledChainIdleTTL)
			s.checkProxies(ctx)
		}
	}
}

// ServeContainerConn 处理容器经 bridge-relay 转发的代理连接：空用户名走组织默认网桥，非空按网桥名选路。
func (s *Service) ServeContainerConn(ctx context.Context, orgID int64, conn net.Conn) {
	srv := &dialer.ProxyServer{
		Route: func(rctx context.Context, user, _ string) (dialer.DialFunc, error) {
			name := strings.TrimSpace(user)
			if name == "" {
				return func(dctx context.Context, network, addr string) (net.Conn, error) {
					return s.DialForOrg(dctx, orgID, "", network, addr)
				}, nil
			}
			b, err := s.resolveNamed(rctx, orgID, name)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", dialer.ErrProxyForbidden, err)
			}
			return func(dctx context.Context, network, addr string) (net.Conn, error) {
				return s.dialUsable(dctx, b, network, addr)
			}, nil
		},
	}
	srv.ServeConn(ctx, conn)
}

// ServeExternal 提供单端口 HTTP CONNECT / SOCKS5 外部网关，仅放行启用且外露的网桥并追踪活连接以便即时回收。
func (s *Service) ServeExternal(ctx context.Context, ln net.Listener) error {
	s.listening.Store(true)
	defer s.listening.Store(false)
	srv := &dialer.ProxyServer{
		RequireAuth: true,
		Route: func(rctx context.Context, user, pass string) (dialer.DialFunc, error) {
			b, err := s.authenticateExternal(rctx, user, pass)
			if err != nil {
				return nil, err
			}
			return func(dctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := s.dialUsable(dctx, b, network, addr)
				if err != nil {
					return nil, err
				}
				return s.trackGateway(b.ID, conn), nil
			}, nil
		},
	}
	return srv.Serve(ctx, ln)
}

func (s *Service) StartGateway(ctx context.Context) error {
	if s.gatewayAddr == "" {
		return nil
	}
	ln, err := net.Listen("tcp", s.gatewayAddr)
	if err != nil {
		return fmt.Errorf("listen bridge gateway on %s: %w", s.gatewayAddr, err)
	}
	slog.Info("bridge gateway listening", "addr", ln.Addr().String())
	go func() {
		if err := s.ServeExternal(ctx, ln); err != nil && ctx.Err() == nil {
			slog.Warn("bridge gateway stopped with error", "err", err)
		}
	}()
	return nil
}
