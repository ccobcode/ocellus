package bridge

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ccobcode/ocellus/internal/dialer"
)

const (
	pooledChainIdleTTL = 10 * time.Minute
	// routeMemoTTL bounds how long a memoized route lookup outlives a bridge change made outside this Service's mutators.
	routeMemoTTL = 10 * time.Second
)

type pooledChain struct {
	orgID       int64
	nodeID      int64
	resourceIDs []int64
	updatedAt   time.Time
	chain       *dialer.Chain
	// active and lastUsed are guarded by poolMu.
	active   int
	lastUsed time.Time
}

func (s *state) closePooled(match func(*pooledChain) bool) int {
	var stale []*dialer.Chain
	s.poolMu.Lock()
	for id, pc := range s.pool {
		if match(pc) {
			stale = append(stale, pc.chain)
			delete(s.pool, id)
		}
	}
	s.poolMu.Unlock()
	for _, ch := range stale {
		_ = ch.Close()
	}
	return len(stale)
}

func (s *state) sweepIdle(maxIdle time.Duration) int {
	cutoff := time.Now().Add(-maxIdle)
	return s.closePooled(func(pc *pooledChain) bool { return pc.active == 0 && pc.lastUsed.Before(cutoff) })
}

func (s *state) evictPooled(bridgeID int64) {
	s.poolMu.Lock()
	pc := s.pool[bridgeID]
	delete(s.pool, bridgeID)
	s.poolMu.Unlock()
	if pc != nil {
		_ = pc.chain.Close()
	}
}

func tokenView(b Bridge, gatewayAddr string) TokenView {
	user := b.ExternalUser()
	tv := TokenView{
		BridgeID:    b.ID,
		Name:        b.Name,
		Expose:      b.Expose,
		GatewayAddr: gatewayAddr,
		GatewayUser: user,
		AuthToken:   b.authToken,
	}
	if gatewayAddr != "" {
		host := gatewayAddr
		if h, p, err := net.SplitHostPort(gatewayAddr); err == nil {
			if h == "" || h == "0.0.0.0" || h == "::" {
				h = "127.0.0.1"
			}
			host = net.JoinHostPort(h, p)
		}
		tv.SOCKS5URL = (&url.URL{Scheme: "socks5h", User: url.UserPassword(user, b.authToken), Host: host}).String()
		tv.HTTPURL = (&url.URL{Scheme: "http", User: url.UserPassword(user, b.authToken), Host: host}).String()
	}
	return tv
}

// lookup resolves ref as an ID or name within orgID first, then global (0).
func (s *state) lookup(ctx context.Context, orgID int64, ref string) (Bridge, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Bridge{}, invalidf("bridge reference is empty")
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		b, err := s.store.GetRaw(ctx, id)
		if err != nil {
			return Bridge{}, err
		}
		if orgID > 0 && b.OrganizationID != 0 && b.OrganizationID != orgID {
			return Bridge{}, notFoundf("bridge %d not found in organization %d", id, orgID)
		}
		return b, nil
	}
	b, err := s.store.GetByNameRaw(ctx, orgID, ref)
	// Only a missing organization bridge falls through to the global one: a failed read must not pick another exit.
	if orgID > 0 && errors.As(err, new(NotFoundError)) {
		if gb, gerr := s.store.GetByNameRaw(ctx, 0, ref); !errors.As(gerr, new(NotFoundError)) {
			return gb, gerr
		}
	}
	return b, err
}

type routeKey struct {
	orgID int64
	named bool
	ref   string
}

type routeEntry struct {
	b       Bridge
	ok      bool
	expires time.Time
}

// routeMemo caches bridge lookups for proxied container connections; Service mutators invalidate it
// via gen, and routeMemoTTL bounds staleness from out-of-band DB changes.
type routeMemo struct {
	mu   sync.Mutex
	gen  uint64
	ents map[routeKey]routeEntry
}

func (m *routeMemo) get(k routeKey) (routeEntry, uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.ents[k]
	return e, m.gen, ok && time.Now().Before(e.expires)
}

// put records a lookup result only if no invalidation occurred since gen was read.
func (m *routeMemo) put(gen uint64, k routeKey, b Bridge, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen == m.gen {
		m.ents[k] = routeEntry{b: b, ok: ok, expires: time.Now().Add(routeMemoTTL)}
	}
}

func (m *routeMemo) invalidate() {
	m.mu.Lock()
	m.gen++
	clear(m.ents)
	m.mu.Unlock()
}

func (s *state) resolveEnabled(ctx context.Context, orgID int64, ref string) (Bridge, error) {
	k := routeKey{orgID: orgID, named: true, ref: strings.ToLower(strings.TrimSpace(ref))}
	e, gen, hit := s.routes.get(k)
	b := e.b
	if !hit {
		var err error
		if b, err = s.lookup(ctx, orgID, ref); err != nil {
			return Bridge{}, err
		}
		s.routes.put(gen, k, b, true)
	}
	if !b.Enabled {
		return Bridge{}, UnavailableError{Msg: fmt.Sprintf("bridge %q is disabled", b.Name)}
	}
	return b, nil
}

func (s *state) dialBridge(ctx context.Context, b Bridge, network, addr string) (net.Conn, error) {
	// Stateless chains (node/proxy only) are opened per dial.
	if !hasResourceHop(b.Hops) {
		chain, err := s.openChain(ctx, b)
		if err != nil {
			return nil, err
		}
		defer chain.Close()
		return chain.DialContext(ctx, network, addr)
	}

	pc, err := s.getOrOpenPooled(ctx, b)
	if err != nil {
		return nil, err
	}
	conn, err := s.dialPooled(ctx, pc, network, addr)
	if err == nil || ctx.Err() != nil || targetRefused(err) {
		return conn, err
	}
	// Evict the broken pooled SSH transport and retry once.
	s.evictChain(b.ID, pc)
	fresh, ferr := s.getOrOpenPooled(ctx, b)
	if ferr != nil {
		return nil, err
	}
	return s.dialPooled(ctx, fresh, network, addr)
}

// targetRefused reports a far-end SSH channel open rejection, leaving the pooled transport healthy.
func targetRefused(err error) bool {
	var refused *ssh.OpenChannelError
	return errors.As(err, &refused)
}

func hasResourceHop(hops []Hop) bool {
	for _, h := range hops {
		if h.Kind == HopResource {
			return true
		}
	}
	return false
}

// getOrOpenPooled returns a reusable pooled chain for b with one active use acquired (released by dialPooled).
func (s *state) getOrOpenPooled(ctx context.Context, b Bridge) (*pooledChain, error) {
	s.poolMu.Lock()
	if pc := s.reusable(b, time.Now()); pc != nil {
		pc.active++
		s.poolMu.Unlock()
		return pc, nil
	}
	s.poolMu.Unlock()

	chain, err := s.openChain(ctx, b)
	if err != nil {
		return nil, err
	}
	fresh := &pooledChain{orgID: b.OrganizationID, updatedAt: b.UpdatedAt, chain: chain}
	if b.Hops[0].Kind == HopNode {
		fresh.nodeID = b.Hops[0].NodeID
	}
	for _, h := range b.Hops {
		if h.Kind == HopResource && h.ResourceID > 0 {
			fresh.resourceIDs = append(fresh.resourceIDs, h.ResourceID)
		}
	}
	return s.adopt(b, fresh), nil
}

// reusable requires poolMu.
func (s *state) reusable(b Bridge, now time.Time) *pooledChain {
	pc := s.pool[b.ID]
	if pc == nil || pc.updatedAt.Before(b.UpdatedAt) || (pc.active == 0 && now.Sub(pc.lastUsed) > pooledChainIdleTTL) {
		return nil
	}
	return pc
}

// adopt installs fresh with one active use, or reuses a concurrent chain and closes fresh.
func (s *state) adopt(b Bridge, fresh *pooledChain) *pooledChain {
	now := time.Now()
	s.poolMu.Lock()
	if pc := s.reusable(b, now); pc != nil {
		pc.active++
		pc.lastUsed = now
		s.poolMu.Unlock()
		_ = fresh.chain.Close()
		return pc
	}
	prev := s.pool[b.ID]
	fresh.active, fresh.lastUsed = 1, now
	s.pool[b.ID] = fresh
	s.poolMu.Unlock()
	if prev != nil {
		_ = prev.chain.Close()
	}
	return fresh
}

func (s *state) dialPooled(ctx context.Context, pc *pooledChain, network, addr string) (net.Conn, error) {
	conn, err := pc.chain.DialContext(ctx, network, addr)
	if err != nil {
		s.release(pc)
		return nil, err
	}
	return &pooledConn{Conn: conn, release: func() { s.release(pc) }}, nil
}

func (s *state) release(pc *pooledChain) {
	s.poolMu.Lock()
	pc.active--
	pc.lastUsed = time.Now()
	s.poolMu.Unlock()
}

// evictChain removes and closes pc only if it is still the current entry for bridgeID.
func (s *state) evictChain(bridgeID int64, pc *pooledChain) {
	s.poolMu.Lock()
	cur := s.pool[bridgeID] == pc
	if cur {
		delete(s.pool, bridgeID)
	}
	s.poolMu.Unlock()
	if cur {
		_ = pc.chain.Close()
	}
}

type pooledConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *pooledConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// CloseWrite propagates half-close to the underlying connection (such as an SSH channel) for proxy relays.
func (c *pooledConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

func (s *state) openChain(ctx context.Context, b Bridge) (*dialer.Chain, error) {
	dhops, err := s.resolveDialerHops(ctx, b)
	if err != nil {
		return nil, err
	}
	return dialer.OpenChain(ctx, dhops, dialer.OpenOptions{NodeDial: s.hub.DialNode})
}

func (s *state) resolveDialerHops(ctx context.Context, b Bridge) ([]dialer.Hop, error) {
	out := make([]dialer.Hop, 0, len(b.Hops))
	for _, h := range b.Hops {
		switch h.Kind {
		case HopNode:
			if !s.hub.Connected(h.NodeID) {
				return nil, UnavailableError{Msg: fmt.Sprintf("node %d reverse tunnel is not connected", h.NodeID)}
			}
			out = append(out, dialer.Hop{Kind: dialer.HopNode, NodeID: h.NodeID, Label: fmt.Sprintf("node:%d", h.NodeID)})
		case HopResource:
			resource, err := s.resolver.GetSSHResource(ctx, h.ResourceID)
			if err != nil {
				return nil, fmt.Errorf("resolve SSH resource %d: %w", h.ResourceID, err)
			}
			addr := resourceHopAddress(h, resource)
			if addr == "" {
				return nil, invalidf("resource %d has no target address", h.ResourceID)
			}
			out = append(out, dialer.Hop{
				Kind:    dialer.HopSSH,
				Label:   resource.Label,
				Address: addr,
				Candidates: []dialer.SSHCandidate{{
					ID:       resource.ID,
					Address:  addr,
					Username: resource.Username,
					Password: resource.Password,
					Extra:    resource.Extra,
				}},
			})
		case HopProxy:
			out = append(out, dialer.Hop{
				Kind:     dialer.HopProxy,
				Label:    dialer.RedactProxyURL(h.ProxyURL),
				ProxyURL: h.ProxyURL,
			})
		}
	}
	return out, nil
}

func resourceHopAddress(h Hop, resource SSHResourceInfo) string {
	switch {
	case h.Address != "":
		return h.Address
	case resource.Address != "":
		return resource.Address
	}
	return resource.HostKey
}

func (s *state) authenticateExternal(ctx context.Context, user, pass string) (Bridge, error) {
	user = strings.TrimSpace(user)
	if user == "" || pass == "" {
		return Bridge{}, dialer.ErrProxyAuthRequired
	}
	b, err := s.lookupExternalUser(ctx, user)
	if err != nil {
		return Bridge{}, dialer.ErrProxyAuthRequired
	}
	// 先验令牌再验状态，未持令牌者无法探知网桥是否存在或已停用。
	if b.authToken == "" || subtle.ConstantTimeCompare([]byte(pass), []byte(b.authToken)) != 1 {
		return Bridge{}, dialer.ErrProxyAuthRequired
	}
	if !b.Enabled || !b.Expose {
		return Bridge{}, dialer.ErrProxyForbidden
	}
	return b, nil
}

func (s *state) lookupExternalUser(ctx context.Context, user string) (Bridge, error) {
	if rest, ok := strings.CutPrefix(user, "b."); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id <= 0 {
			return Bridge{}, notFoundf("invalid bridge id")
		}
		return s.store.GetRaw(ctx, id)
	}
	if rest, ok := strings.CutPrefix(user, "bridge:"); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id <= 0 {
			return Bridge{}, notFoundf("invalid bridge id")
		}
		return s.store.GetRaw(ctx, id)
	}
	sep := "."
	if strings.Contains(user, "/") {
		sep = "/"
	}
	orgPart, namePart, ok := strings.Cut(user, sep)
	if !ok || namePart == "" {
		return Bridge{}, notFoundf("invalid bridge user format")
	}
	orgID, err := strconv.ParseInt(orgPart, 10, 64)
	if err != nil || orgID < 0 {
		return Bridge{}, notFoundf("invalid org id in bridge user")
	}
	return s.store.GetByNameRaw(ctx, orgID, namePart)
}
