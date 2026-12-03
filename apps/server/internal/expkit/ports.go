package expkit

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"sort"
	"strconv"
	"sync"

	"github.com/ccobcode/ocellus/internal/docker"
)

const (
	ephemeralPortFirst = 49152
	ephemeralPortCount = 65536 - ephemeralPortFirst
)

// portAllocator 管理 OOB 回调端口: 固定端口按 protocol/port 互斥排队, 临时端口探测宿主空闲后预占.
type portAllocator struct {
	mu    sync.Mutex
	fixed map[string]chan struct{}
	inUse map[string]bool
	probe func(proto string, port int) bool
}

func newPortAllocator() *portAllocator {
	return &portAllocator{
		fixed: map[string]chan struct{}{},
		inUse: map[string]bool{},
		probe: probePortAvailable,
	}
}

func probePortAvailable(proto string, port int) bool {
	addr := ":" + strconv.Itoa(port)
	switch proto {
	case "tcp":
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	case "udp":
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return false
		}
		_ = pc.Close()
		return true
	default:
		return false
	}
}

func portKey(proto string, port int) string {
	return proto + "/" + strconv.Itoa(port)
}

func (a *portAllocator) fixedLock(key string) chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch, ok := a.fixed[key]
	if !ok {
		ch = make(chan struct{}, 1)
		a.fixed[key] = ch
	}
	return ch
}

// lockFixed 按排序后的协议/端口键加锁, 必须在获取全局并发槽位前调用.
func (a *portAllocator) lockFixed(ctx context.Context, decls []Port) (func(), error) {
	if len(decls) == 0 {
		return func() {}, nil
	}
	var fixedKeys []string
	for _, p := range decls {
		if p.Number != nil {
			fixedKeys = append(fixedKeys, portKey(p.Protocol, *p.Number))
		}
	}
	if len(fixedKeys) == 0 {
		return func() {}, nil
	}
	sort.Strings(fixedKeys)
	acquired := make([]chan struct{}, 0, len(fixedKeys))
	release := func() {
		for i := len(acquired) - 1; i >= 0; i-- {
			<-acquired[i]
		}
	}
	for _, k := range fixedKeys {
		ch := a.fixedLock(k)
		select {
		case ch <- struct{}{}:
			acquired = append(acquired, ch)
		case <-ctx.Done():
			release()
			return nil, docker.ErrInterrupted
		}
	}
	return release, nil
}

// reserve 在持有固定端口锁与并发槽位后登记固定端口并分配临时端口.
func (a *portAllocator) reserve(decls []Port) ([]Port, func(), error) {
	if len(decls) == 0 {
		return []Port{}, func() {}, nil
	}
	ports := slices.Clone(decls)

	var reserved []string
	release := func() {
		a.mu.Lock()
		for _, k := range reserved {
			delete(a.inUse, k)
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	for _, p := range ports {
		if p.Number != nil {
			k := portKey(p.Protocol, *p.Number)
			a.inUse[k] = true
			reserved = append(reserved, k)
		}
	}
	for i := range ports {
		if ports[i].Number != nil {
			continue
		}
		chosen := 0
		for _, offset := range rand.Perm(ephemeralPortCount) {
			cand := ephemeralPortFirst + offset
			k := portKey(ports[i].Protocol, cand)
			if a.inUse[k] {
				continue
			}
			if a.probe(ports[i].Protocol, cand) {
				chosen = cand
				a.inUse[k] = true
				reserved = append(reserved, k)
				break
			}
		}
		if chosen == 0 {
			a.mu.Unlock()
			release()
			return nil, nil, fmt.Errorf("no available %s port for OOB listener %q", ports[i].Protocol, ports[i].Name)
		}
		n := chosen
		ports[i].Number = &n
	}
	a.mu.Unlock()

	return ports, release, nil
}
