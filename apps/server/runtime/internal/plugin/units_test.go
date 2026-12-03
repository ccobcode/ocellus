package plugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// unitPlugin 是测试插件的入口: 回答清单 (manifest, JS 字面量); slow 过 ms 毫秒回答 "slow <id>"; 路由回 200 与路径参数;
// 其余方法回答方法名; plugin.shutdown 后退出.
func unitPlugin(manifest string) string {
	return `
import readline from 'node:readline';
const rl = readline.createInterface({input: process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, ` + manifest + `);
  else if (r.method === 'slow') setTimeout(() => reply(r.id, 'slow ' + process.env.OCELLUS_PLUGIN_ID), r.params.ms);
  else if (r.method === 'http.handle') reply(r.id, {status: 200, body: r.params.path_values});
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
  else reply(r.id, r.method);
}
`
}

// writeUnit 在 dir 写一个插件 (id, 入口见 unitPlugin), 返回 dir.
func writeUnit(t *testing.T, dir, id, manifest string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"plugin.json": fmt.Sprintf(`{"id":"%s","name":"%s","version":"1","entry":"index.js","protocol":%d}`, id, id, Protocol),
		"index.js":    unitPlugin(manifest),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// assembling 是测试里的 Agent 模块: 按来源装配 (同 Agent 的 Reassemble), 记下装配了几次; fail 为真时装配失败.
type assembling struct {
	t    *testing.T
	mu   sync.Mutex
	n    int
	fail bool
}

func (a *assembling) Reassemble(_ context.Context, src contrib.Source) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.n++
	if a.fail {
		return errors.New("装配失败 (测试)")
	}
	_, _, err := src.Assemble(contrib.Services{}, registry(a.t))
	return err
}

func (a *assembling) Close(context.Context) error { return nil }

func (a *assembling) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.n
}

// startManager 按 cfg 加载插件, 装配并接上 (同启动), 测试结束时关掉.
func startManager(t *testing.T, cfg ManagerConfig) (*Manager, *assembling) {
	t.Helper()
	h := NewManager(cfg)
	h.LoadAll(context.Background())
	a := &assembling{t: t}
	if _, _, err := h.Source().Assemble(contrib.Services{}, registry(t)); err != nil {
		t.Fatal(err)
	}
	h.Attach(a)
	t.Cleanup(func() { h.Close(context.Background()) })
	return h, a
}

// sidecarOf 是插件 id 加载着的子进程 (没有时为 nil).
func sidecarOf(h *Manager, id string) *Sidecar {
	if u := h.unitOf(id); u != nil {
		return u.sidecar
	}
	return nil
}

// post 发一个插件管理请求.
func post(h *Manager, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

// installedList 读 /plugins/installed.
func installedList(t *testing.T, h *Manager) map[string]installedPlugin {
	t.Helper()
	w := post(h, http.MethodGet, "/plugins/installed")
	var env struct {
		Data []installedPlugin `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s: %v", w.Body.String(), err)
	}
	out := map[string]installedPlugin{}
	for _, p := range env.Data {
		out[p.ID] = p
	}
	return out
}

// 重载插件 a 只换 a 的子进程: b 的子进程不换, 不收口, 它在途的长调用照常做完; a 换下的旧进程关掉.
func TestReloadingOnePluginLeavesTheOthersRunning(t *testing.T) {
	mounted := t.TempDir()
	a := writeUnit(t, filepath.Join(mounted, "a"), "a", `{}`)
	b := writeUnit(t, filepath.Join(mounted, "b"), "b", `{}`)
	h, asm := startManager(t, ManagerConfig{Mounted: []string{a, b}})
	oldA, oldB := sidecarOf(h, "a"), sidecarOf(h, "b")
	if oldA == nil || oldB == nil {
		t.Fatalf("两个都应加载着: %v %v", oldA, oldB)
	}
	long := make(chan string, 1)
	go func() {
		var out string
		if err := oldB.proc.call(context.Background(), "slow", map[string]int{"ms": 1500}, nil, &out); err != nil {
			out = err.Error()
		}
		long <- out
	}()
	time.Sleep(100 * time.Millisecond)
	begin := time.Now()
	if w := post(h, http.MethodPost, "/plugins/a/reload"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"running"`) {
		t.Fatalf("重载 a: %d %s", w.Code, w.Body.String())
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("重载 a 不该等 b 在途的调用, 用了 %s", d)
	}
	if got := <-long; got != "slow b" {
		t.Fatalf("b 在途的调用应照常做完: %q", got)
	}
	if sidecarOf(h, "b") != oldB || sidecarOf(h, "a") == oldA || sidecarOf(h, "a") == nil {
		t.Fatal("只有 a 的子进程换了")
	}
	if state, _, _ := oldA.State(); state != stateExited {
		t.Fatalf("a 换下的旧进程应关掉: %s", state)
	}
	if asm.count() != 1 {
		t.Fatalf("重载一次装配一次, 得到 %d 次", asm.count())
	}
}

// 子进程被杀之后: 记一条 plugin exited, /plugins/installed 显示 exited (带原因与时刻), 不自动重启; 重载只重启它.
func TestAKilledPluginShowsExitedAndReloadRestartsOnlyIt(t *testing.T) {
	logs := logRecords(t)
	mounted := t.TempDir()
	a := writeUnit(t, filepath.Join(mounted, "a"), "a", `{}`)
	b := writeUnit(t, filepath.Join(mounted, "b"), "b", `{}`)
	h, _ := startManager(t, ManagerConfig{Mounted: []string{a, b}})
	oldA, oldB := sidecarOf(h, "a"), sidecarOf(h, "b")
	if err := oldA.proc.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-oldA.proc.exited
	got := installedList(t, h)
	if got["a"].State != stateExited || got["a"].Error == "" || got["a"].Since == nil || got["b"].State != stateRunning {
		t.Fatalf("被杀之后的状态: %+v", got)
	}
	if !strings.Contains(logs.String(), `msg="plugin exited" plugin=a`) {
		t.Fatalf("应有 plugin exited 的日志: %s", logs.String())
	}
	if err := oldA.proc.call(context.Background(), "ping", nil, nil, nil); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("退了的进程不自动重启, 调用报未运行: %v", err)
	}
	if w := post(h, http.MethodPost, "/plugins/a/reload"); w.Code != http.StatusOK {
		t.Fatalf("重载 a: %d %s", w.Code, w.Body.String())
	}
	if got := installedList(t, h); got["a"].State != stateRunning || got["a"].Error != "" {
		t.Fatalf("重载之后: %+v", got["a"])
	}
	if sidecarOf(h, "b") != oldB {
		t.Fatal("重载 a 不该换 b")
	}
}

// 停用换下子进程 (状态 disabled), 重载停用的插件被拒; 启用重新加载. 别的插件不动.
func TestDisableAndEnableTouchOnlyTheirPlugin(t *testing.T) {
	mounted := t.TempDir()
	a := writeUnit(t, filepath.Join(mounted, "a"), "a", `{}`)
	b := writeUnit(t, filepath.Join(mounted, "b"), "b", `{}`)
	h, _ := startManager(t, ManagerConfig{Mounted: []string{a, b}})
	oldA, oldB := sidecarOf(h, "a"), sidecarOf(h, "b")
	if w := post(h, http.MethodPost, "/plugins/a/disable"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"disabled"`) {
		t.Fatalf("停用: %d %s", w.Code, w.Body.String())
	}
	if state, _, _ := oldA.State(); state != stateExited || sidecarOf(h, "a") != nil {
		t.Fatal("停用应关掉 a 的子进程")
	}
	if w := post(h, http.MethodPost, "/plugins/a/reload"); w.Code != http.StatusConflict {
		t.Fatalf("重载停用的插件: %d %s", w.Code, w.Body.String())
	}
	if w := post(h, http.MethodPost, "/plugins/a/enable"); w.Code != http.StatusOK || sidecarOf(h, "a") == nil {
		t.Fatalf("启用: %d %s", w.Code, w.Body.String())
	}
	if sidecarOf(h, "b") != oldB {
		t.Fatal("停用与启用 a 不该换 b")
	}
	if w := post(h, http.MethodPost, "/plugins/nope/reload"); w.Code != http.StatusNotFound {
		t.Fatalf("没有的插件: %d", w.Code)
	}
}

// 启动时: 入口不回答清单的插件在 manifestWait 内记成 failed (带原因), 别的照常加载; 安装目录里与挂载的同 id 的不加载;
// id 是保留名字 (插件管理接口占着的) 的加载失败.
func TestStartupSkipsPluginsThatFailToLoad(t *testing.T) {
	old := manifestWait
	manifestWait = 300 * time.Millisecond
	t.Cleanup(func() { manifestWait = old })
	mounted, root := t.TempDir(), t.TempDir()
	good := writeUnit(t, filepath.Join(mounted, "good"), "good", `{}`)
	writeUnit(t, filepath.Join(root, "good"), "good", `{}`) // 与挂载的同 id
	mute := writeSilentPlugin(t, "mute")
	writeUnit(t, filepath.Join(root, "install"), "install", `{}`)
	begin := time.Now()
	h, _ := startManager(t, ManagerConfig{Mounted: []string{good, mute}, InstallRoot: root})
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("不回答的插件拖住了启动: %s", d)
	}
	got := installedList(t, h)
	if len(got) != 3 || got["good"].State != stateRunning || got["good"].Dir != good || got["good"].Removable {
		t.Fatalf("good 应加载着 (挂载的那份): %+v", got)
	}
	if got["mute"].State != stateFailed || !strings.Contains(got["mute"].Error, "did not answer with its manifest") || got["mute"].Since == nil {
		t.Fatalf("mute 应记成 failed: %+v", got["mute"])
	}
	if got["install"].State != stateFailed || !strings.Contains(got["install"].Error, "reserved") || !got["install"].Removable {
		t.Fatalf("保留的 id 应加载失败: %+v", got["install"])
	}
}

// 启动时装配是宽容的: 装不进去的插件 (这里是 Role 的提示词文件不在) 记成 failed, 子进程关掉, 别的照常装上.
func TestStartupAssemblySkipsAPluginThatFailsToAssemble(t *testing.T) {
	mounted := t.TempDir()
	good := writeUnit(t, filepath.Join(mounted, "good"), "good", `{agent:{roles:[{name:'w',promptFile:'w.md'}]}}`)
	if err := os.WriteFile(filepath.Join(good, "w.md"), []byte("提示词"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := writeUnit(t, filepath.Join(mounted, "bad"), "bad", `{agent:{roles:[{name:'w',promptFile:'missing.md'}]}}`)
	h := NewManager(ManagerConfig{Mounted: []string{bad, good}})
	h.LoadAll(context.Background())
	t.Cleanup(func() { h.Close(context.Background()) })
	badSidecar := sidecarOf(h, "bad")
	cat, _, err := h.Source().Assemble(contrib.Services{}, registry(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cat.Role("good:w"); !ok {
		t.Fatal("good 应装上")
	}
	if _, ok := cat.Role("bad:w"); ok {
		t.Fatal("bad 不该进目录")
	}
	got := installedList(t, h)
	if got["bad"].State != stateFailed || !strings.Contains(got["bad"].Error, "missing.md") {
		t.Fatalf("bad 应记成 failed: %+v", got["bad"])
	}
	if state, _, _ := badSidecar.State(); state != stateExited {
		t.Fatal("bad 的子进程应关掉")
	}
}

// 热重载只重启指纹变了的那个插件: 连续两次扫描一致才动手; 安装目录里新出现的加载, 删掉的移除.
func TestHotReloadRestartsOnlyTheChangedPlugin(t *testing.T) {
	root := t.TempDir()
	writeUnit(t, filepath.Join(root, "a"), "a", `{}`)
	writeUnit(t, filepath.Join(root, "b"), "b", `{}`)
	h, _ := startManager(t, ManagerConfig{InstallRoot: root})
	oldA, oldB := sidecarOf(h, "a"), sidecarOf(h, "b")
	tick := func() {
		prev := h.scan()
		h.syncDirs(prev, h.scan())
	}
	tick()
	if sidecarOf(h, "a") != oldA || sidecarOf(h, "b") != oldB {
		t.Fatal("没变的不该重载")
	}
	if err := os.WriteFile(filepath.Join(root, "a", "extra.js"), []byte("// 改了"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "b", "web", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b", "web", "dist", "index.js"), []byte("前端产物"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.syncDirs(map[string]string{}, h.scan()) // 只扫到一次: 不动手
	if sidecarOf(h, "a") != oldA {
		t.Fatal("只扫到一次不该动手")
	}
	tick()
	if sidecarOf(h, "a") == oldA || sidecarOf(h, "a") == nil || sidecarOf(h, "b") != oldB {
		t.Fatal("只有 a 应重载 (b 只改了前端产物)")
	}
	writeUnit(t, filepath.Join(root, "c"), "c", `{}`)
	tick()
	if sidecarOf(h, "c") == nil {
		t.Fatal("新出现的 c 应加载")
	}
	if err := os.RemoveAll(filepath.Join(root, "c")); err != nil {
		t.Fatal(err)
	}
	tick()
	if h.unitOf("c") != nil || sidecarOf(h, "a") == nil || sidecarOf(h, "b") != oldB {
		t.Fatal("删掉的 c 应移除, 别的不动")
	}
}

// 上传安装: 装不起来时旧版的目录原样换回, 旧进程照常应答, 不装配 (会话不动), 安装目录里不留临时目录; 装得起来时换上新版.
func TestInstallSwapsOnlyItsPlugin(t *testing.T) {
	root := t.TempDir()
	writeUnit(t, filepath.Join(root, "demo"), "demo", `{}`)
	writeUnit(t, filepath.Join(root, "other"), "other", `{}`)
	h, asm := startManager(t, ManagerConfig{InstallRoot: root})
	old, other := sidecarOf(h, "demo"), sidecarOf(h, "other")
	upload := func(version string, protocol int) *httptest.ResponseRecorder {
		meta := base64.StdEncoding.EncodeToString([]byte(`{"id":"demo","name":"demo","version":"` + version + `","protocol":` + strconv.Itoa(protocol) + `}`))
		w := httptest.NewRecorder()
		h.install(w, httptest.NewRequest(http.MethodPost, "/plugins/install", strings.NewReader(unitPlugin(`{}`)+"\n//@ocellus:meta:"+meta+"\n")))
		return w
	}
	if w := upload("2", Protocol+1); w.Code != http.StatusBadRequest {
		t.Fatalf("协议不对的新版: %d %s", w.Code, w.Body.String())
	}
	if raw, err := os.ReadFile(filepath.Join(root, "demo", "plugin.json")); err != nil || !strings.Contains(string(raw), `"version":"1"`) {
		t.Fatalf("旧版的目录应换回: %v %s", err, raw)
	}
	if sidecarOf(h, "demo") != old || asm.count() != 0 {
		t.Fatal("装不起来时旧进程照旧, 不装配")
	}
	var out string
	if err := old.proc.call(context.Background(), "ping", nil, nil, &out); err != nil || out != "ping" {
		t.Fatalf("旧进程照常应答: %q %v", out, err)
	}
	if names := dirNames(t, root); !slices.Equal(names, []string{"demo", "other"}) {
		t.Fatalf("安装目录里留了别的: %v", names)
	}
	if w := upload("2", Protocol); w.Code != http.StatusOK {
		t.Fatalf("新版: %d %s", w.Code, w.Body.String())
	}
	if raw, err := os.ReadFile(filepath.Join(root, "demo", "plugin.json")); err != nil || !strings.Contains(string(raw), `"version":"2"`) {
		t.Fatalf("新版应换到原处: %v %s", err, raw)
	}
	if sidecarOf(h, "demo") == old || sidecarOf(h, "other") != other || asm.count() != 1 {
		t.Fatal("只换 demo 的子进程, 装配一次")
	}
	if names := dirNames(t, root); !slices.Equal(names, []string{"demo", "other"}) {
		t.Fatalf("安装目录里留了别的: %v", names)
	}
}

// dirNames 是目录下的条目名 (含点开头的).
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// 卸载: 上传装的插件先挪到 .trash-*, 移除并装配成功再删, 挂载的不能卸载; 装配失败时目录挪回, 现状不动.
func TestUninstall(t *testing.T) {
	mounted, root := t.TempDir(), t.TempDir()
	m := writeUnit(t, filepath.Join(mounted, "m"), "m", `{}`)
	writeUnit(t, filepath.Join(root, "demo"), "demo", `{}`)
	h, asm := startManager(t, ManagerConfig{Mounted: []string{m}, InstallRoot: root})
	if w := post(h, http.MethodDelete, "/plugins/m"); w.Code != http.StatusBadRequest {
		t.Fatalf("挂载的不能卸载: %d", w.Code)
	}
	asm.fail = true
	if w := post(h, http.MethodDelete, "/plugins/demo"); w.Code != http.StatusInternalServerError {
		t.Fatalf("装配失败: %d %s", w.Code, w.Body.String())
	}
	if sidecarOf(h, "demo") == nil || !slices.Equal(dirNames(t, root), []string{"demo"}) {
		t.Fatal("装配失败时现状不动: 目录从 .trash-* 挪回")
	}
	asm.fail = false
	if w := post(h, http.MethodDelete, "/plugins/demo"); w.Code != http.StatusOK {
		t.Fatalf("卸载: %d %s", w.Code, w.Body.String())
	}
	if h.unitOf("demo") != nil || len(dirNames(t, root)) != 0 {
		t.Fatal("卸载之后单元与目录都不在 (.trash-* 也删了)")
	}
}

// 路由装配不了的插件在加载时就报错, 不等到装配目录时 panic 把宿主带崩: 启动时记成 failed, 重载回加载错误并记下, 别的插件不动.
func TestUnregistrableRoutesDoNotCrashTheHost(t *testing.T) {
	root := t.TempDir()
	writeUnit(t, filepath.Join(root, "demo"), "demo", `{window:{routes:[{name:'a',path:'items/{x}'},{name:'b',path:'items/{y}'}]}}`)
	h, _ := startManager(t, ManagerConfig{InstallRoot: root})
	if got := installedList(t, h); got["demo"].State != stateFailed || !strings.Contains(got["demo"].Error, "cannot be mounted") {
		t.Fatalf("启动时应记成 failed: %+v", got)
	}
	w := post(h, http.MethodPost, "/plugins/demo/reload")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cannot be mounted") {
		t.Fatalf("重载接口应回加载错误: %d %s", w.Code, w.Body.String())
	}
}

// 插件报告清单变了时由插件宿主重读: 还没接上模块时报没就绪, 没加载着的插件报错.
func TestRefreshNeedsTheAssemblyAndALoadedPlugin(t *testing.T) {
	h := NewManager(ManagerConfig{})
	if err := h.refresh(context.Background(), "kit"); err == nil || !strings.Contains(err.Error(), "not ready yet") {
		t.Fatalf("没接上模块时: %v", err)
	}
	h.Attach(&assembling{t: t})
	if err := h.refresh(context.Background(), "kit"); err == nil || !strings.Contains(err.Error(), "is not loaded") {
		t.Fatalf("没加载着: %v", err)
	}
}

// 启动时收拾上次没走完的安装与卸载: 写到一半的新包 (.tmp-*) 与等删的 (.trash-*) 删掉; 挪开的旧版 (.old-<id>-*) 在 <id> 不在时换回并加载,
// <id> 在时删掉.
func TestStartupCleansWhatAnUnfinishedInstallLeft(t *testing.T) {
	root := t.TempDir()
	writeUnit(t, filepath.Join(root, ".tmp-half-123"), "half", `{}`)
	writeUnit(t, filepath.Join(root, ".trash-gone-456"), "gone", `{}`)
	writeUnit(t, filepath.Join(root, ".old-my-plugin-789"), "my-plugin", `{}`) // 换上新包之前停下: my-plugin 不在
	writeUnit(t, filepath.Join(root, "kept"), "kept", `{}`)
	writeUnit(t, filepath.Join(root, ".old-kept-111"), "kept", `{}`) // 新包已换上: 旧版删掉
	h, _ := startManager(t, ManagerConfig{InstallRoot: root})
	if names := dirNames(t, root); !slices.Equal(names, []string{"kept", "my-plugin"}) {
		t.Fatalf("安装目录 = %v", names)
	}
	got := installedList(t, h)
	if len(got) != 2 || got["my-plugin"].State != stateRunning || got["kept"].State != stateRunning {
		t.Fatalf("换回的旧版应加载: %+v", got)
	}
}

// 内置 (挂载) 插件起不来时 MountedFailures 报出来, 入口据此退出; 上传安装的插件起不来只记成它自己的失败, 不在其中.
func TestOnlyMountedPluginsThatFailToStartAreReported(t *testing.T) {
	mounted, root := t.TempDir(), t.TempDir()
	good := writeUnit(t, filepath.Join(mounted, "good"), "good", `{}`)
	broken := filepath.Join(mounted, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "plugin.json"), []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(root, "uploaded")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "plugin.json"), []byte(`{"id":"uploaded","name":"u","version":"1","entry":"missing.js","protocol":8}`), 0o644); err != nil {
		t.Fatal(err)
	}

	h, _ := startManager(t, ManagerConfig{Mounted: []string{good}, InstallRoot: root})
	if err := h.MountedFailures(); err != nil {
		t.Fatalf("a failed uploaded plugin is not a built-in failure: %v", err)
	}
	if got := installedList(t, h)["uploaded"].State; got != "failed" {
		t.Fatalf("the uploaded plugin is recorded as failed: %q", got)
	}

	h2, _ := startManager(t, ManagerConfig{Mounted: []string{good, broken}})
	if err := h2.MountedFailures(); err == nil || !strings.Contains(err.Error(), broken) {
		t.Fatalf("an unreadable built-in plugin is reported: %v", err)
	}
}

// 清单变了之后的重读与重装配有自己的期限, 不随触发它的那次请求取消.
func TestRefreshOutlivesTheRequestThatTriggeredIt(t *testing.T) {
	h, asm := startManager(t, ManagerConfig{Mounted: []string{writeUnit(t, filepath.Join(t.TempDir(), "a"), "a", `{}`)}})
	before := asm.count()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 请求已经断开
	if err := h.refresh(ctx, "a"); err != nil {
		t.Fatalf("refresh after the request ended: %v", err)
	}
	if asm.count() != before+1 {
		t.Fatalf("reassembled %d times, want 1", asm.count()-before)
	}
}
