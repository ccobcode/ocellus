package bridge

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/ccobcode/ocellus/internal/dialer"
)

// TunnelHub tracks live reverse tunnels initiated by ocellus-node instances.
type TunnelHub struct {
	mu           sync.RWMutex
	tunnels      map[int64]*dialer.TunnelClient
	onDisconnect func(nodeID int64)
	watchers     []func(nodeID int64)
}

func NewTunnelHub() *TunnelHub {
	return &TunnelHub{tunnels: map[int64]*dialer.TunnelClient{}}
}

func (h *TunnelHub) SetOnDisconnect(fn func(nodeID int64)) {
	h.mu.Lock()
	h.onDisconnect = fn
	h.mu.Unlock()
}

// Watch registers fn, invoked outside the hub lock on tunnel connect or disconnect.
func (h *TunnelHub) Watch(fn func(nodeID int64)) {
	h.mu.Lock()
	h.watchers = append(h.watchers, fn)
	h.mu.Unlock()
}

func (h *TunnelHub) notify(nodeID int64) {
	h.mu.RLock()
	ws := append([]func(int64){}, h.watchers...)
	h.mu.RUnlock()
	for _, fn := range ws {
		fn(nodeID)
	}
}

// Register binds client to nodeID (closing any prior tunnel) and returns an idempotent cleanup
// that only unregisters if client is still current.
func (h *TunnelHub) Register(nodeID int64, client *dialer.TunnelClient) func() {
	h.mu.Lock()
	prev := h.tunnels[nodeID]
	h.tunnels[nodeID] = client
	h.mu.Unlock()

	if prev != nil && prev != client {
		_ = prev.Close()
	}
	h.notify(nodeID)

	var once sync.Once
	return func() {
		once.Do(func() {
			var cb func(int64)
			h.mu.Lock()
			current := h.tunnels[nodeID] == client
			if current {
				delete(h.tunnels, nodeID)
				cb = h.onDisconnect
			}
			h.mu.Unlock()
			_ = client.Close()
			if cb != nil {
				cb(nodeID)
			}
			if current {
				h.notify(nodeID)
			}
		})
	}
}

func (h *TunnelHub) Disconnect(nodeID int64) {
	h.mu.Lock()
	cur := h.tunnels[nodeID]
	delete(h.tunnels, nodeID)
	cb := h.onDisconnect
	h.mu.Unlock()

	if cur != nil {
		_ = cur.Close()
	}
	if cb != nil {
		cb(nodeID)
	}
	if cur != nil {
		h.notify(nodeID)
	}
}

func (h *TunnelHub) Connected(nodeID int64) bool {
	h.mu.RLock()
	cur := h.tunnels[nodeID]
	h.mu.RUnlock()
	return cur != nil && !cur.IsClosed()
}

func (h *TunnelHub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, c := range h.tunnels {
		if !c.IsClosed() {
			n++
		}
	}
	return n
}

func (h *TunnelHub) DialNode(ctx context.Context, nodeID int64, network, addr string) (net.Conn, error) {
	h.mu.RLock()
	cur := h.tunnels[nodeID]
	h.mu.RUnlock()
	if cur == nil || cur.IsClosed() {
		return nil, UnavailableError{Msg: fmt.Sprintf("node %d reverse tunnel is not connected", nodeID)}
	}
	return cur.DialContext(ctx, network, addr)
}
