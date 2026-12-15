package plugin

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/clientscan"
)

func TestServeAsset(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(dir, "web", "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	const body = "export default {};\n"
	if err := os.WriteFile(filepath.Join(dist, "index.js"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// dist 外的敏感文件: 验证目录穿越取不到
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("TOPSECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &Manager{units: []*unit{{id: "demo", dir: dir}}}

	get := func(id, rest string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/plugins/"+id+"/assets/"+rest, nil)
		h.serveAsset(w, r, id, rest)
		return w
	}

	if w := get("demo", "index.js"); w.Code != http.StatusOK || w.Body.String() != body {
		t.Errorf("取 index.js: code=%d body=%q, 期望 200 与原文", w.Code, w.Body.String())
	}
	// JS 的 MIME 要让浏览器当 ES module
	if ct := get("demo", "index.js").Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("index.js Content-Type=%q, 期望含 javascript", ct)
	}
	// 产物设 no-cache: 刷新时校验到 reload 后的新码, 不吃启发式缓存
	if cc := get("demo", "index.js").Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("index.js Cache-Control=%q, 期望 no-cache", cc)
	}
	// HEAD 也走产物 (开发态的控制台靠它轮询修改时间, 见 runtime.ts): 200, 带 Last-Modified, 没有正文.
	// 处理器关着: 只有走产物路由的请求才回 200.
	head := httptest.NewRecorder()
	closed := NewManager(ManagerConfig{})
	closed.units, closed.closed = h.units, true
	closed.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/plugins/demo/assets/index.js", nil))
	if head.Code != http.StatusOK || head.Header().Get("Last-Modified") == "" || head.Body.Len() != 0 {
		t.Errorf("HEAD index.js: code=%d Last-Modified=%q body=%q, 期望 200, 有修改时间, 没有正文", head.Code, head.Header().Get("Last-Modified"), head.Body.String())
	}
	// 未知插件 -> 404
	if w := get("nope", "index.js"); w.Code != http.StatusNotFound {
		t.Errorf("未知插件: code=%d, 期望 404", w.Code)
	}
	// 空的文件名 -> 404, 不列出 web/dist 目录
	if w := get("demo", ""); w.Code != http.StatusNotFound {
		t.Errorf("空文件名: code=%d, 期望 404", w.Code)
	}
	// 目录穿越 (含 dist 内指向 dist 外的符号链接) -> 取不到 dist 外文件
	if err := os.Symlink("../../secret.txt", filepath.Join(dist, "link.txt")); err != nil {
		t.Fatal(err)
	}
	for _, rest := range []string{"../secret.txt", "../../secret.txt", "../../../etc/hosts", "link.txt"} {
		if w := get("demo", rest); w.Code == http.StatusOK && strings.Contains(w.Body.String(), "TOPSECRET") {
			t.Errorf("穿越 %q 取到了 dist 外文件", rest)
		}
	}
}

func TestParsePluginJS(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	src := []byte("console.log('backend');\n" +
		"//@ocellus:meta:" + b64([]byte(`{"id":"demo","name":"Demo","version":"1.2.3","protocol":8,"description":{"en":"Does demo things","zh-CN":"做演示的事"}}`)) + "\n" +
		"//@ocellus:file:web/dist/index.js:" + b64([]byte("export default {}")) + "\n" +
		"//@ocellus:file:prompts/x.md:" + b64([]byte("hello")) + "\n")
	pkg, err := parsePluginJS(src)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.id != "demo" || pkg.name != "Demo" || pkg.version != "1.2.3" || pkg.protocol != 8 {
		t.Errorf("meta 不对: %+v", pkg)
	}
	// 描述随包装上: 还原的 plugin.json 带着它, 两种语言各一份
	dest := t.TempDir()
	if err := writePluginDir(dest, pkg); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(dest)
	if err != nil || cfg.Description.In("en") != "Does demo things" || cfg.Description.In("zh-CN") != "做演示的事" {
		t.Errorf("装上的 plugin.json 的描述 = %+v, %v", cfg.Description, err)
	}
	if string(pkg.files["web/dist/index.js"]) != "export default {}" || string(pkg.files["prompts/x.md"]) != "hello" {
		t.Errorf("file 标记不对: %v", pkg.files)
	}
	if strings.Contains(string(pkg.entry), "@ocellus:") || strings.TrimSpace(string(pkg.entry)) != "console.log('backend');" {
		t.Errorf("entry 应去掉标记行只剩后端, 得 %q", pkg.entry)
	}
	if _, err := parsePluginJS([]byte("console.log(1)")); err == nil {
		t.Error("没有 //@ocellus:meta 标记应报错")
	}
	// 附带文件越出插件目录 (.., 绝对路径) 整包拒收, 不改写成目录内路径
	for _, rel := range []string{"../escape.js", "/etc/x", "web/../../x"} {
		if err := writePluginDir(t.TempDir(), pluginPkg{id: "demo", entry: []byte("//"), files: map[string][]byte{rel: []byte("x")}}); err == nil {
			t.Errorf("越界附带文件 %q 应拒收", rel)
		}
	}
}

// plugin.json 声明的路径 (entry, promptFile, skills, migrations) 只能落在插件目录内, 符号链接也不能带出去.
func TestPluginPathStaysInsideThePluginDirectory(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "host.md")
	if err := os.WriteFile(outside, []byte("host"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "in.md"), []byte("in"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "out.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("in.md", filepath.Join(dir, "alias.md")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"in.md", "alias.md", "missing.md"} {
		if _, err := pluginPath(dir, rel); err != nil {
			t.Errorf("%q 在插件目录内: %v", rel, err)
		}
	}
	for _, rel := range []string{"../host.md", outside, "out.md"} {
		if _, err := pluginPath(dir, rel); err == nil {
			t.Errorf("%q 越出插件目录, 应拒绝", rel)
		}
	}
}

// 上传安装按装配的规则 (ValidID) 校验插件 id: 装配会拒绝的 (下划线, 数字开头, 大写) 直接 400, 不写进安装目录.
func TestInstallRejectsIDsTheAssemblyRefuses(t *testing.T) {
	root := t.TempDir()
	h := &Manager{cfg: ManagerConfig{InstallRoot: root}}
	for _, id := range []string{"my_plugin", "1abc", "Demo"} {
		meta := base64.StdEncoding.EncodeToString([]byte(`{"id":"` + id + `","name":"x","version":"1"}`))
		w := httptest.NewRecorder()
		h.install(w, httptest.NewRequest(http.MethodPost, "/plugins/install", strings.NewReader("//@ocellus:meta:"+meta+"\n")))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid plugin id") {
			t.Errorf("id %q: 得到 %d %q, 应 400 拒绝", id, w.Code, w.Body.String())
		}
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Errorf("被拒绝的插件不该写进安装目录: %v", ents)
	}
}

// 上传的包传得比服务器的读超时慢也能读完: 读到了包, 才会按 id 拒绝 (超时的话是读请求体的错误).
func TestInstallOutlastsTheServerReadTimeout(t *testing.T) {
	h := &Manager{cfg: ManagerConfig{InstallRoot: t.TempDir()}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(h.install))
	srv.Config.ReadTimeout = 50 * time.Millisecond
	srv.Start()
	defer srv.Close()
	meta := base64.StdEncoding.EncodeToString([]byte(`{"id":"Bad","name":"x","version":"1"}`))
	body, send := io.Pipe()
	go func() {
		_, _ = send.Write([]byte("//@ocellus:meta:"))
		time.Sleep(200 * time.Millisecond)
		_, _ = send.Write([]byte(meta + "\n"))
		_ = send.Close()
	}()
	resp, err := http.Post(srv.URL, "text/javascript", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(got), "invalid plugin id") {
		t.Fatalf("慢上传应读完再按 id 拒绝: %d %s", resp.StatusCode, got)
	}
}

func TestUnderDir(t *testing.T) {
	if !underDir("/a/b", "/a/b/c") {
		t.Error("/a/b/c 应判为在 /a/b 内")
	}
	if underDir("/a/b", "/a/x") {
		t.Error("/a/x 不应在 /a/b 内")
	}
	if underDir("/a/b", "/a/b/../../etc") {
		t.Error("穿越路径不应判为在内")
	}
}

// 控制台 (apps/web/src) 对插件管理接口的调用都要落在这里的路由表 (Manager.Handler) 上, 连同方法. 它们在
// /api/v1/plugins/ 下 (插件宿主的入口, 路径相对于 /api/v1).
// 调用里的 {} 是插件 id; 单插件操作 (client.ts 的 pluginAction) 的第二段是动作, 三个动作都要有路由;
// 产物的地址 (runtime.ts 的 assetBase) 是前缀, 拼上文件名再查. 插件自己的路由 (/plugins/<id>/<sub>..., <sub> 不止一段且不是 assets)
// 由插件伺服, 不归管理接口, 这里不核对.
func TestClientCallsResolveToPluginManagementRoutes(t *testing.T) {
	calls, err := clientscan.Scan(filepath.Join("..", "..", "..", "..", "web", "src"))
	if err != nil {
		t.Fatal(err)
	}
	h := NewManager(ManagerConfig{})
	count := 0
	for _, c := range calls {
		rest, ok := strings.CutPrefix(c.Path, "/api/v1/plugins/")
		if !ok {
			continue
		}
		if segs := strings.Split(rest, "/"); len(segs) > 2 && segs[1] != "assets" {
			continue // 插件自己的路由
		}
		count++
		each := []clientscan.Call{c}
		switch {
		case c.Path == "/api/v1/plugins/{}/{}":
			each = nil
			for _, action := range []string{"enable", "disable", "reload"} {
				e := c
				e.Path = "/api/v1/plugins/{}/" + action
				each = append(each, e)
			}
		case strings.HasSuffix(c.Path, "/assets"):
			each[0].Path += "/index.js"
		}
		for _, e := range each {
			if !clientscan.Routed(h, e, "/api/v1") {
				t.Errorf("%s: 插件管理的路由表里没有这条路由 (路径或方法不对)", e)
			}
		}
	}
	if count < 5 {
		t.Fatalf("只核对了 %d 处对插件管理接口的调用: 扫描根或识别变了", count)
	}
}

// 管理接口只认 /plugins/ 下的精确路径, 插件自己的路由 (/plugins/<id>/<path>, 哪怕末段叫 enable) 不归它 (交给现行的目录, 这里没有目录).
// 管理器关着时管理接口回 "Ocellus is shutting down" (上传安装先查安装目录), 不归它的回 404, 借此看请求落到了哪里.
func TestManagementRoutesMatchExactPaths(t *testing.T) {
	h := NewManager(ManagerConfig{})
	h.closed = true
	for _, c := range []struct{ method, path, want string }{
		{http.MethodPost, "/plugins/reassemble", "404 page not found"},
		{http.MethodPost, "/plugins/install", "no writable install directory"},
		{http.MethodPost, "/plugins/motive/enable", "Ocellus is shutting down"},
		{http.MethodPost, "/plugins/motive/disable", "Ocellus is shutting down"},
		{http.MethodPost, "/plugins/motive/reload", "Ocellus is shutting down"},
		{http.MethodDelete, "/plugins/motive", "Ocellus is shutting down"},
		{http.MethodPost, "/plugins/motive/workspaces/7/reassemble", "404 page not found"},
		{http.MethodPost, "/plugins/motive/workspaces/7/enable", "404 page not found"},
		{http.MethodDelete, "/plugins/motive/workspaces/7", "404 page not found"},
		{http.MethodGet, "/plugins/motive/installed", "404 page not found"},
		{http.MethodPost, "/js/install", "404 page not found"},
		{http.MethodPost, "/js/motive/enable", "404 page not found"},
		{http.MethodDelete, "/js/motive", "404 page not found"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s: 得到 %d %q, 应落到回答 %q 的分支", c.method, c.path, w.Code, w.Body.String(), c.want)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/plugins/installed", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Errorf("GET /plugins/installed 列已安装的插件: %d %s", w.Code, w.Body.String())
	}
}

// 包里带了 migrations/ 下的文件, 还原出的 plugin.json 声明迁移目录; 没带就不声明.
func TestWritePluginDirDeclaresCarriedMigrations(t *testing.T) {
	read := func(files map[string][]byte) Config {
		t.Helper()
		dest := t.TempDir()
		if err := writePluginDir(dest, pluginPkg{id: "demo", protocol: Protocol, entry: []byte("//"), files: files}); err != nil {
			t.Fatal(err)
		}
		cfg, err := ReadConfig(dest)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if cfg := read(map[string][]byte{"migrations/00001_init.sql": []byte("-- +goose Up\n")}); cfg.Migrations != "migrations" {
		t.Errorf("migrations = %q, want migrations", cfg.Migrations)
	}
	if cfg := read(map[string][]byte{"web/dist/index.js": []byte("")}); cfg.Migrations != "" {
		t.Errorf("migrations = %q without carried migrations, want empty", cfg.Migrations)
	}
}

// 关闭有界: 先记下已关 (之后的装卸立刻被拒), 在途的装卸等到 ctx 的期限就不等, 各插件的子进程并行关掉.
func TestCloseIsBoundedByItsContext(t *testing.T) {
	t.Cleanup(setDrainWait(time.Second))
	a, b := slowPlugin(t, 0, 0), slowPlugin(t, 0, 0)
	for _, p := range []*process{a, b} {
		go func() { _ = p.call(context.Background(), "hang", nil, nil, nil) }()
	}
	time.Sleep(100 * time.Millisecond)
	h := &Manager{units: []*unit{{id: "a", sidecar: &Sidecar{proc: a}}, {id: "b", sidecar: &Sidecar{proc: b}}}}
	h.reloadMu.Lock() // 一次还没做完的装卸
	defer h.reloadMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	done := make(chan struct{})
	go func() { h.Close(ctx); close(done) }()
	waitUntil(t, "the host to refuse operations while Close waits", func() bool { return h.closedErr() != nil })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for the plugin operation beyond its context")
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Fatalf("the plugins should close in parallel, Close took %s", d)
	}
	for _, p := range []*process{a, b} {
		if state, _, _ := p.state(); state != stateExited {
			t.Fatalf("plugin state after Close = %s", state)
		}
	}
}
