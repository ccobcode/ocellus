// Package nodeexec 为节点执行端：维护心跳与规则同步，长轮询执行测绘与探针任务，维持反向隧道并支持自更新。
package nodeexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/prober"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/scanner"
)

const (
	maxBackoff     = 30 * time.Second
	releaseTimeout = 5 * time.Second
	shutdownGrace  = 15 * time.Second
	resolveTimeout = time.Minute
	batchEvery     = 5 * time.Second
	batchCount     = 100
	batchBytes     = 1 << 20
)

// Config 为节点运行配置；空值项由 normalize 填充默认（Name 取主机名，Ports 取全端口，Executable 取当前程序路径）。
type Config struct {
	Gateway         string
	Token           string
	Name            string
	Capacity        int
	PortConcurrency int
	Version         string
	StateDir        string
	Executable      string
	Ports           []int
	Logger          *slog.Logger
}

func (c *Config) normalize() error {
	u, err := url.Parse(strings.TrimSpace(c.Gateway))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("the gateway %q must be an http or https URL of Ocellus", c.Gateway)
	}
	c.Gateway = u.String()
	if c.Token = strings.TrimSpace(c.Token); c.Token == "" {
		return errors.New("a node token is required (--token or OCELLUS_NODE_TOKEN)")
	}
	if c.Name = strings.TrimSpace(c.Name); c.Name == "" {
		host, err := os.Hostname()
		if err != nil || host == "" {
			return errors.New("the machine has no hostname; pass --name")
		}
		c.Name = host
	}
	if c.Capacity < 1 || c.Capacity > nodeapi.MaxCapacity {
		return fmt.Errorf("capacity %d must be between 1 and %d", c.Capacity, nodeapi.MaxCapacity)
	}
	if c.PortConcurrency < 1 || c.PortConcurrency > 4096 {
		return fmt.Errorf("port concurrency %d must be between 1 and 4096", c.PortConcurrency)
	}
	if c.StateDir == "" {
		if c.StateDir, err = StateDir(); err != nil {
			return err
		}
	}
	if len(c.Ports) == 0 {
		c.Ports = scanner.AllPorts()
	}
	if c.Executable == "" {
		if exe, err := os.Executable(); err == nil {
			c.Executable, _ = filepath.EvalSymlinks(exe)
		}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return nil
}

// Run 运行节点循环；正常停机返回 nil，鉴权/协议被拒返回错误，自更新就绪返回 *Restart。
func Run(ctx context.Context, cfg Config) error {
	if err := cfg.normalize(); err != nil {
		return err
	}
	instance, err := InstanceID(cfg.StateDir)
	if err != nil {
		return err
	}
	a := &agent{
		cfg:       cfg,
		log:       cfg.Logger,
		c:         newClient(cfg.Gateway, cfg.Token, cfg.Version),
		hello:     nodeapi.Hello{Name: cfg.Name, InstanceID: instance, Capacity: cfg.Capacity},
		jobs:      map[int64]*job[nodeapi.Task]{},
		probeJobs: map[int64]*job[nodeapi.ProbeTask]{},
		freed:     make(chan struct{}, 1),
	}
	a.probeRules.Store(rule.CompileProbeSet(rule.DefaultProbeRules()))
	a.log.Info("ocellus-node started", "gateway", cfg.Gateway, "name", cfg.Name, "instance", instance,
		"capacity", cfg.Capacity, "port_concurrency", cfg.PortConcurrency, "version", cfg.Version, "protocol", nodeapi.Protocol)
	return a.run(ctx)
}

type agent struct {
	cfg   Config
	log   *slog.Logger
	c     *client
	hello nodeapi.Hello
	work  context.Context

	rulesMu      sync.Mutex
	ruleRev      string
	rules        atomic.Pointer[rule.Set]
	probeRuleRev string
	probeRules   atomic.Pointer[rule.ProbeSet]

	// updateMu 串行化自更新；updateAfter 为失败退避截止时刻。
	updateMu    sync.Mutex
	updateAfter time.Time
	updated     *Restart

	mu        sync.Mutex
	jobs      map[int64]*job[nodeapi.Task]
	probeJobs map[int64]*job[nodeapi.ProbeTask]
	freed     chan struct{}
	wg        sync.WaitGroup
}

func (a *agent) helloSnapshot() nodeapi.Hello {
	a.rulesMu.Lock()
	rev := a.ruleRev
	prev := a.probeRuleRev
	a.rulesMu.Unlock()
	h := a.hello
	h.RuleRevision = rev
	h.ProbeRuleRevision = prev
	return h
}

func (a *agent) applySyncedRules(rev string, rules []rule.Rule) {
	if rev == "" {
		return
	}
	a.rulesMu.Lock()
	defer a.rulesMu.Unlock()
	if rev == a.ruleRev {
		return
	}
	set := rule.CompileSet(rules)
	a.rules.Store(set)
	a.ruleRev = rev
	a.log.Info("fingerprint rules synced", "revision", rev, "rules", set.Len())
}

func (a *agent) applySyncedProbeRules(rev string, rules []rule.ProbeRule) {
	if rev == "" {
		return
	}
	a.rulesMu.Lock()
	defer a.rulesMu.Unlock()
	if rev == a.probeRuleRev {
		return
	}
	set := rule.CompileProbeSet(rules)
	a.probeRules.Store(set)
	a.probeRuleRev = rev
	a.log.Info("probe rules synced", "revision", rev, "rules", set.Len())
}

// job 表示执行中的任务；lost 为真表示租约已丢失，report 提供心跳进度快照。
type job[T any] struct {
	task   T
	cancel context.CancelFunc
	lost   atomic.Bool
	report atomic.Pointer[func() json.RawMessage]
}

func (a *agent) run(parent context.Context) error {
	ctx, stop := context.WithCancelCause(parent)
	defer stop(nil)
	work, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	a.work = work

	// 启动时先发一次心跳，立即上线并在领取任务前拉取规则库。
	if !a.beatOnce(ctx, stop) && ctx.Err() != nil {
		if err := context.Cause(ctx); fatal(err) || isRestart(err) {
			return err
		}
		return nil
	}

	beats := make(chan struct{})
	go func() {
		defer close(beats)
		a.heartbeats(ctx, stop)
	}()
	tunnelDone := make(chan struct{})
	go func() {
		defer close(tunnelDone)
		a.reverseTunnel(ctx, stop)
	}()
	a.claims(ctx, stop)

	stopWork()
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		a.log.Warn("tasks still running at shutdown; their leases expire on the gateway")
	}
	<-beats
	<-tunnelDone
	if err := context.Cause(ctx); fatal(err) || isRestart(err) {
		return err
	}
	a.log.Info("ocellus-node stopped")
	return nil
}

func isRestart(err error) bool {
	_, ok := errors.AsType[*Restart](err)
	return ok
}

// refused 在 426 且中心提供新版本时先触发自更新，否则中止运行。
func (a *agent) refused(ctx context.Context, stop context.CancelCauseFunc, err error) {
	if statusOf(err) == http.StatusUpgradeRequired {
		if r := a.maybeUpdate(ctx); r != nil {
			stop(r)
			return
		}
	}
	a.log.Error("the gateway refused this node", "err", err)
	stop(err)
}

func (a *agent) free() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Capacity - len(a.jobs) - len(a.probeJobs)
}

func (a *agent) claims(ctx context.Context, stop context.CancelCauseFunc) {
	backoff := time.Second
	for ctx.Err() == nil {
		free := a.free()
		if free <= 0 {
			select {
			case <-a.freed:
			case <-ctx.Done():
			}
			continue
		}
		resp, err := a.c.claim(ctx, nodeapi.ClaimRequest{Hello: a.helloSnapshot(), Free: free})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if fatal(err) {
				a.refused(ctx, stop, err)
				return
			}
			a.log.Warn("claim failed", "err", err, "retry_in", backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = time.Second
		snap := a.helloSnapshot()
		if resp.RuleRevision != "" && resp.RuleRevision != snap.RuleRevision {
			a.applySyncedRules(resp.RuleRevision, resp.Rules)
		}
		if resp.ProbeRuleRevision != "" && resp.ProbeRuleRevision != snap.ProbeRuleRevision {
			a.applySyncedProbeRules(resp.ProbeRuleRevision, resp.ProbeRules)
		}
		for _, t := range resp.Tasks {
			start(a, a.jobs, t.ID, t, a.execute)
		}
		for _, pt := range resp.Probes {
			start(a, a.probeJobs, pt.ID, pt, a.executeProbe)
		}
	}
}

func (a *agent) beatOnce(ctx context.Context, stop context.CancelCauseFunc) bool {
	resp, err := a.c.heartbeat(ctx, nodeapi.HeartbeatRequest{
		Hello:  a.helloSnapshot(),
		Tasks:  progress(a, a.jobs),
		Probes: progress(a, a.probeJobs),
	})
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		if fatal(err) {
			a.refused(ctx, stop, err)
			return false
		}
		a.log.Warn("heartbeat failed", "err", err)
		return false
	}
	snap := a.helloSnapshot()
	if resp.RuleRevision != "" && resp.RuleRevision != snap.RuleRevision {
		a.applySyncedRules(resp.RuleRevision, resp.Rules)
	}
	if resp.ProbeRuleRevision != "" && resp.ProbeRuleRevision != snap.ProbeRuleRevision {
		a.applySyncedProbeRules(resp.ProbeRuleRevision, resp.ProbeRules)
	}
	for _, id := range resp.Lost {
		lose(a, a.jobs, id)
	}
	for _, id := range resp.LostProbes {
		lose(a, a.probeJobs, id)
	}
	return true
}

// heartbeats 定时续约并检查自更新；下载在心跳协程内完成，替换就绪后才停机交还任务。
func (a *agent) heartbeats(ctx context.Context, stop context.CancelCauseFunc) {
	tick := time.NewTicker(nodeapi.HeartbeatInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if a.beatOnce(ctx, stop) {
			if r := a.maybeUpdate(ctx); r != nil {
				stop(r)
				return
			}
		}
	}
}

func progress[T any](a *agent, jobs map[int64]*job[T]) []nodeapi.Progress {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]nodeapi.Progress, 0, len(jobs))
	for id, j := range jobs {
		p := nodeapi.Progress{ID: id}
		if report := j.report.Load(); report != nil {
			p.Progress = (*report)()
		}
		out = append(out, p)
	}
	return out
}

func lose[T any](a *agent, jobs map[int64]*job[T], id int64) {
	a.mu.Lock()
	j := jobs[id]
	a.mu.Unlock()
	if j != nil {
		j.lost.Store(true)
		j.cancel()
	}
}

func start[T any](a *agent, jobs map[int64]*job[T], id int64, task T, execute func(context.Context, *job[T])) {
	ctx, cancel := context.WithCancel(a.work)
	j := &job[T]{task: task, cancel: cancel}
	a.mu.Lock()
	jobs[id] = j
	a.mu.Unlock()
	a.wg.Go(func() {
		defer func() {
			cancel()
			a.mu.Lock()
			delete(jobs, id)
			a.mu.Unlock()
			select {
			case a.freed <- struct{}{}:
			default:
			}
		}()
		execute(ctx, j)
	})
}

func finish[T any](log *slog.Logger, j *job[T], send func(context.Context) error) error {
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		if err = send(context.Background()); err == nil {
			return nil
		}
		if status := statusOf(err); status == http.StatusConflict {
			j.lost.Store(true)
			log.Warn("abandoned: this node no longer holds the lease")
			return err
		} else if status/100 == 4 {
			return err
		}
		log.Warn("reporting the outcome failed", "err", err)
	}
	return err
}

func (a *agent) executeProbe(ctx context.Context, pj *job[nodeapi.ProbeTask]) {
	defer prober.ZeroResources(&pj.task)
	id := pj.task.ID
	ctype := pj.task.Resource.Kind
	log := a.log.With("probe_id", id, "type", ctype, "hops", len(pj.task.Hops), "attempt", pj.task.Attempts)
	log.Info("probe started")
	began := time.Now()

	stageReport := func(stage string) {
		fn := func() json.RawMessage {
			raw, _ := json.Marshal(map[string]any{"stage": stage, "hops": len(pj.task.Hops)})
			return raw
		}
		pj.report.Store(&fn)
	}
	stageReport("connecting")

	chain, err := prober.OpenChain(ctx, pj.task.Hops, dialer.OpenOptions{})
	var res nodeapi.ProbeResult
	if err == nil {
		defer chain.Close()
		stageReport("executing")
		ps := a.probeRules.Load()
		if ps == nil {
			ps = rule.CompileProbeSet(nil)
		}
		res, err = prober.Run(ctx, chain, pj.task, ps)
	}

	switch {
	case pj.lost.Load():
		log.Warn("probe abandoned: this node no longer holds its lease")
	case a.work.Err() != nil:
		rctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
		defer cancel()
		if rerr := a.c.probeRelease(rctx, id); rerr != nil {
			log.Warn("probe release failed; the lease expires on the gateway instead", "err", rerr)
			return
		}
		log.Info("probe released")
	case err != nil:
		log.Warn("probe failed", "err", err)
		_ = finish(log, pj, func(ctx context.Context) error { return a.c.probeFail(ctx, id, err.Error()) })
	default:
		cerr := finish(log, pj, func(ctx context.Context) error { return a.c.probeComplete(ctx, id, res) })
		if statusOf(cerr) == http.StatusBadRequest {
			log.Error("the gateway refused the probe result", "err", cerr)
			_ = finish(log, pj, func(ctx context.Context) error {
				return a.c.probeFail(ctx, id, "the gateway refused the probe result: "+cerr.Error())
			})
			return
		}
		if cerr == nil {
			log.Info("probe completed", "valid", res.Valid, "took", time.Since(began).Round(time.Millisecond))
		}
	}
}

func target(p nodeapi.Payload) string {
	host := p.IP
	if p.Domain != "" {
		host = p.Domain
	}
	if p.Port > 0 && len(p.Ports) == 0 {
		return host + ":" + strconv.Itoa(p.Port)
	}
	if len(p.Ports) == 0 {
		return host
	}
	ports := make([]string, len(p.Ports))
	for i, n := range p.Ports {
		ports[i] = strconv.Itoa(n)
	}
	return host + ":" + strings.Join(ports, ",")
}

func (a *agent) execute(ctx context.Context, j *job[nodeapi.Task]) {
	id := j.task.ID
	log := a.log.With("task_id", id, "kind", j.task.Kind, "target", target(j.task.Payload), "attempt", j.task.Attempts)
	log.Info("task started")
	began := time.Now()
	var res nodeapi.Result
	var err error
	switch err = refuseHostScoped(j.task); {
	case err != nil:
	case j.task.Kind == nodeapi.KindDomain:
		res, err = a.executeDomain(ctx, j)
	case j.task.Kind == nodeapi.KindIP:
		res, err = a.executeIP(ctx, j)
	default:
		err = fmt.Errorf("this node does not know task kind %q", j.task.Kind)
	}
	switch {
	case j.lost.Load():
		log.Warn("task abandoned: this node no longer holds its lease")
	case a.work.Err() != nil:
		rctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
		defer cancel()
		if rerr := a.c.release(rctx, id); rerr != nil {
			log.Warn("release failed; the lease expires on the gateway instead", "err", rerr)
			return
		}
		log.Info("task released")
	case err != nil:
		log.Warn("task failed", "err", err)
		_ = finish(log, j, func(ctx context.Context) error { return a.c.fail(ctx, id, err.Error()) })
	default:
		err := finish(log, j, func(ctx context.Context) error { return a.c.complete(ctx, id, res) })
		if statusOf(err) == http.StatusBadRequest {
			log.Error("the gateway refused the result", "err", err)
			_ = finish(log, j, func(ctx context.Context) error {
				return a.c.fail(ctx, id, "the gateway refused the result: "+err.Error())
			})
			return
		}
		if err == nil {
			log.Info("task completed", "took", time.Since(began).Round(time.Millisecond))
		}
	}
}

func publicPlane(t nodeapi.Task) bool { return t.NetworkID <= 1 }

// refuseHostScoped 拒绝公网平面下的本机局部地址/域名，防止节点误扫自身。
func refuseHostScoped(t nodeapi.Task) error {
	if !publicPlane(t) {
		return nil
	}
	if t.Kind == nodeapi.KindDomain && dialer.HostScopedName(t.Payload.Domain) {
		return fmt.Errorf("%s names this machine itself; register it in the local plane of the host it belongs to", t.Payload.Domain)
	}
	if ip, err := netip.ParseAddr(t.Payload.IP); err == nil && t.Kind == nodeapi.KindIP {
		if kind := dialer.HostScoped(ip); kind != "" {
			return fmt.Errorf("%s is a %s that only means something on one host; register it in that host's local plane", ip, kind)
		}
	}
	return nil
}

// routedConcurrency 限制经跳板链扫描的单主机并发数（每条探测占用一个转发通道）。
const routedConcurrency = 32

// taskDial 建立跳板链并立即清零跳板凭据；无跳板时返回 nil 表示直连。
func (a *agent) taskDial(ctx context.Context, t *nodeapi.Task) (func(context.Context, string, string) (net.Conn, error), func(), error) {
	if len(t.Hops) == 0 {
		return nil, func() {}, nil
	}
	chain, err := prober.OpenChain(ctx, t.Hops, dialer.OpenOptions{})
	prober.ZeroHops(t.Hops)
	if err != nil {
		return nil, nil, fmt.Errorf("open the bridge route: %w", err)
	}
	return chain.DialContext, func() { _ = chain.Close() }, nil
}

func (a *agent) domainPorts(p nodeapi.Payload) []int {
	base := scanner.DomainWebPorts
	if len(a.cfg.Ports) < 65535 {
		base = a.cfg.Ports
	}
	ports := scanner.MergePorts(base, p.Ports...)
	if p.Port > 0 {
		ports = scanner.MergePorts(ports, p.Port)
	}
	return ports
}

func (a *agent) ipPorts(p nodeapi.Payload) []int {
	if len(p.Ports) > 0 {
		ports := scanner.MergePorts(p.Ports)
		if p.Port > 0 {
			ports = scanner.MergePorts(ports, p.Port)
		}
		return ports
	}
	if p.Port > 0 && len(a.cfg.Ports) == 65535 {
		return scanner.MergePorts(a.cfg.Ports, p.Port)
	}
	return a.cfg.Ports
}

func (a *agent) executeDomain(ctx context.Context, j *job[nodeapi.Task]) (nodeapi.Result, error) {
	domain := j.task.Payload.Domain
	if nodeapi.IsOnion(domain) {
		return a.executeOnion(ctx, j)
	}
	if len(j.task.Hops) > 0 {
		return nodeapi.Result{}, fmt.Errorf("domain tasks run on a node in the network of %s, not over a bridge route", domain)
	}
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	rec, err := scanner.Resolve(rctx, domain)
	cancel()
	if err != nil {
		return nodeapi.Result{}, fmt.Errorf("resolve %s: %w", domain, err)
	}

	b := &batcher{full: make(chan struct{}, 1), seenHost: map[string]bool{domain: true}}
	excl := rule.CompileExclusionSet(j.task.Exclusions, time.Now())
	// 过滤公网局部地址与 action=all 排除项（不上报也不扫描）；action=survey 仅跳过扫描。
	skip := func(ip string) bool {
		if _, blocked := excl.Match(ip, rule.ExclusionActionAll); blocked {
			return true
		}
		addr, err := netip.ParseAddr(ip)
		return err == nil && publicPlane(j.task) && dialer.HostScoped(addr) != ""
	}
	unscanned := func(ip string) bool {
		_, blocked := excl.Match(ip, rule.ExclusionActionSurvey)
		return blocked
	}
	var ips []string
	for _, ip := range rec.A {
		if skip(ip) {
			continue
		}
		b.addHost(ip, nodeapi.MethodDNS, "a")
		if !unscanned(ip) {
			ips = append(ips, ip)
		}
	}
	for _, ip := range rec.AAAA {
		if skip(ip) {
			continue
		}
		b.addHost(ip, nodeapi.MethodDNS, "aaaa")
		if !unscanned(ip) {
			ips = append(ips, ip)
		}
	}
	for _, cname := range rec.CNAME {
		b.addHost(cname, nodeapi.MethodCNAME, "cname")
	}
	if len(ips) == 0 {
		return nodeapi.Result{Hosts: b.takeHosts()}, nil
	}

	ports := a.domainPorts(j.task.Payload)
	rules := a.rules.Load()
	var donePorts atomic.Int64
	totalPorts := len(ips) * len(ports)
	report := func() json.RawMessage {
		raw, _ := json.Marshal(map[string]int{
			"ips":         len(ips),
			"ports_done":  int(donePorts.Load()),
			"ports_total": totalPorts,
			"open":        b.total(),
		})
		return raw
	}
	j.report.Store(&report)

	sctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	stopFlush := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		a.flushes(sctx, j, b, report, stopFlush, abort)
	}()

	var scanErr error
	var reached int
	for _, ip := range ips {
		if sctx.Err() != nil {
			break
		}
		s := &scanner.Scan{
			IP:           ip,
			Hostname:     domain,
			NetworkID:    j.task.NetworkID,
			NetworkKey:   j.task.NetworkKey,
			ExplicitPort: j.task.Payload.Port,
			Ports:        ports,
			Concurrency:  a.cfg.PortConcurrency,
			Rules:        rules,
			OnOpen: func(o scanner.Observation) {
				for _, san := range scanner.CertDomains(o.CertificateSANs) {
					b.addHost(san, nodeapi.MethodCert, "cert")
				}
				b.add(o)
			},
		}
		err := s.Run(sctx)
		donePorts.Add(int64(s.Done()))
		if err == nil {
			reached++
		} else if scanErr == nil {
			scanErr = err
		}
	}
	close(stopFlush)
	<-flushed
	if cause := context.Cause(sctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return nodeapi.Result{}, cause
	}
	if reached == 0 && scanErr != nil {
		return nodeapi.Result{}, scanErr
	}
	if err := a.drainBatches(j, b, report); err != nil {
		return nodeapi.Result{}, err
	}
	obs, hosts := b.take()
	return nodeapi.Result{Observations: obs, Hosts: hosts}, nil
}

func (a *agent) executeIP(ctx context.Context, j *job[nodeapi.Task]) (nodeapi.Result, error) {
	dial, closeRoute, err := a.taskDial(ctx, &j.task)
	if err != nil {
		return nodeapi.Result{}, err
	}
	defer closeRoute()
	ports, concurrency := a.ipPorts(j.task.Payload), a.cfg.PortConcurrency
	if dial != nil {
		if len(j.task.Payload.Ports) == 0 && j.task.Payload.Port == 0 {
			ports = scanner.CommonPorts()
		}
		concurrency = min(concurrency, routedConcurrency)
	}
	return a.scanOne(ctx, j, &scanner.Scan{
		IP:          j.task.Payload.IP,
		Ports:       ports,
		Concurrency: concurrency,
		Dial:        dial,
	})
}

// onionTimeout 为 .onion 端口的连接与探测时限：首次连接需取描述符并建立会合电路。
const onionTimeout = 30 * time.Second

// executeOnion 经任务携带的代理跳测绘洋葱服务：不做 DNS 解析，地址原样交由代理出口；没有任何端口接通时按失败上报。
func (a *agent) executeOnion(ctx context.Context, j *job[nodeapi.Task]) (nodeapi.Result, error) {
	domain := j.task.Payload.Domain
	if len(j.task.Hops) == 0 {
		return nodeapi.Result{}, fmt.Errorf("%s is reached only through the organization's default bridge, but the task carries no route", domain)
	}
	dial, closeRoute, err := a.taskDial(ctx, &j.task)
	if err != nil {
		return nodeapi.Result{}, err
	}
	defer closeRoute()
	var mu sync.Mutex
	var opened bool
	var dialErr error
	res, err := a.scanOne(ctx, j, &scanner.Scan{
		Hostname:     domain,
		ExplicitPort: j.task.Payload.Port,
		Ports:        a.domainPorts(j.task.Payload),
		// 洋葱服务收到未开放端口的连接时默认关闭整条会合电路，并发扫描会连带中断开放端口，因此逐个端口进行。
		Concurrency: 1,
		Timeout:     onionTimeout,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				dialErr = err
			} else {
				opened = true
			}
			return conn, err
		},
	})
	if err == nil && !opened {
		return nodeapi.Result{}, fmt.Errorf("no port of %s answered through the bridge: %w", domain, dialErr)
	}
	return res, err
}

// scanOne 执行单个地址的扫描并分批上报观测与派生主机；平面与指纹规则取自任务与节点。
func (a *agent) scanOne(ctx context.Context, j *job[nodeapi.Task], s *scanner.Scan) (nodeapi.Result, error) {
	b := &batcher{full: make(chan struct{}, 1), seenHost: map[string]bool{}}
	s.NetworkID, s.NetworkKey, s.Rules = j.task.NetworkID, j.task.NetworkKey, a.rules.Load()
	s.OnOpen = func(o scanner.Observation) {
		for _, san := range scanner.CertDomains(o.CertificateSANs) {
			b.addHost(san, nodeapi.MethodCert, "cert")
		}
		b.add(o)
	}
	report := func() json.RawMessage {
		raw, _ := json.Marshal(map[string]int{"ports_done": s.Done(), "ports_total": len(s.Ports), "open": b.total()})
		return raw
	}
	j.report.Store(&report)

	sctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	stopFlush := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		a.flushes(sctx, j, b, report, stopFlush, abort)
	}()
	err := s.Run(sctx)
	close(stopFlush)
	<-flushed
	if cause := context.Cause(sctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return nodeapi.Result{}, cause
	}
	if err != nil {
		return nodeapi.Result{}, err
	}
	if err := a.drainBatches(j, b, report); err != nil {
		return nodeapi.Result{}, err
	}
	obs, hosts := b.take()
	return nodeapi.Result{Observations: obs, Hosts: hosts}, nil
}

func (a *agent) drainBatches(j *job[nodeapi.Task], b *batcher, report func() json.RawMessage) error {
	for b.pending() > 1 {
		chunk, hosts := b.take()
		if err := finish(a.log, j, func(ctx context.Context) error {
			return a.c.batch(ctx, j.task.ID, nodeapi.Batch{Observations: chunk, Hosts: hosts, Progress: report()})
		}); err != nil {
			return err
		}
	}
	return nil
}

func (a *agent) flushes(ctx context.Context, j *job[nodeapi.Task], b *batcher, report func() json.RawMessage, stop <-chan struct{}, abort context.CancelCauseFunc) {
	tick := time.NewTicker(batchEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-b.full:
		}
		for b.pending() > 0 {
			chunk, hosts := b.take()
			err := a.c.batch(ctx, j.task.ID, nodeapi.Batch{Observations: chunk, Hosts: hosts, Progress: report()})
			switch status := statusOf(err); {
			case err == nil:
				continue
			case status == http.StatusConflict:
				j.lost.Store(true)
				j.cancel()
				return
			case status/100 == 4:
				abort(fmt.Errorf("the gateway refused a batch of observations: %w", err))
				return
			default:
				b.putBack(chunk, hosts)
				if ctx.Err() == nil {
					a.log.Warn("sending observations failed; retrying with the next batch", "task_id", j.task.ID, "err", err)
				}
			}
			break
		}
	}
}

// batcher 缓冲观测与派生主机，每次 take 同步带出派生主机以保证其不晚于观测送达。
type batcher struct {
	mu       sync.Mutex
	queue    []json.RawMessage
	hosts    []nodeapi.DerivedHost
	seenHost map[string]bool
	size     int
	count    int
	full     chan struct{}
}

func (b *batcher) addHost(target, method, rel string) {
	if target == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seenHost == nil {
		b.seenHost = map[string]bool{}
	}
	key := rel + ":" + target
	if b.seenHost[target] || b.seenHost[key] {
		return
	}
	b.seenHost[target] = true
	b.seenHost[key] = true
	b.hosts = append(b.hosts, nodeapi.DerivedHost{Target: target, Method: method, Relation: rel})
}

func (b *batcher) takeHosts() []nodeapi.DerivedHost {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.hosts
	b.hosts = nil
	return out
}

func (b *batcher) add(o scanner.Observation) {
	raw, err := json.Marshal(o)
	if err != nil {
		return
	}
	b.mu.Lock()
	b.queue = append(b.queue, raw)
	b.size += len(raw)
	b.count++
	ready := len(b.queue) >= batchCount || b.size >= batchBytes
	b.mu.Unlock()
	if ready {
		select {
		case b.full <- struct{}{}:
		default:
		}
	}
}

func (b *batcher) total() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count
}

func (b *batcher) pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, size, batches := 0, 0, 0
	for _, raw := range b.queue {
		if n == batchCount || (n > 0 && size+len(raw) > batchBytes) {
			batches++
			n, size = 0, 0
		}
		n++
		size += len(raw)
	}
	if n > 0 {
		batches++
	}
	return batches
}

func (b *batcher) take() ([]json.RawMessage, []nodeapi.DerivedHost) {
	b.mu.Lock()
	defer b.mu.Unlock()
	hosts := b.hosts
	b.hosts = nil
	if len(b.queue) == 0 {
		return nil, hosts
	}
	n, size := 0, 0
	for n < len(b.queue) && n < batchCount && (n == 0 || size+len(b.queue[n]) <= batchBytes) {
		size += len(b.queue[n])
		n++
	}
	out := b.queue[:n:n]
	b.queue = b.queue[n:]
	b.size -= size
	return out, hosts
}

func (b *batcher) putBack(chunk []json.RawMessage, hosts []nodeapi.DerivedHost) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, raw := range chunk {
		b.size += len(raw)
	}
	b.queue = append(append([]json.RawMessage{}, chunk...), b.queue...)
	if len(hosts) > 0 {
		b.hosts = append(append([]nodeapi.DerivedHost{}, hosts...), b.hosts...)
	}
}
