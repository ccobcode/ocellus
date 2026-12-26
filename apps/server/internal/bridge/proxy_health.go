package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
)

const (
	proxyCheckTimeout  = 8 * time.Second
	proxyCheckParallel = 8
)

// torCheckURL 是 Tor 项目的出口查询接口，仅在测试网桥并要求验证 Tor 出口时访问；测试可替换。
var torCheckURL = "https://check.torproject.org/api/ip"

// proxyFault 记录某一代点链的入口代理不可用的原因；点链更新后（generation 变化）失效。
type proxyFault struct {
	generation int64
	reason     string
}

// entryProxy 返回无需打开 SSH 跳即可到达的代理跳：首跳，或紧随节点首跳。
func entryProxy(hops []Hop) (int, bool) {
	for i, h := range hops {
		if h.Kind == HopProxy {
			return i, true
		}
		if h.Kind != HopNode {
			break
		}
	}
	return 0, false
}

// checkProxy 从中心（或经首跳节点）与入口代理完成握手，不经它连接任何目标；没有可直接到达的代理跳时返回 nil。
func (s *Service) checkProxy(ctx context.Context, b Bridge) error {
	at, ok := entryProxy(b.Hops)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, proxyCheckTimeout)
	defer cancel()
	if err := s.entryUsable(ctx, b); err != nil {
		return err
	}
	dial := dialer.DialFirstHop
	if at > 0 {
		chain, err := s.openChain(ctx, Bridge{Hops: b.Hops[:at]})
		if err != nil {
			return err
		}
		defer chain.Close()
		dial = chain.DialContext
	}
	return dialer.CheckProxy(ctx, dial, b.Hops[at].ProxyURL)
}

// noteProxy 记录入口代理的检测结果，状态变化时通知控制台。结果只影响展示的就绪状态，不参与选路：中心与节点各自的回环地址不同。
func (s *Service) noteProxy(b Bridge, err error) {
	s.proxyMu.Lock()
	was, had := s.proxyFaults[b.ID]
	changed := had && was.generation == b.Generation
	if err != nil {
		s.proxyFaults[b.ID] = proxyFault{generation: b.Generation, reason: err.Error()}
		changed = !changed
	} else {
		delete(s.proxyFaults, b.ID)
	}
	s.proxyMu.Unlock()
	if changed {
		s.facts.BridgesChanged(b.OrganizationID)
	}
}

func (s *Service) proxyProblem(b Bridge) string {
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	if f, ok := s.proxyFaults[b.ID]; ok && f.generation == b.Generation {
		return f.reason
	}
	return ""
}

func (s *Service) checkProxies(ctx context.Context) {
	list, err := s.store.ListEnabled(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("list the bridges to check their proxies failed", "err", err)
		}
		return
	}
	live := map[int64]bool{}
	slots := make(chan struct{}, proxyCheckParallel)
	var wg sync.WaitGroup
	for _, b := range list {
		if _, ok := entryProxy(b.Hops); !ok {
			continue
		}
		// TUN 模式下不可点名的网桥（会话也能创建）不检测，中心不与它的代理建立连接。
		if err := s.checkNamed(ctx, b.OrganizationID, b); err != nil {
			continue
		}
		live[b.ID] = true
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := s.checkProxy(ctx, b); ctx.Err() == nil {
				s.noteProxy(b, err)
			}
		})
	}
	wg.Wait()
	s.proxyMu.Lock()
	for id := range s.proxyFaults {
		if !live[id] {
			delete(s.proxyFaults, id)
		}
	}
	s.proxyMu.Unlock()
}

// torExit 经 dial 查询 Tor 项目的接口，返回出口地址及其是否为 Tor 出口。
func torExit(ctx context.Context, dial dialer.DialFunc) (*TorExit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, torCheckURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("query the Tor exit: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		IsTor *bool
		IP    string
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil || out.IsTor == nil {
		return nil, fmt.Errorf("query the Tor exit: unexpected answer (HTTP %d)", resp.StatusCode)
	}
	return &TorExit{IsTor: *out.IsTor, IP: out.IP}, nil
}
