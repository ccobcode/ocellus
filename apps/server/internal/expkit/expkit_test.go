package expkit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/rule"
)

type fakeRunner struct {
	mu       sync.Mutex
	images   map[string]bool
	lastSpec docker.RunSpec
	runFn    func(ctx context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error)
	cleaned  []map[string]string
}

func (f *fakeRunner) LocalImageTags(context.Context) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]bool, len(f.images))
	for k, v := range f.images {
		out[k] = v
	}
	return out, nil
}

func (f *fakeRunner) HasImage(_ context.Context, ref string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.images[ref], nil
}

func (f *fakeRunner) ImageArch(context.Context, string) (string, error) { return "amd64", nil }

func (f *fakeRunner) CleanupByLabel(_ context.Context, labels map[string]string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleaned = append(f.cleaned, labels)
	return 1, nil
}

func (f *fakeRunner) RunOnce(ctx context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
	f.mu.Lock()
	f.lastSpec = spec
	fn := f.runFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, spec, onChunk)
	}
	return docker.RunOutcome{ExitCode: 0}, nil
}

func writeRule(t *testing.T, runtimeDir, id, profileYAML string) {
	t.Helper()
	dir := filepath.Join(RulesDir(runtimeDir), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte(profileYAML), 0o644); err != nil {
		t.Fatal(err)
	}
}

// run 执行一条已安装的规则 (不经闸门, 不出网).
func (s *engine) run(ctx context.Context, req RunRequest, onOutput func(tail string)) (RunResult, error) {
	if s.runner == nil {
		return RunResult{}, ErrNoRunner
	}
	cp, err := s.lookup(strings.TrimSpace(req.RuleID))
	if err != nil {
		return RunResult{}, err
	}
	return s.runCompiled(ctx, cp, req, route{org: req.OrganizationID}, onOutput)
}

func TestSearchFingerprintMatchingAndBrokenIsolation(t *testing.T) {
	runtimeDir := t.TempDir()
	writeRule(t, runtimeDir, "onlyoffice-rce", `
version: 2
id: onlyoffice-rce
name: OnlyOffice JWT RCE
description: Command execution via known JWT secret
severity: critical
category: injection
tags: [onlyoffice, cve-2021-3199]
fingerprint:
  - 'service.app="OnlyOffice"'
  - 'http.body.title="ONLYOFFICE"'
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Document Server URL
  schemes: [http, https]
payload:
  description: Command to run
  schema:
    type: string
    minLength: 1
ports: []
`)
	writeRule(t, runtimeDir, "activemq-openwire", `
version: 2
id: activemq-openwire
name: ActiveMQ OpenWire RCE
description: ActiveMQ deserialization
severity: critical
category: integrity-failures
fingerprint: 'service.protocol="openwire" || host.tcp_port=61616'
image: custom/activemq-exp:1.0.0
entrypoint: ["/rule/exploit"]
target:
  type: url
  description: OpenWire broker URL
  schemes: [openwire]
ports: []
`)
	writeRule(t, runtimeDir, "broken-rule", `
version: 2
id: wrong-id
name: Broken
description: Mismatched id
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: URL
`)

	runner := &fakeRunner{images: map[string]bool{DefaultImage: true}}
	svc := newEngine(runtimeDir, "", "127.0.0.1", "oob.example.test", runner)

	if got := svc.Count(); got != 2 {
		t.Fatalf("Count = %d, want 2", got)
	}

	page, err := svc.Search(context.Background(), SearchFilter{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if page.Total != 2 || len(page.Broken) != 1 || page.Broken[0].ID != "broken-rule" {
		t.Fatalf("unexpected page: %+v", page)
	}
	byID := map[string]Entry{}
	for _, item := range page.Items {
		byID[item.ID] = item
	}
	if !byID["onlyoffice-rce"].ImageReady || byID["activemq-openwire"].ImageReady {
		t.Fatalf("unexpected image_ready flags: %+v", byID)
	}

	// 资产指纹匹配 (HTTP 标题命中 OnlyOffice)
	sub := &rule.Subject{HTTPTitle: "ONLYOFFICE Document Server", Port: 443, Protocol: "https"}
	hits := svc.MatchSubject(sub)
	if len(hits) != 1 || hits[0] != "onlyoffice-rce" {
		t.Fatalf("MatchSubject = %v, want [onlyoffice-rce]", hits)
	}
	matchedPage, err := svc.Search(context.Background(), SearchFilter{Subject: sub})
	if err != nil || matchedPage.Total != 1 || matchedPage.Items[0].ID != "onlyoffice-rce" {
		t.Fatalf("Search by subject = %+v, err=%v", matchedPage, err)
	}

	// scheme 过滤
	owPage, err := svc.Search(context.Background(), SearchFilter{Scheme: "openwire"})
	if err != nil || owPage.Total != 1 || owPage.Items[0].ID != "activemq-openwire" {
		t.Fatalf("Search by scheme = %+v, err=%v", owPage, err)
	}
}

func TestPayloadSchemaAndFileValidation(t *testing.T) {
	runtimeDir := t.TempDir()
	writeRule(t, runtimeDir, "rce-pattern", `
version: 2
id: rce-pattern
name: RCE Pattern
description: RCE with string payload schema
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target
payload:
  description: Shell command
  schema:
    type: string
    minLength: 1
ports: []
`)
	writeRule(t, runtimeDir, "json-actions", `
version: 2
id: json-actions
name: Structured Action Rule
description: JSON payload rule
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target
payload:
  description: JSON action payload
  required: true
  schema:
    type: object
    required: [action]
    properties:
      action:
        enum: [check, reset]
      password:
        type: string
ports: []
`)
	writeRule(t, runtimeDir, "read-file", `
version: 2
id: read-file
name: Arbitrary File Read
description: Path payload rule
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target
payload:
  description: File path
  schema:
    type: string
    pattern: '^/'
ports: []
`)

	runner := &fakeRunner{images: map[string]bool{DefaultImage: true}}
	svc := newEngine(runtimeDir, "", "127.0.0.1", "", runner)

	strPtr := func(s string) *string { return &s }

	// 1. rce-pattern: 无 payload 或非空字符串均合法; 空字符串被 minLength 拒绝
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "rce-pattern", Target: "https://example.com"}, nil); err != nil {
		t.Fatalf("rce no payload: err=%v", err)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "rce-pattern", Target: "https://example.com", Payload: strPtr("id")}, nil); err != nil {
		t.Fatalf("rce id payload: err=%v", err)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "rce-pattern", Target: "https://example.com", Payload: strPtr("")}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("rce empty payload err = %v, want ErrInvalid", err)
	}

	// 2. json-actions: 缺必填 payload 拒收; 合法 enum 通过; 非法 action 拒收
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "json-actions", Target: "https://example.com"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing required payload err = %v, want ErrInvalid", err)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "json-actions", Target: "https://example.com", Payload: strPtr(`{"action":"check"}`)}, nil); err != nil {
		t.Fatalf("json check payload: err=%v", err)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "json-actions", Target: "https://example.com", Payload: strPtr(`{"action":"unknown"}`)}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid json payload err = %v, want ErrInvalid", err)
	}

	// 3. read-file: 合法内联路径与暂存文件载荷通过, 非法路径拒绝
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "read-file", Target: "https://example.com", Payload: strPtr("/etc/hostname")}, nil); err != nil {
		t.Fatalf("read-file payload: err=%v", err)
	}
	stagedPath, err := svc.StagePayloadFile([]byte("/etc/hostname"))
	if err != nil {
		t.Fatalf("StagePayloadFile: %v", err)
	}
	defer os.Remove(stagedPath)
	if !strings.HasPrefix(stagedPath, TempDir(runtimeDir)+string(filepath.Separator)) {
		t.Fatalf("stagedPath = %q, want under %q", stagedPath, TempDir(runtimeDir))
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "read-file", Target: "https://example.com", PayloadFile: stagedPath}, nil); err != nil {
		t.Fatalf("read-file payload_file err=%v", err)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "read-file", Target: "https://example.com", Payload: strPtr("relative.txt")}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid relative path err = %v, want ErrInvalid", err)
	}
}

func TestFixedPortWaitersDoNotStarveGlobalConcurrency(t *testing.T) {
	runtimeDir := t.TempDir()
	writeRule(t, runtimeDir, "fixed-oob", `
version: 2
id: fixed-oob
name: Fixed OOB Rule
description: Rule binding a fixed OOB port
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports:
  - { name: http, protocol: tcp, port: 18080 }
`)
	writeRule(t, runtimeDir, "fast-check", `
version: 2
id: fast-check
name: Fast Check
description: Unrelated rule without fixed port
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstOnce sync.Once
	runner := &fakeRunner{
		images: map[string]bool{DefaultImage: true},
		runFn: func(ctx context.Context, spec docker.RunSpec, _ func([]byte)) (docker.RunOutcome, error) {
			if spec.Labels[labelRule] == "fixed-oob" {
				firstOnce.Do(func() { close(firstStarted) })
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return docker.RunOutcome{}, docker.ErrInterrupted
				}
			}
			return docker.RunOutcome{ExitCode: 2}, nil
		},
	}
	svc := newEngine(runtimeDir, "", "127.0.0.1", "", runner)

	// 启动 maxConcurrent (8) 个竞争同一固定端口的调用: 1 个执行, 其余 7 个在固定端口锁上排队且不占全局并发槽位.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range maxConcurrent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.run(ctx, RunRequest{RuleID: "fixed-oob", Target: "https://target.test"}, nil)
		}()
	}
	<-firstStarted
	// 让其余固定端口协程进入排队
	time.Sleep(40 * time.Millisecond)

	// 无关规则必须立即拿到空闲全局槽位并完成, 不被固定端口排队饿死.
	fastDone := make(chan error, 1)
	go func() {
		_, err := svc.run(ctx, RunRequest{RuleID: "fast-check", Target: "https://target.test"}, nil)
		fastDone <- err
	}()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatalf("unrelated rule failed: %v", err)
		}
	case <-time.After(1 * time.Second):
		close(releaseFirst)
		t.Fatal("unrelated rule was starved by fixed-port waiters holding global semaphore slots")
	}
	close(releaseFirst)
	wg.Wait()
}

func TestRunSeparatesRunnerErrorsFromVerdictsAndStreamsOutput(t *testing.T) {
	runtimeDir := t.TempDir()
	writeRule(t, runtimeDir, "demo-check", `
version: 2
id: demo-check
name: Demo Check
description: Demo verification rule
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
env:
  API_TOKEN: null
  MODE: fast
ports:
  - { name: callback, protocol: tcp }
timeout: 30
`)

	var streamed []string
	var mu sync.Mutex
	runner := &fakeRunner{
		images: map[string]bool{DefaultImage: true},
		runFn: func(_ context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
			var in ruleStdin
			if err := json.Unmarshal(spec.Stdin, &in); err != nil {
				t.Errorf("invalid stdin json: %v", err)
			}
			if in.Target != "https://target.test" || len(in.Ports) != 1 || in.Ports[0].Number == nil || *in.Ports[0].Number < ephemeralPortFirst {
				t.Errorf("unexpected stdin: %+v", in)
			}
			onChunk([]byte("step 1: probing\n"))
			onChunk([]byte("step 2: clean\n"))
			return docker.RunOutcome{ExitCode: 2}, nil
		},
	}

	svc := newEngine(runtimeDir, "", "10.0.0.1", "oob.test", runner)
	// 缺少必填 env 返回 ErrInvalid, 不会误判为 not_vulnerable
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "demo-check", Target: "https://target.test"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing env err = %v, want ErrInvalid", err)
	}
	// 未知规则返回 ErrNotFound, 不会误判为 not_vulnerable
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "nonexistent", Target: "https://target.test"}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown rule err = %v, want ErrNotFound", err)
	}

	// 容器退出码 2 正确映射为 not_vulnerable, 且流式回调收到输出
	res, err := svc.run(context.Background(), RunRequest{
		RuleID: "demo-check",
		Target: "https://target.test",
		Env:    map[string]string{"API_TOKEN": "tok-123"},
	}, func(tail string) {
		mu.Lock()
		streamed = append(streamed, tail)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Verdict != "not_vulnerable" || res.ExitCode != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Output, "step 2: clean") {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	mu.Lock()
	gotFrames := len(streamed)
	mu.Unlock()
	if gotFrames == 0 {
		t.Fatal("expected at least one streamed output frame")
	}

	// 核对环境变量注入 (EXPKIT_EXPORT_*, API_TOKEN, MODE 默认值, EXPKIT_EXPORT_PORT_callback)
	envMap := map[string]string{}
	for _, kv := range runner.lastSpec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["EXPKIT_EXPORT_HOST"] != "10.0.0.1" || envMap["EXPKIT_EXPORT_DOMAIN"] != "oob.test" || envMap["API_TOKEN"] != "tok-123" || envMap["MODE"] != "fast" || envMap["EXPKIT_EXPORT_PORT_callback"] == "" {
		t.Fatalf("unexpected container env: %+v", envMap)
	}
	if runner.lastSpec.Network != IsolatedNetwork {
		t.Fatalf("Network = %q, want %q", runner.lastSpec.Network, IsolatedNetwork)
	}

	// 清理孤儿容器走统一标签, 并一并清扫 expkit/tmp 残留暂存文件
	staleFile, err := svc.StagePayloadFile([]byte("stale"))
	if err != nil {
		t.Fatalf("StagePayloadFile: %v", err)
	}
	if n, err := svc.CleanupOrphans(context.Background()); err != nil || n != 1 || len(runner.cleaned) != 1 || runner.cleaned[0][labelRole] != roleExpkit {
		t.Fatalf("CleanupOrphans = %d, %v, cleaned=%+v", n, err, runner.cleaned)
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected CleanupOrphans to remove stale staged payload %q, stat err=%v", staleFile, err)
	}
}

func writeRuleInDir(t *testing.T, baseDir, id, profileYAML string) {
	t.Helper()
	dir := filepath.Join(baseDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte(profileYAML), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUserRuleOverridesBundledRule(t *testing.T) {
	bundledDir := t.TempDir()
	runtimeDir := t.TempDir()

	writeRuleInDir(t, bundledDir, "bundled-only", `
version: 2
id: bundled-only
name: Bundled Rule
description: Provided by install root
severity: high
category: injection
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)
	writeRuleInDir(t, bundledDir, "shared-rule", `
version: 2
id: shared-rule
name: Builtin Shared
description: Bundled version
severity: medium
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)
	writeRuleInDir(t, RulesDir(runtimeDir), "user-only", `
version: 2
id: user-only
name: User Rule
description: Provided by runtime dir
severity: low
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)

	runner := &fakeRunner{images: map[string]bool{DefaultImage: true}}
	svc := newEngine(runtimeDir, bundledDir, "127.0.0.1", "", runner)

	page, err := svc.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if page.Total != 3 || len(page.Broken) != 0 {
		t.Fatalf("unexpected initial page: %+v", page)
	}
	byID := map[string]Entry{}
	for _, e := range page.Items {
		byID[e.ID] = e
	}
	if !byID["bundled-only"].Builtin || !byID["shared-rule"].Builtin || byID["user-only"].Builtin {
		t.Fatalf("unexpected builtin flags: %+v", byID)
	}
	if byID["shared-rule"].Name != "Builtin Shared" {
		t.Fatalf("shared-rule name = %q, want Builtin Shared", byID["shared-rule"].Name)
	}

	// 同 ID 用户规则覆盖内置规则, 并且挂载的是用户目录
	writeRuleInDir(t, RulesDir(runtimeDir), "shared-rule", `
version: 2
id: shared-rule
name: User Override
description: Overridden in runtime dir
severity: critical
entrypoint: ["python3", "/rule/custom.py"]
target:
  type: url
  description: Target URL
ports: []
`)
	detail, err := svc.Get(context.Background(), "shared-rule")
	if err != nil {
		t.Fatalf("Get overridden rule: %v", err)
	}
	if detail.Builtin || detail.Name != "User Override" || len(detail.Entrypoint) != 2 || detail.Entrypoint[1] != "/rule/custom.py" {
		t.Fatalf("unexpected overridden detail: %+v", detail)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "shared-rule", Target: "https://example.test"}, nil); err != nil {
		t.Fatalf("Run overridden rule: %v", err)
	}
	wantDir, _ := filepath.Abs(filepath.Join(RulesDir(runtimeDir), "shared-rule"))
	if len(runner.lastSpec.Binds) == 0 || runner.lastSpec.Binds[0].Source != wantDir {
		t.Fatalf("Run bind source = %+v, want %q", runner.lastSpec.Binds, wantDir)
	}

	// 损坏的用户覆盖规则显式进入 broken, 不静默回退到旧内置规则
	writeRuleInDir(t, RulesDir(runtimeDir), "shared-rule", `version: 2
id: wrong-id
name: Broken Override
description: Mismatched id
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
`)
	brokenPage, err := svc.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List with broken override: %v", err)
	}
	if brokenPage.Total != 2 || len(brokenPage.Broken) != 1 || brokenPage.Broken[0].ID != "shared-rule" {
		t.Fatalf("expected shared-rule in broken only, got: %+v", brokenPage)
	}

	// 删除用户覆盖后自动热重载恢复内置规则
	if err := os.RemoveAll(filepath.Join(RulesDir(runtimeDir), "shared-rule")); err != nil {
		t.Fatal(err)
	}
	restored, err := svc.Get(context.Background(), "shared-rule")
	if err != nil {
		t.Fatalf("Get restored bundled rule: %v", err)
	}
	if !restored.Builtin || restored.Name != "Builtin Shared" {
		t.Fatalf("expected restored bundled rule, got: %+v", restored)
	}
}

func TestDefaultImageFollowsSandboxSetting(t *testing.T) {
	bundledDir := t.TempDir()
	runtimeDir := t.TempDir()
	writeRuleInDir(t, bundledDir, "default-img-rule", `
version: 2
id: default-img-rule
name: Default Image Rule
description: Inherits Ocellus sandbox default image
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)
	writeRuleInDir(t, bundledDir, "pinned-img-rule", `
version: 2
id: pinned-img-rule
name: Pinned Image Rule
description: Uses explicit versioned image
image: custom/tool:1.2.3
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)

	liveImage := "my-org/ocellus-sandbox:2026"
	runner := &fakeRunner{images: map[string]bool{liveImage: true}}
	svc := newEngine(runtimeDir, bundledDir, "127.0.0.1", "", runner)
	svc.SetDefaultImage(func() string { return liveImage })

	detail, err := svc.Get(context.Background(), "default-img-rule")
	if err != nil {
		t.Fatalf("Get default-img-rule: %v", err)
	}
	if detail.Image != liveImage || !detail.ImageReady {
		t.Fatalf("default-img-rule = (%q, ready=%v), want (%q, true)", detail.Image, detail.ImageReady, liveImage)
	}
	pinned, err := svc.Get(context.Background(), "pinned-img-rule")
	if err != nil {
		t.Fatalf("Get pinned-img-rule: %v", err)
	}
	if pinned.Image != "custom/tool:1.2.3" || pinned.ImageReady {
		t.Fatalf("pinned-img-rule = (%q, ready=%v), want (custom/tool:1.2.3, false)", pinned.Image, pinned.ImageReady)
	}
	if _, err := svc.run(context.Background(), RunRequest{RuleID: "default-img-rule", Target: "https://example.test"}, nil); err != nil {
		t.Fatalf("Run default-img-rule: %v", err)
	}
	if runner.lastSpec.Image != liveImage || runner.lastSpec.Network != IsolatedNetwork || IsolatedNetwork != "ocellus-sandbox" {
		t.Fatalf("RunSpec = (image=%q, network=%q), want (%q, ocellus-sandbox)", runner.lastSpec.Image, runner.lastSpec.Network, liveImage)
	}
}

// 容器里的 EXPKIT_ 前缀留给 Ocellus 注入的变量 (EXPKIT_EXPORT_*): 规则自己声明的 env 不能占用.
func TestRuleEnvRejectsTheReservedPrefix(t *testing.T) {
	runtimeDir := t.TempDir()
	writeRule(t, runtimeDir, "reserved-env", `
version: 2
id: reserved-env
name: Reserved Env
description: Declares an env name inside the reserved prefix
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
env:
  EXPKIT_EXPORT_HOST: "10.0.0.9"
`)
	svc := newEngine(runtimeDir, "", "127.0.0.1", "", nil)
	page, err := svc.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 0 || len(page.Broken) != 1 || !strings.Contains(page.Broken[0].Error, "reserved EXPKIT_ prefix") {
		t.Fatalf("items=%d broken=%+v, want the rule rejected for the reserved EXPKIT_ prefix", len(page.Items), page.Broken)
	}
}

func TestBundledRulesDirectoryValidatesCleanly(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	bundledDir := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "deploy", "expkit", "rules"))
	info, err := os.Stat(bundledDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected bundled rules directory %q to exist: err=%v", bundledDir, err)
	}

	svc := newEngine(t.TempDir(), bundledDir, "127.0.0.1", "", nil)
	page, err := svc.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List bundled rules: %v", err)
	}
	if len(page.Broken) > 0 {
		t.Fatalf("bundled rules contain invalid profiles: %+v", page.Broken)
	}
	for _, entry := range page.Items {
		if !entry.Builtin {
			t.Errorf("rule %q expected Builtin=true", entry.ID)
		}
		detail, err := svc.Get(context.Background(), entry.ID)
		if err != nil {
			t.Errorf("Get(%q): %v", entry.ID, err)
			continue
		}
		script := detail.Entrypoint[len(detail.Entrypoint)-1]
		rel := strings.TrimPrefix(script, "/rule/")
		scriptPath := filepath.Join(bundledDir, entry.ID, rel)
		if st, statErr := os.Stat(scriptPath); statErr != nil || st.IsDir() {
			t.Errorf("rule %q entrypoint %q missing on disk (%s): %v", entry.ID, script, scriptPath, statErr)
		}
	}
}
