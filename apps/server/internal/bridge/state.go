package bridge

import (
	"net"
	"sync"
)

type state struct {
	store    *store
	hub      *TunnelHub
	resolver Resolver

	poolMu sync.Mutex
	pool   map[int64]*pooledChain
	routes routeMemo

	gatewayMu sync.Mutex
	gateway   map[int64]map[net.Conn]struct{}

	proxyMu     sync.Mutex
	proxyFaults map[int64]proxyFault
}

func newState(store *store, hub *TunnelHub, resolver Resolver) *state {
	return &state{
		store:    store,
		hub:      hub,
		resolver: resolver,
		pool:     map[int64]*pooledChain{},
		routes:   routeMemo{ents: map[routeKey]routeEntry{}},
		gateway:  map[int64]map[net.Conn]struct{}{},

		proxyFaults: map[int64]proxyFault{},
	}
}

type gatewayConn struct {
	net.Conn
	once   sync.Once
	forget func()
}

func (c *gatewayConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.forget)
	return err
}

// CloseWrite 透传半关闭以配合代理中继。
func (c *gatewayConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

func (s *state) trackGateway(bridgeID int64, conn net.Conn) net.Conn {
	gc := &gatewayConn{Conn: conn}
	gc.forget = func() {
		s.gatewayMu.Lock()
		delete(s.gateway[bridgeID], gc)
		if len(s.gateway[bridgeID]) == 0 {
			delete(s.gateway, bridgeID)
		}
		s.gatewayMu.Unlock()
	}
	s.gatewayMu.Lock()
	if s.gateway[bridgeID] == nil {
		s.gateway[bridgeID] = map[net.Conn]struct{}{}
	}
	s.gateway[bridgeID][gc] = struct{}{}
	s.gatewayMu.Unlock()
	return gc
}

// closeGateway 断开外部网关中经网桥 bridgeID 拨出的全部活连接。
func (s *state) closeGateway(bridgeID int64) int {
	s.gatewayMu.Lock()
	conns := make([]net.Conn, 0, len(s.gateway[bridgeID]))
	for c := range s.gateway[bridgeID] {
		conns = append(conns, c)
	}
	s.gatewayMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	return len(conns)
}
