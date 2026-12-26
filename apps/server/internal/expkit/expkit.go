// Package expkit 实现容器化 PoC / EXP 规则库与流式执行引擎。
// 规则按内置只读目录 expkit/rules/<id>/ 与用户目录 runtime/expkit/rules/<id>/ 两层加载（同 ID 用户规则优先）。
package expkit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	// DefaultImage 是规则容器默认镜像，缺省与工作空间沙箱同源。
	DefaultImage = "ocellus-sandbox:latest"

	// IsolatedNetwork 是与工作空间沙箱共用的无互通（enable_icc=false）bridge 网络。
	IsolatedNetwork = "ocellus-sandbox"

	labelRole      = "ocellus.role"
	labelInstance  = "ocellus.instance"
	labelRule      = "ocellus.expkit.rule"
	labelRun       = "ocellus.expkit.run"
	roleExpkit     = "expkit"
	maxConcurrent  = 8
	streamInterval = time.Second
)

var (
	ErrNotFound = errors.New("expkit rule not found")
	ErrInvalid  = errors.New("invalid expkit input")
	ErrConflict = errors.New("expkit conflict")
	ErrNoRunner = errors.New("docker runner is not configured")
)

// Runner 抽象规则引擎所需的 Docker 容器与镜像操作。
type Runner interface {
	LocalImageTags(ctx context.Context) (map[string]bool, error)
	HasImage(ctx context.Context, imageRef string) (bool, error)
	// ImageArch 返回本地镜像的 CPU 架构，用于挑选放入规则容器的辅助程序。
	ImageArch(ctx context.Context, imageRef string) (string, error)
	CleanupByLabel(ctx context.Context, labels map[string]string) (int, error)
	RunOnce(ctx context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error)
}

type Entry struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Builtin         bool     `json:"builtin,omitempty"`
	Severity        string   `json:"severity,omitempty"`
	Category        string   `json:"category,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	Fingerprint     string   `json:"fingerprint,omitempty"`
	HasPayload      bool     `json:"has_payload"`
	PayloadRequired bool     `json:"payload_required,omitempty"`
	Schemes         []string `json:"schemes"`
	Image           string   `json:"image"`
	ImageReady      bool     `json:"image_ready"`
	Timeout         int      `json:"timeout"`
}

type EnvSpec struct {
	Name       string  `json:"name"`
	Required   bool    `json:"required"`
	DefaultVal *string `json:"default,omitempty"`
}

type RuleDetail struct {
	Entry
	Entrypoint []string  `json:"entrypoint"`
	Target     Target    `json:"target"`
	Payload    *Payload  `json:"payload,omitempty"`
	Env        []EnvSpec `json:"env,omitempty"`
	Ports      []Port    `json:"ports"`
}

type BrokenEntry struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

type SearchFilter struct {
	Query    string
	Subject  *rule.Subject
	Scheme   string
	Category string
	Severity string
	Limit    int
	Offset   int
}

type SearchPage struct {
	Items  []Entry       `json:"items"`
	Total  int           `json:"total"`
	Broken []BrokenEntry `json:"broken,omitempty"`
}

type RunRequest struct {
	OrganizationID int64
	RuleID         string
	Target         string
	Bridge         string
	Payload        *string
	PayloadFile    string
	Env            map[string]string
	Timeout        int
}

type RunResult struct {
	RuleID     string `json:"rule_id"`
	Target     string `json:"target"`
	Verdict    string `json:"verdict"` // vulnerable | not_vulnerable | error
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type ruleStdin struct {
	Target      string  `json:"target"`
	Payload     *string `json:"payload,omitempty"`
	PayloadFile string  `json:"payload_file,omitempty"`
	Ports       []Port  `json:"ports"`
	Timeout     int     `json:"timeout"`
}

func RulesDir(runtimeDir string) string {
	return filepath.Join(runtimeDir, "expkit", "rules")
}

func TempDir(runtimeDir string) string {
	return filepath.Join(runtimeDir, "expkit", "tmp")
}

type bridgeSupport struct {
	helperBin func(arch string) ([]byte, error)
	serveConn func(ctx context.Context, orgID int64, conn net.Conn)
}

type engine struct {
	bundledPath    string
	rulesPath      string
	tempPath       string
	defaultImage   string
	defaultImageFn func() string
	exportHost     string
	exportDomain   string
	instance       string
	runner         Runner
	bridge         *bridgeSupport
	ports          *portAllocator
	sem            chan struct{}
	installMu      sync.Mutex

	// ruleLocks 按规则 ID 提供读写锁：执行持读锁至容器退出，覆盖安装与删除以非阻塞写锁互斥。
	ruleLocksMu sync.Mutex
	ruleLocks   map[string]*sync.RWMutex

	mu      sync.Mutex
	sig     string
	rules   []*compiledProfile
	byID    map[string]*compiledProfile
	broken  []BrokenEntry
	scanned bool
}

func newEngine(runtimeDir, bundledRulesDir, exportHost, exportDomain string, runner Runner) *engine {
	rulesPath := RulesDir(runtimeDir)
	tempPath := TempDir(runtimeDir)
	_ = os.MkdirAll(rulesPath, 0o755)
	_ = os.MkdirAll(tempPath, 0o700)
	host := strings.TrimSpace(exportHost)
	if host == "" {
		host = "127.0.0.1"
	}
	sum := sha256.Sum256([]byte(runtimeDir))
	return &engine{
		bundledPath:  strings.TrimSpace(bundledRulesDir),
		rulesPath:    rulesPath,
		tempPath:     tempPath,
		defaultImage: DefaultImage,
		exportHost:   host,
		exportDomain: strings.TrimSpace(exportDomain),
		instance:     hex.EncodeToString(sum[:4]),
		runner:       runner,
		ports:        newPortAllocator(),
		sem:          make(chan struct{}, maxConcurrent),
		ruleLocks:    map[string]*sync.RWMutex{},
	}
}

func (s *engine) BundledRulesPath() string { return s.bundledPath }

func (s *engine) RulesPath() string { return s.rulesPath }

// SetDefaultImage 注入运行期默认镜像读取器，供未声明 image 的规则使用。
func (s *engine) SetDefaultImage(fn func() string) {
	s.mu.Lock()
	s.defaultImageFn = fn
	s.mu.Unlock()
}

func (s *engine) resolveDefaultImage() string {
	s.mu.Lock()
	fn := s.defaultImageFn
	s.mu.Unlock()
	if fn != nil {
		if img := strings.TrimSpace(fn()); img != "" {
			return img
		}
	}
	return s.defaultImage
}

func (s *engine) effectiveImage(cp *compiledProfile) string {
	if cp.customImage {
		return cp.profile.Image
	}
	return s.resolveDefaultImage()
}

// StagePayloadFile 将载荷写入 runtime/expkit/tmp 下的 0400 只读临时文件，供容器只读挂载为 /payload。
func (s *engine) StagePayloadFile(data []byte) (string, error) {
	if err := os.MkdirAll(s.tempPath, 0o700); err != nil {
		return "", fmt.Errorf("prepare payload_file directory: %w", err)
	}
	f, err := os.CreateTemp(s.tempPath, "payload-*")
	if err != nil {
		return "", fmt.Errorf("prepare payload_file: %w", err)
	}
	path := f.Name()
	if err := f.Chmod(0o400); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("prepare payload_file permissions: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write payload_file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("close payload_file: %w", err)
	}
	return path, nil
}

// CleanupOrphans 清理本实例残留规则容器与暂存文件，并在目标目录缺失时从 .backup-<id>-<tag> 恢复中断的安装。
func (s *engine) CleanupOrphans(ctx context.Context) (int, error) {
	if entries, err := os.ReadDir(s.tempPath); err == nil {
		for _, e := range entries {
			p := filepath.Join(s.tempPath, e.Name())
			if rest, ok := strings.CutPrefix(e.Name(), ".backup-"); ok && e.IsDir() {
				if i := strings.LastIndexByte(rest, '-'); i > 0 && ValidateRuleID(rest[:i]) == nil {
					target := filepath.Join(s.rulesPath, rest[:i])
					if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
						if err := os.Rename(p, target); err == nil {
							slog.Warn("restored an interrupted expkit rule install from its backup", "rule_id", rest[:i])
							continue
						}
					}
				}
			}
			_ = os.RemoveAll(p)
		}
	}
	if s.runner == nil {
		return 0, nil
	}
	return s.runner.CleanupByLabel(ctx, map[string]string{
		labelRole:     roleExpkit,
		labelInstance: s.instance,
	})
}

func (s *engine) Count() int {
	rules, _, err := s.snapshot()
	if err != nil {
		return 0
	}
	return len(rules)
}

func (s *engine) HasRule(id string) bool {
	_, err := s.lookup(strings.TrimSpace(id))
	return err == nil
}

// List 返回全部匹配规则，跳过分页上限。
func (s *engine) List(ctx context.Context, keyword string) (SearchPage, error) {
	return s.Search(ctx, SearchFilter{Query: keyword, Limit: -1})
}

func (s *engine) Search(ctx context.Context, f SearchFilter) (SearchPage, error) {
	rules, broken, err := s.snapshot()
	if err != nil {
		return SearchPage{}, err
	}

	words := pgdb.Words(strings.ToLower(f.Query))
	scheme := strings.ToLower(strings.TrimSpace(f.Scheme))
	cat := strings.ToLower(strings.TrimSpace(f.Category))
	if cat != "" && cat != "all" && !slices.Contains(Categories, cat) {
		return SearchPage{}, fmt.Errorf("%w: category must be one of %s", ErrInvalid, strings.Join(Categories, ", "))
	}
	if cat == "all" {
		cat = ""
	}
	sev := strings.ToLower(strings.TrimSpace(f.Severity))

	var matched []*compiledProfile
	hits := map[*compiledProfile]int{}
	for _, cp := range rules {
		p := cp.profile
		if f.Subject != nil {
			if cp.fpExpr == nil || !rule.Eval(cp.fpExpr, f.Subject) {
				continue
			}
		}
		if scheme != "" && !slices.Contains(p.Target.EffectiveSchemes(), scheme) {
			continue
		}
		if cat != "" && strings.ToLower(p.Category) != cat {
			continue
		}
		if sev != "" && strings.ToLower(p.Severity) != sev {
			continue
		}
		if len(words) > 0 {
			n := keywordHits(p, words)
			if n == 0 {
				continue
			}
			hits[cp] = n
		}
		matched = append(matched, cp)
	}
	// 同常见搜索引擎：命中任一词即入选，命中词多的排在前面。
	slices.SortStableFunc(matched, func(a, b *compiledProfile) int { return hits[b] - hits[a] })

	total := len(matched)
	offset := max(0, f.Offset)
	if offset > total {
		offset = total
	}
	end := total
	if f.Limit >= 0 {
		limit := f.Limit
		if limit == 0 {
			limit = 50
		}
		end = min(total, offset+limit)
	}
	slice := matched[offset:end]

	var tags map[string]bool
	if s.runner != nil && len(slice) > 0 {
		tags, _ = s.runner.LocalImageTags(ctx)
	}
	items := make([]Entry, len(slice))
	for i, cp := range slice {
		img := s.effectiveImage(cp)
		items[i] = cp.toEntry(img, imageReadyIn(tags, img))
	}
	return SearchPage{Items: items, Total: total, Broken: broken}, nil
}

func (s *engine) Get(ctx context.Context, id string) (RuleDetail, error) {
	cp, err := s.lookup(strings.TrimSpace(id))
	if err != nil {
		return RuleDetail{}, err
	}
	img := s.effectiveImage(cp)
	ready := false
	if s.runner != nil {
		ready, _ = s.runner.HasImage(ctx, img)
	}
	return cp.toDetail(img, ready), nil
}

// MatchSubject 按规则 fingerprint DSL 匹配资产快照，返回命中的规则 ID。
func (s *engine) MatchSubject(sub *rule.Subject) []string {
	if sub == nil {
		return nil
	}
	rules, _, err := s.snapshot()
	if err != nil {
		return nil
	}
	var out []string
	for _, cp := range rules {
		if cp.fpExpr != nil && rule.Eval(cp.fpExpr, sub) {
			out = append(out, cp.profile.ID)
		}
	}
	return out
}

// route 描述一次执行的出网策略；tun 为真时容器只有通向网桥的 TUN 网卡，且拒绝声明了回调端口的规则。
type route struct {
	org     int64
	ref     string
	proxied bool
	tun     bool
}

func (s *engine) runCompiled(ctx context.Context, cp *compiledProfile, req RunRequest, rt route, onOutput func(tail string)) (RunResult, error) {
	if s.runner == nil {
		return RunResult{}, ErrNoRunner
	}
	// 回调端口需要容器联网，与 TUN 模式互斥。
	if rt.tun && len(cp.profile.Ports) > 0 {
		return RunResult{}, fmt.Errorf("%w: rule %q listens on host callback ports, which a bridge in TUN mode does not allow", ErrTunPorts, cp.profile.ID)
	}
	hasFile := strings.TrimSpace(req.PayloadFile) != ""
	if hasFile {
		info, statErr := os.Stat(req.PayloadFile)
		if statErr != nil || !info.Mode().IsRegular() {
			return RunResult{}, fmt.Errorf("%w: payload_file must reference an existing regular file", ErrInvalid)
		}
	}
	if err := cp.validateCall(req.Target, req.Payload, hasFile, req.Env); err != nil {
		return RunResult{}, err
	}
	resolvedEnv, err := cp.resolveEnv(req.Env)
	if err != nil {
		return RunResult{}, err
	}

	timeout := cp.profile.Timeout
	if req.Timeout > 0 {
		if req.Timeout > maxTimeoutSeconds {
			return RunResult{}, fmt.Errorf("%w: timeout %d exceeds max %d seconds", ErrInvalid, req.Timeout, maxTimeoutSeconds)
		}
		timeout = req.Timeout
	}

	// 加锁顺序：先锁固定端口，再占全局并发槽位，防止同端口排队占满槽位饿死其余规则。
	releaseFixed, err := s.ports.lockFixed(ctx, cp.profile.Ports)
	if err != nil {
		return RunResult{}, err
	}
	defer releaseFixed()

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return RunResult{}, docker.ErrInterrupted
	}

	allocatedPorts, releasePorts, err := s.ports.reserve(cp.profile.Ports)
	if err != nil {
		return RunResult{}, err
	}
	defer releasePorts()

	payload := req.Payload
	payloadMount := ""
	if hasFile {
		payload = nil
		payloadMount = "/payload"
	}
	stdinJSON, err := json.Marshal(ruleStdin{
		Target:      req.Target,
		Payload:     payload,
		PayloadFile: payloadMount,
		Ports:       allocatedPorts,
		Timeout:     timeout,
	})
	if err != nil {
		return RunResult{}, err
	}

	envList := []string{
		"EXPKIT_EXPORT_HOST=" + s.exportHost,
		"EXPKIT_EXPORT_DOMAIN=" + s.exportDomain,
	}
	names := make([]string, 0, len(resolvedEnv))
	for k := range resolvedEnv {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		envList = append(envList, k+"="+resolvedEnv[k])
	}

	portMappings := make([]docker.PortMapping, 0, len(allocatedPorts))
	for _, port := range allocatedPorts {
		n := *port.Number
		envList = append(envList, "EXPKIT_EXPORT_PORT_"+port.Name+"="+strconv.Itoa(n))
		portMappings = append(portMappings, docker.PortMapping{
			Protocol:      port.Protocol,
			HostPort:      n,
			ContainerPort: n,
		})
	}

	absRuleDir, err := filepath.Abs(cp.dir)
	if err != nil {
		return RunResult{}, err
	}
	binds := []docker.BindMount{{Source: absRuleDir, Target: "/rule", ReadOnly: true}}
	if hasFile {
		absPayload, err := filepath.Abs(req.PayloadFile)
		if err != nil {
			return RunResult{}, err
		}
		binds = append(binds, docker.BindMount{Source: absPayload, Target: "/payload", ReadOnly: true})
	}

	runTag := strings.ToLower(rand.Text())
	imageRef := s.effectiveImage(cp)
	netMode := IsolatedNetwork
	var extraFiles []docker.File
	var relaySpec *docker.BridgeRelaySpec
	var netSetup *docker.NetSetupSpec

	s.mu.Lock()
	bs := s.bridge
	s.mu.Unlock()
	helperable := bs != nil && bs.helperBin != nil
	relayed := helperable && bs.serveConn != nil && rt.proxied
	if rt.tun {
		if !relayed {
			return RunResult{}, errors.New("the bridge is in TUN mode but the container relay is not available")
		}
		netMode = "none"
	}
	var helper []byte
	if helperable && (relayed || netMode != "none") {
		arch, aerr := s.runner.ImageArch(ctx, imageRef)
		if aerr != nil {
			return RunResult{}, aerr
		}
		if helper, err = bs.helperBin(arch); err != nil {
			return RunResult{}, err
		}
	}
	// 联网且无宿主回调端口时隔离宿主路由；回调端口的入站连接可能经网关转发（docker-proxy），隔离网关会断开回包。
	switch {
	case rt.tun:
		netSetup = &docker.NetSetupSpec{Helper: helper, Tun: true}
	case helper != nil && netMode != "none" && len(portMappings) == 0:
		netSetup = &docker.NetSetupSpec{Helper: helper, Block: docker.HostAddrs()}
	}
	bridgeName := rt.ref
	if relayed {
		const helperPath = "/usr/local/bin/ocellus-workspace"
		const relayAddr = "127.0.0.1:1080"
		extraFiles = []docker.File{{Path: helperPath, Mode: 0o755, Data: helper}}
		orgID := rt.org
		relaySpec = &docker.BridgeRelaySpec{
			HelperPath: helperPath,
			ListenAddr: relayAddr,
			Bridge:     bridgeName,
			ServeConn: func(rctx context.Context, conn net.Conn) {
				bs.serveConn(rctx, orgID, conn)
			},
		}
		httpProxy := "http://" + relayAddr
		socksProxy := "socks5h://" + relayAddr
		if bridgeName != "" {
			httpProxy = "http://" + bridgeName + ":@" + relayAddr
			socksProxy = "socks5h://" + bridgeName + ":@" + relayAddr
		}
		envList = append(envList,
			"http_proxy="+httpProxy,
			"https_proxy="+httpProxy,
			"all_proxy="+socksProxy,
			"HTTP_PROXY="+httpProxy,
			"HTTPS_PROXY="+httpProxy,
			"ALL_PROXY="+socksProxy,
			"no_proxy=127.0.0.1,localhost",
			"NO_PROXY=127.0.0.1,localhost",
		)
	}

	spec := docker.RunSpec{
		Name:        fmt.Sprintf("ocellus-%s-expkit-%s", s.instance, runTag[:min(12, len(runTag))]),
		Image:       imageRef,
		Entrypoint:  cp.profile.Entrypoint,
		WorkingDir:  "/rule",
		Binds:       binds,
		Files:       extraFiles,
		Env:         envList,
		Ports:       portMappings,
		Stdin:       append(stdinJSON, '\n'),
		Network:     netMode,
		NetworkRole: roleExpkit,
		BridgeRelay: relaySpec,
		NetSetup:    netSetup,
		Labels: map[string]string{
			labelRole:     roleExpkit,
			labelInstance: s.instance,
			labelRule:     cp.profile.ID,
			labelRun:      runTag,
		},
		Timeout: time.Duration(timeout) * time.Second,
	}

	outBuf := &boundedOutput{}
	stopStream := make(chan struct{})
	streamDone := make(chan struct{})
	if onOutput != nil {
		go func() {
			defer close(streamDone)
			tick := time.NewTicker(streamInterval)
			defer tick.Stop()
			var lastSent string
			for {
				select {
				case <-stopStream:
					if cur := outBuf.Latest(outputFrameBytes); cur != "" && cur != lastSent {
						onOutput(cur)
					}
					return
				case <-tick.C:
					if cur := outBuf.Latest(outputFrameBytes); cur != "" && cur != lastSent {
						lastSent = cur
						onOutput(cur)
					}
				}
			}
		}()
	} else {
		close(streamDone)
	}

	started := time.Now()
	outcome, runErr := s.runner.RunOnce(ctx, spec, outBuf.Write)
	close(stopStream)
	<-streamDone
	elapsed := time.Since(started).Milliseconds()

	text, truncated := outBuf.Text()
	if runErr != nil {
		return RunResult{
			RuleID:     cp.profile.ID,
			Target:     req.Target,
			Verdict:    "error",
			ExitCode:   -1,
			DurationMS: elapsed,
			Output:     text,
			Truncated:  truncated,
		}, runErr
	}

	verdict := "error"
	switch outcome.ExitCode {
	case 0:
		verdict = "vulnerable"
	case 2:
		verdict = "not_vulnerable"
	}
	return RunResult{
		RuleID:     cp.profile.ID,
		Target:     req.Target,
		Verdict:    verdict,
		ExitCode:   outcome.ExitCode,
		DurationMS: elapsed,
		Output:     text,
		Truncated:  truncated,
	}, nil
}

func (s *engine) lookup(id string) (*compiledProfile, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: rule id is required", ErrInvalid)
	}
	if _, _, err := s.snapshot(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	cp, ok := s.byID[id]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return cp, nil
}

// snapshot 按两层规则目录的 profile.yaml 签名缓存编译结果，变更时自动重载。
func (s *engine) snapshot() ([]*compiledProfile, []BrokenEntry, error) {
	sig, bundledDirs, userDirs, err := s.dirSignature()
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	if s.scanned && s.sig == sig {
		rules := slices.Clone(s.rules)
		broken := slices.Clone(s.broken)
		s.mu.Unlock()
		return rules, broken, nil
	}
	s.mu.Unlock()

	byID := make(map[string]*compiledProfile, len(bundledDirs)+len(userDirs))
	brokenByID := make(map[string]BrokenEntry)
	loadLayer := func(base string, ids []string, builtin bool) {
		for _, id := range ids {
			ruleDir := filepath.Join(base, id)
			raw, rerr := os.ReadFile(filepath.Join(ruleDir, "profile.yaml"))
			if rerr != nil {
				delete(byID, id)
				brokenByID[id] = BrokenEntry{ID: id, Error: rerr.Error()}
				continue
			}
			cp, perr := parseProfile(raw, id, ruleDir, s.defaultImage)
			if perr != nil {
				delete(byID, id)
				brokenByID[id] = BrokenEntry{ID: id, Error: perr.Error()}
				continue
			}
			cp.builtin = builtin
			delete(brokenByID, id)
			byID[cp.profile.ID] = cp
		}
	}
	loadLayer(s.bundledPath, bundledDirs, true)
	loadLayer(s.rulesPath, userDirs, false)

	rules := make([]*compiledProfile, 0, len(byID))
	for _, cp := range byID {
		rules = append(rules, cp)
	}
	broken := make([]BrokenEntry, 0, len(brokenByID))
	for _, b := range brokenByID {
		broken = append(broken, b)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].profile.ID < rules[j].profile.ID })
	sort.Slice(broken, func(i, j int) bool { return broken[i].ID < broken[j].ID })

	s.mu.Lock()
	s.sig = sig
	s.rules = rules
	s.byID = byID
	s.broken = broken
	s.scanned = true
	s.mu.Unlock()

	return slices.Clone(rules), slices.Clone(broken), nil
}

func scanRuleDir(base string) (dirs []string, present bool, err error) {
	if base == "" {
		return nil, false, nil
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirs = append(dirs, e.Name())
	}
	sort.Strings(dirs)
	return dirs, true, nil
}

func (s *engine) dirSignature() (string, []string, []string, error) {
	bundledDirs, bundledPresent, err := scanRuleDir(s.bundledPath)
	if err != nil {
		return "", nil, nil, err
	}
	userDirs, userPresent, err := scanRuleDir(s.rulesPath)
	if err != nil {
		return "", nil, nil, err
	}
	h := sha256.New()
	hashLayer := func(tag, base string, dirs []string, present bool) {
		if !present {
			_, _ = fmt.Fprintf(h, "%s:missing\n", tag)
			return
		}
		_, _ = fmt.Fprintf(h, "%s:present:%d\n", tag, len(dirs))
		for _, id := range dirs {
			p := filepath.Join(base, id, "profile.yaml")
			if info, err := os.Stat(p); err == nil {
				_, _ = fmt.Fprintf(h, "%s:%s:%d:%d\n", tag, id, info.Size(), info.ModTime().UnixNano())
			} else {
				_, _ = fmt.Fprintf(h, "%s:%s:missing\n", tag, id)
			}
		}
	}
	hashLayer("bundled", s.bundledPath, bundledDirs, bundledPresent)
	hashLayer("user", s.rulesPath, userDirs, userPresent)
	return hex.EncodeToString(h.Sum(nil)), bundledDirs, userDirs, nil
}

// keywordHits 统计 words（已小写）中有几个出现在规则的 ID、名称、描述、分类、指纹或标签里。
func keywordHits(p Profile, words []string) int {
	text := strings.ToLower(strings.Join(append([]string{p.ID, p.Name, p.Description, p.Category, p.Fingerprint}, p.Tags...), "\n"))
	n := 0
	for _, w := range words {
		if strings.Contains(text, w) {
			n++
		}
	}
	return n
}

func imageReadyIn(tags map[string]bool, ref string) bool {
	if len(tags) == 0 || ref == "" {
		return false
	}
	if tags[ref] {
		return true
	}
	if trimmed, ok := strings.CutPrefix(ref, "docker.io/library/"); ok && tags[trimmed] {
		return true
	}
	if trimmed, ok := strings.CutPrefix(ref, "docker.io/"); ok && tags[trimmed] {
		return true
	}
	return false
}

func (cp *compiledProfile) toEntry(image string, imageReady bool) Entry {
	p := cp.profile
	return Entry{
		ID:              p.ID,
		Name:            p.Name,
		Description:     p.Description,
		Builtin:         cp.builtin,
		Severity:        p.Severity,
		Category:        p.Category,
		Tags:            slices.Clone(p.Tags),
		Fingerprint:     p.Fingerprint,
		HasPayload:      p.Payload != nil,
		PayloadRequired: p.Payload != nil && p.Payload.Required,
		Schemes:         p.Target.EffectiveSchemes(),
		Image:           image,
		ImageReady:      imageReady,
		Timeout:         p.Timeout,
	}
}

func (cp *compiledProfile) toDetail(image string, imageReady bool) RuleDetail {
	p := cp.profile
	var envs []EnvSpec
	if len(p.Env) > 0 {
		names := make([]string, 0, len(p.Env))
		for k := range p.Env {
			names = append(names, k)
		}
		sort.Strings(names)
		envs = make([]EnvSpec, 0, len(names))
		for _, name := range names {
			v := p.Env[name]
			envs = append(envs, EnvSpec{
				Name:       name,
				Required:   v == nil,
				DefaultVal: v,
			})
		}
	}
	return RuleDetail{
		Entry:      cp.toEntry(image, imageReady),
		Entrypoint: slices.Clone(p.Entrypoint),
		Target:     p.Target,
		Payload:    p.Payload,
		Env:        envs,
		Ports:      slices.Clone(p.Ports),
	}
}
