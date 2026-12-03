package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 带着 MCPCLIENT_TEST_SERVER=1 启动的测试二进制就是 stdio 服务器; 带着 MCPCLIENT_TEST_CRASH=1 的启动就崩.
// 这两个变量只经服务器配置里的环境变量传给子进程, 所以同时验证了环境变量的传递.
func TestMain(m *testing.M) {
	if os.Getenv("MCPCLIENT_TEST_SERVER") == "1" {
		if err := testServer().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("MCPCLIENT_TEST_CRASH") == "1" {
		fmt.Fprintln(os.Stderr, "boom: 启动就崩")
		os.Exit(3)
	}
	os.Exit(m.Run())
}

type textIn struct {
	Text string `json:"text"`
}

type nameIn struct {
	Name string `json:"name"`
}

func reply(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func testServer() *mcp.Server {
	return newTestServer(&mcp.ServerOptions{Instructions: "先调 echo 再调别的."})
}

func newTestServer(opts *mcp.ServerOptions) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, opts)
	mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "原样返回", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, in textIn) (*mcp.CallToolResult, any, error) {
			return reply("echo: " + in.Text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "env", Description: "读环境变量"},
		func(_ context.Context, _ *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
			return reply(in.Name + "=" + os.Getenv(in.Name)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "fail", Description: "总是报错"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "不行"}}}, nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "exit", Description: "进程退出"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			os.Exit(0)
			return nil, nil, nil
		})
	return s
}

// testStore 给每个用例一个空库 (测试独占的 schema, 见 storetest).
func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

var testKey = []byte("0123456789abcdef0123456789abcdef")

func newManager(t *testing.T) *Manager {
	t.Helper()
	m := New(testStore(t), testKey, t.TempDir())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m.Close(ctx)
	})
	return m
}

func saveServer(t *testing.T, m *Manager, id int64, in Input) *View {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	v, err := m.Save(ctx, id, in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ptr(s string) *string { return &s }

// testEnv 是工具看到的会话: 工作目录与工作空间目录是同一个临时目录.
type testEnv struct{ root *fsx.Root }

func (testEnv) SessionID() int64                                       { return 1 }
func (testEnv) WorkspaceID() int64                                     { return 1 }
func (testEnv) OutputLimit() int                                       { return 30_000 }
func (testEnv) LastSeen(context.Context, string) (string, bool, error) { return "", false, nil }
func (testEnv) PublishOutput(context.Context, string)                  {}
func (e testEnv) Workspace() tool.Workspace                            { return testWS(e) }

type testWS struct{ root *fsx.Root }

func (w testWS) Root() *fsx.Root    { return w.root }
func (w testWS) Ocellus() *fsx.Root { return w.root }
func (w testWS) OcellusPath(rel string) string {
	return filepath.Join(w.root.Dir, filepath.FromSlash(rel))
}
func (testWS) Box() *sandbox.Box { return nil }
func (w testWS) Files() fsx.FS {
	if w.root == nil {
		return nil
	}
	return w.root
}
func (testWS) Fetch(ctx context.Context, url string) (*web.Page, error) { return web.Get(ctx, url) }

func find(m *Manager, name string) (tool.Def, bool) {
	for _, d := range m.Tools() {
		if d.Name == name {
			return d, true
		}
	}
	return tool.Def{}, false
}

func callTool(t *testing.T, m *Manager, name, input string) tool.Result {
	t.Helper()
	d, ok := find(m, name)
	if !ok {
		t.Fatalf("没有工具 %s: %v", name, toolNames(m))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return d.Call(ctx, testEnv{&fsx.Root{Dir: t.TempDir()}}, json.RawMessage(input))
}

func toolNames(m *Manager) []string {
	var out []string
	for _, d := range m.Tools() {
		out = append(out, d.Name)
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("等不到: %s", what)
}

// serve 起测试服务器. 要在 newManager 之前调用: 关闭先于 Manager 注册, 后于它执行, 服务器关闭要等客户端的长连接先断开.
func serve(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// streamable 是 srv 的 Streamable HTTP 处理器.
func streamable(srv *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
}

// http (Streamable HTTP): 保存就连上, 工具以 mcp__<名字>__ 开头交给会话, 每个请求带着配置的请求头; 请求头的值不出接口.
// 改配置时不传请求头保留原值; 服务器的使用说明进系统提示的那一节.
func TestHTTPServerToolsCarryTheConfiguredHeaders(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	srv := testServer()
	h := streamable(srv)
	ts := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer t0ken-value" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	m := newManager(t)

	v := saveServer(t, m, 0, Input{Name: "remote", Transport: TransportHTTP, URL: ts.URL, Headers: ptr("Authorization: Bearer t0ken-value\n# 注释\nX-Team: red"), Enabled: true})
	if v.State != StateConnected || len(v.Tools) != 4 {
		t.Fatalf("保存就连上, 列出工具: %+v", v.Status)
	}
	if !slices.Equal(v.HeaderNames, []string{"Authorization", "X-Team"}) {
		t.Fatalf("请求头只给名字: %v", v.HeaderNames)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "t0ken") {
		t.Fatalf("请求头的值不出接口: %s", raw)
	}
	if d, _ := find(m, "mcp__remote__echo"); !d.ReadOnly || d.Description != "原样返回" {
		t.Fatalf("服务器声明只读的工具并发执行, 带上说明: %+v", d)
	}
	if res := callTool(t, m, "mcp__remote__echo", `{"text":"hi"}`); res.IsError || res.Output != "echo: hi" {
		t.Fatalf("调用工具: %+v", res)
	}
	if res := callTool(t, m, "mcp__remote__fail", ``); !res.IsError || res.Output != "不行" {
		t.Fatalf("工具报的错交回模型, 没有入参也能调: %+v", res)
	}
	if got := m.Instructions(); got["remote"] != "先调 echo 再调别的." {
		t.Fatalf("服务器的使用说明: %q", got)
	}

	v = saveServer(t, m, v.ID, Input{Name: "remote", Transport: TransportHTTP, URL: ts.URL, Timeout: 90, Enabled: true})
	if v.State != StateConnected || v.TimeoutSec != 90 || len(v.HeaderNames) != 2 {
		t.Fatalf("不传请求头保留原值, 重新连上: %+v", v)
	}
	if d, _ := find(m, "mcp__remote__echo"); d.Timeout != 90*time.Second {
		t.Fatalf("工具超时: %v", d.Timeout)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auth) == 0 || slices.ContainsFunc(auth, func(a string) bool { return a != "Bearer t0ken-value" }) {
		t.Fatalf("每个请求都带着请求头: %v", auth)
	}
}

// sse (MCP 2024-11-05 规范的 HTTP+SSE 传输) 同样能连上与调用. 服务器不推送工具变化: go-sdk 自带的 SSE 服务端关会话时不结束挂着的
// subscriptions/listen, 测试服务器关不掉; 客户端照常收尾.
func TestSSEServer(t *testing.T) {
	srv := newTestServer(&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	ts := serve(t, mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	m := newManager(t)
	v := saveServer(t, m, 0, Input{Name: "legacy", Transport: TransportSSE, URL: ts.URL, Enabled: true})
	if v.State != StateConnected {
		t.Fatalf("连上: %+v", v.Status)
	}
	if res := callTool(t, m, "mcp__legacy__echo", `{"text":"sse"}`); res.Output != "echo: sse" {
		t.Fatalf("调用工具: %+v", res)
	}
}

// stdio: 进程只带着配置的环境变量与少数基础变量, 不继承 Ocellus 的环境; 工作目录是它自己的; 进程退出后自动重连.
func TestStdioServerGetsOnlyItsOwnEnvironmentAndIsRestarted(t *testing.T) {
	t.Setenv("OCELLUS_TEST_SECRET", "hunter2")
	m := newManager(t)
	v := saveServer(t, m, 0, Input{Name: "local", Transport: TransportStdio, Command: os.Args[0],
		Env: ptr("MCPCLIENT_TEST_SERVER=1\nTOKEN=s3cr3t-value"), Enabled: true})
	if v.State != StateConnected {
		t.Fatalf("连上: %+v", v.Status)
	}
	if !slices.Equal(v.EnvNames, []string{"MCPCLIENT_TEST_SERVER", "TOKEN"}) {
		t.Fatalf("环境变量只给名字: %v", v.EnvNames)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "s3cr3t") {
		t.Fatalf("环境变量的值不出接口: %s", raw)
	}
	if res := callTool(t, m, "mcp__local__env", `{"name":"TOKEN"}`); res.Output != "TOKEN=s3cr3t-value" {
		t.Fatalf("配置的环境变量: %+v", res)
	}
	if res := callTool(t, m, "mcp__local__env", `{"name":"OCELLUS_TEST_SECRET"}`); res.Output != "OCELLUS_TEST_SECRET=" {
		t.Fatalf("不继承 Agent 的环境: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "local")); err != nil {
		t.Fatalf("自己的工作目录: %v", err)
	}

	if res := callTool(t, m, "mcp__local__exit", ``); !res.IsError {
		t.Fatalf("进程退出, 这次调用报错: %+v", res)
	}
	waitFor(t, "进程退出后重连, 照常调用", func() bool {
		d, ok := find(m, "mcp__local__echo")
		return ok && d.Call(context.Background(), testEnv{}, json.RawMessage(`{"text":"again"}`)).Output == "echo: again"
	})
}

// stdio 起不来: 状态是连接失败, 错误里带着 stderr 的末尾; 工具不交给会话.
func TestStdioFailureShowsStderr(t *testing.T) {
	m := newManager(t)
	v := saveServer(t, m, 0, Input{Name: "broken", Transport: TransportStdio, Command: os.Args[0], Env: ptr("MCPCLIENT_TEST_CRASH=1"), Enabled: true})
	if v.State != StateFailed || !strings.Contains(v.Error, "boom: 启动就崩") {
		t.Fatalf("连接失败带着 stderr: %+v", v.Status)
	}
	if len(m.Tools()) != 0 {
		t.Fatalf("没连上就没有工具: %v", toolNames(m))
	}
	v = saveServer(t, m, 0, Input{Name: "missing", Transport: TransportStdio, Command: "ocellus-no-such-command", Enabled: true})
	if v.State != StateFailed || !strings.Contains(v.Error, "ocellus-no-such-command") {
		t.Fatalf("命令找不到: %+v", v.Status)
	}
}

// 服务器通知工具变了, 下一轮就是新的工具清单.
func TestToolListChangesAreSeen(t *testing.T) {
	srv := testServer()
	ts := serve(t, streamable(srv))
	m := newManager(t)
	saveServer(t, m, 0, Input{Name: "remote", Transport: TransportHTTP, URL: ts.URL, Enabled: true})
	mcp.AddTool(srv, &mcp.Tool{Name: "later.tool", Description: "后来加的"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return reply("later"), nil, nil
		})
	waitFor(t, "新加的工具", func() bool { _, ok := find(m, "mcp__remote__later_tool"); return ok })
	if res := callTool(t, m, "mcp__remote__later_tool", `{}`); res.Output != "later" {
		t.Fatalf("规整过名字的工具照原名调用: %+v", res)
	}
}

// 停用与删除: 工具从下一轮起不提供, 已经交给会话的工具报错; 重名拒绝; 换了传输方式, 另一种的凭据清掉.
func TestDisableDeleteRenameAndTransportSwitch(t *testing.T) {
	srv := testServer()
	ts := serve(t, streamable(srv))
	m := newManager(t)
	ctx := context.Background()
	v := saveServer(t, m, 0, Input{Name: "a", Transport: TransportHTTP, URL: ts.URL, Headers: ptr("X-A: 1"), Enabled: true})
	held, _ := find(m, "mcp__a__echo")

	if _, err := m.Save(ctx, 0, Input{Name: "a", Transport: TransportHTTP, URL: ts.URL, Enabled: true}); !errors.Is(err, ErrExists) {
		t.Fatalf("重名: %v", err)
	}
	v = saveServer(t, m, v.ID, Input{Name: "a", Transport: TransportHTTP, URL: ts.URL, Enabled: false})
	if v.State != StateDisabled || len(m.Tools()) != 0 || len(m.Instructions()) != 0 {
		t.Fatalf("停用: %+v %v", v.Status, toolNames(m))
	}
	if res := held.Call(ctx, testEnv{}, nil); !res.IsError || !strings.Contains(res.Output, "was removed or disabled") {
		t.Fatalf("已经交给会话的工具: %+v", res)
	}

	v = saveServer(t, m, v.ID, Input{Name: "b", Transport: TransportStdio, Command: os.Args[0], Env: ptr("MCPCLIENT_TEST_SERVER=1"), Enabled: true})
	if len(v.HeaderNames) != 0 || !slices.Equal(v.EnvNames, []string{"MCPCLIENT_TEST_SERVER"}) || v.URL != "" {
		t.Fatalf("换成 stdio, 请求头与地址清掉: %+v", v)
	}
	if _, ok := find(m, "mcp__b__echo"); !ok {
		t.Fatalf("改名之后工具名跟着改: %v", toolNames(m))
	}

	if err := m.Delete(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.Servers(ctx); len(list) != 0 || len(m.Tools()) != 0 {
		t.Fatalf("删除: %v %v", list, toolNames(m))
	}
	if err := m.Delete(ctx, v.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("删两次: %v", err)
	}
	if _, err := m.Reconnect(ctx, v.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("重连不存在的: %v", err)
	}
}

// 重启 (新的 Manager) 按库里的配置连接; 凭据解不开时不去连, 状态说明原因.
func TestStartConnectsSavedServersAndReportsUndecryptableSecrets(t *testing.T) {
	srv := testServer()
	ts := serve(t, streamable(srv))
	st := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	first := New(st, testKey, "")
	if _, err := first.Save(ctx, 0, Input{Name: "remote", Transport: TransportHTTP, URL: ts.URL, Headers: ptr("X-A: 1"), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	first.Close(ctx)

	again := New(st, testKey, "")
	defer again.Close(ctx)
	if err := again.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "启动时按库里的配置连接", func() bool { _, ok := find(again, "mcp__remote__echo"); return ok })

	other := New(st, []byte("fedcba9876543210fedcba9876543210"), "")
	defer other.Close(ctx)
	if err := other.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "解不开的凭据", func() bool {
		list, _ := other.Servers(ctx)
		return len(list) == 1 && list[0].State == StateFailed && strings.Contains(list[0].Error, "cannot decrypt the stored headers")
	})
}

func TestInputValidation(t *testing.T) {
	for _, in := range []Input{
		{Name: "bad name", Transport: TransportHTTP, URL: "http://x"},
		{Name: strings.Repeat("a", 33), Transport: TransportHTTP, URL: "http://x"},
		{Name: "a", Transport: "ws", URL: "http://x"},
		{Name: "a", Transport: TransportStdio},
		{Name: "a", Transport: TransportStdio, Command: "x", Args: []string{"a\nb"}},
		{Name: "a", Transport: TransportStdio, Command: "x", Env: ptr("1BAD=x")},
		{Name: "a", Transport: TransportStdio, Command: "x", Env: ptr("NOVALUE")},
		{Name: "a", Transport: TransportHTTP, URL: "ftp://x"},
		{Name: "a", Transport: TransportHTTP, URL: "http://"},
		{Name: "a", Transport: TransportSSE, URL: "http://x", Headers: ptr("Bad Header: x")},
		{Name: "a", Transport: TransportSSE, URL: "http://x", Headers: ptr("no colon")},
		{Name: "a", Transport: TransportHTTP, URL: "http://x", Timeout: -1},
	} {
		if _, err := in.server(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v 应不合规: %v", in, err)
		}
	}
	s, err := Input{Name: " ok_1-a ", Transport: TransportHTTP, URL: " https://x/mcp ", Command: "ignored", Args: []string{"ignored"}}.server()
	if err != nil || s.Name != "ok_1-a" || s.URL != "https://x/mcp" || s.Command != "" || len(s.Args) != 0 {
		t.Fatalf("只留这种传输用得到的字段: %+v %v", s, err)
	}
}

func TestToolNameFitsTheModelAPI(t *testing.T) {
	if got := ToolName("github", "create_issue"); got != "mcp__github__create_issue" {
		t.Fatal(got)
	}
	if got := ToolName("x", "a.b/c d"); got != "mcp__x__a_b_c_d" {
		t.Fatal(got)
	}
	long1, long2 := ToolName("server", strings.Repeat("t", 80)+"1"), ToolName("server", strings.Repeat("t", 80)+"2")
	if len(long1) != maxToolName || long1 == long2 || !strings.HasPrefix(long1, "mcp__server__ttt") {
		t.Fatalf("太长的名字截短, 靠哈希区分: %s %s", long1, long2)
	}
}

func TestSchemaIsAlwaysAnObject(t *testing.T) {
	if got := string(schema(nil)); got != `{"type":"object","properties":{}}` {
		t.Fatal(got)
	}
	if got := string(schema(map[string]any{"properties": map[string]any{}})); got != `{"properties":{},"type":"object"}` {
		t.Fatal(got)
	}
}

// 图片存进工作空间目录并交给模型看, 资源与结构化内容写成文字, 什么都没有时给一句说明.
func TestResultConversion(t *testing.T) {
	root := &fsx.Root{Dir: t.TempDir()}
	png := []byte("\x89PNG\r\n\x1a\nfake")
	res := result(testEnv{root}, "srv", &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: "截图如下"},
		&mcp.ImageContent{Data: png, MIMEType: "image/png"},
		&mcp.ResourceLink{Name: "report", URI: "file:///r.txt"},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "mem://a", Text: "内嵌的文字"}},
	}})
	if len(res.Media) != 1 || res.Media[0].MediaType != "image/png" || !strings.HasPrefix(res.Media[0].Path, filepath.Join(root.Dir, layout.Media)+"/") {
		t.Fatalf("图片: %+v", res)
	}
	if b, err := os.ReadFile(res.Media[0].Path); err != nil || string(b) != string(png) {
		t.Fatalf("图片存进工作空间: %v", err)
	}
	for _, want := range []string{"截图如下", "[image: " + res.Media[0].Path + "]", "[resource: report file:///r.txt]", "[resource: mem://a]\n内嵌的文字"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("结果里应有 %q: %q", want, res.Output)
		}
	}
	if res := result(testEnv{}, "srv", &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: png, MIMEType: "image/png"}}}); len(res.Media) != 0 || !strings.Contains(res.Output, "not saved") {
		t.Fatalf("没有工作空间时说明存不下: %+v", res)
	}
	if res := result(testEnv{}, "srv", &mcp.CallToolResult{StructuredContent: map[string]any{"n": 1}}); res.Output != `{"n":1}` {
		t.Fatalf("只有结构化内容: %+v", res)
	}
	if res := result(testEnv{}, "srv", &mcp.CallToolResult{}); res.Output != "(the tool returned no content)" {
		t.Fatalf("没有内容: %+v", res)
	}
}

func TestStderrTailKeepsWholeCharacters(t *testing.T) {
	var tl tail
	fmt.Fprint(&tl, strings.Repeat("好", stderrTail)) // 每个字 3 个字节, 截断处切开一个字
	got := tl.String()
	if !strings.HasPrefix(got, "好") || len(got) > stderrTail {
		t.Fatalf("留下末尾的完整字符: %d 字节", len(got))
	}
}
