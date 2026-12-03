package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/procenv"
)

var reconnect = backoff.Policy{Initial: 2 * time.Second, Max: 5 * time.Minute}

const (
	// connectTimeout 涵盖进程启动 (含 npx 首次拉包), 握手与列出工具.
	connectTimeout  = 60 * time.Second
	maxDescription  = 2048
	maxInstructions = 4096
	// maxToolName 为模型 API 允许的工具名上限 (OpenAI 兼容接口为 64).
	maxToolName = 64
	stderrTail  = 2048
	// Dir 为非图片/PDF 二进制工具结果在工作空间内的存放目录.
	Dir = layout.MCP
)

var unsafeRE = regexp.MustCompile(`[^A-Za-z0-9_-]`)

type callFunc func(ctx context.Context, env tool.Env, id int64, server, name string, input []byte) tool.Result

// conn 维护单个启用服务器的常驻连接与退避重连循环.
type conn struct {
	srv     store.MCPServer
	env     string
	headers http.Header
	dir     string
	broken  error
	callFn  callFunc

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{} // 协程退出 (含 stdio 子进程结束) 时关闭
	tried     chan struct{} // 首次连接得出结果时关闭
	triedOnce sync.Once

	mu           sync.Mutex // 保护以下状态与会话快照字段
	state        string
	err          string
	session      *mcp.ClientSession
	defs         []tool.Def
	infos        []ToolInfo
	instructions string
	onChange     func()
}

func newConn(s store.MCPServer, call callFunc) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &conn{
		srv: s, callFn: call, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), tried: make(chan struct{}), state: StateConnecting, infos: []ToolInfo{},
	}
}

func (c *conn) stop() { c.cancel() }

func (c *conn) markTried() { c.triedOnce.Do(func() { close(c.tried) }) }

// run 等待前一条连接 prev 完全退出后再建连, 确保同一服务器不会并发运行两份进程.
func (c *conn) run(prev *conn) {
	defer close(c.done)
	defer c.markTried()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("MCP connection goroutine panicked", "server", c.srv.Name, "panic", r)
			c.setFailed(fmt.Errorf("internal error: %v", r))
		}
	}()
	if prev != nil {
		select {
		case <-prev.done:
		case <-c.ctx.Done():
			return
		}
	}
	if c.broken != nil {
		c.setFailed(c.broken)
		return
	}
	failures := 0
	for {
		connected, err := c.attempt()
		if c.ctx.Err() != nil {
			return
		}
		c.setFailed(err)
		c.markTried()
		if connected {
			failures = 0 // 曾成功建连则重置退避计数
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(reconnect.Delay(failures)):
		}
		failures++
	}
}

func (c *conn) attempt() (connected bool, err error) {
	c.setState(StateConnecting, "")
	// SSE 长连接绑定在 Connect 传入的 ctx 上, 因此仅用独立定时器限制握手阶段超时.
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	t, err := c.transport()
	if err != nil {
		return false, err
	}
	timer := time.AfterFunc(connectTimeout, cancel)
	cs, err := c.client().Connect(ctx, t.transport, nil)
	var tools []*mcp.Tool
	if err == nil {
		tools, err = listTools(ctx, cs)
	}
	if !timer.Stop() {
		err = fmt.Errorf("not connected within %s", connectTimeout)
	}
	if err != nil {
		if cs != nil {
			_ = cs.Close()
		}
		t.cleanup()
		return false, t.explain(err)
	}
	c.connected(cs, tools, false)
	c.markTried()
	closed := make(chan error, 1)
	go func() { closed <- cs.Wait() }()
	select {
	case err = <-closed:
	case <-c.ctx.Done():
		err = c.ctx.Err()
	}
	c.mu.Lock()
	c.session, c.defs, c.infos = nil, nil, []ToolInfo{}
	c.mu.Unlock()
	_ = cs.Close()
	t.cleanup()
	if err == nil {
		err = errors.New("the server closed the connection")
	}
	return true, t.explain(fmt.Errorf("the connection broke: %w", err))
}

func (c *conn) client() *mcp.Client {
	return mcp.NewClient(&mcp.Implementation{Name: "ocellus", Title: "Ocellus", Version: "1.0.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
		ToolListChangedHandler: func(_ context.Context, req *mcp.ToolListChangedRequest) {
			go c.refresh(req.Session)
		},
	})
}

func (c *conn) refresh(cs *mcp.ClientSession) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("MCP tool refresh panicked", "server", c.srv.Name, "panic", r)
		}
	}()
	ctx, cancel := context.WithTimeout(c.ctx, connectTimeout)
	defer cancel()
	tools, err := listTools(ctx, cs)
	if err != nil {
		slog.Warn("MCP server reported changed tools; listing them again failed", "server", c.srv.Name, "err", err)
		return
	}
	c.connected(cs, tools, true)
}

func listTools(ctx context.Context, cs *mcp.ClientSession) ([]*mcp.Tool, error) {
	var out []*mcp.Tool
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("list tools: %w", err)
		}
		out = append(out, t)
	}
	return out, nil
}

// connected 在 c.mu 下更新会话与工具快照; current 为 true 时仅当 cs 仍是现行会话才写入, 避免断连后被迟到的刷新覆盖.
func (c *conn) connected(cs *mcp.ClientSession, tools []*mcp.Tool, current bool) {
	defs := make([]tool.Def, 0, len(tools))
	infos := make([]ToolInfo, 0, len(tools))
	for _, t := range tools {
		d := c.def(t)
		defs = append(defs, d)
		infos = append(infos, ToolInfo{Name: d.Name, Description: d.Description, ReadOnly: d.ReadOnly})
	}
	var instructions string
	if res := cs.InitializeResult(); res != nil {
		instructions = clip.Runes(strings.TrimSpace(res.Instructions), maxInstructions)
	}
	c.mu.Lock()
	if current && c.session != cs {
		c.mu.Unlock()
		return
	}
	c.state, c.err, c.session, c.defs, c.infos, c.instructions = StateConnected, "", cs, defs, infos, instructions
	c.mu.Unlock()
	c.changed()
}

func (c *conn) setState(state, msg string) {
	c.mu.Lock()
	c.state, c.err = state, msg
	c.mu.Unlock()
	c.changed()
}

func (c *conn) changed() {
	if c.onChange != nil {
		c.onChange()
	}
}

func (c *conn) setFailed(err error) { c.setState(StateFailed, err.Error()) }

func (c *conn) status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{State: c.state, Error: c.err, Tools: slices.Clone(c.infos)}
}

func (c *conn) connectedDefs() []tool.Def {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateConnected {
		return nil
	}
	return c.defs
}

func (c *conn) connectedInstructions() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateConnected {
		return ""
	}
	return c.instructions
}

func (c *conn) def(t *mcp.Tool) tool.Def {
	desc := clip.Runes(strings.TrimSpace(t.Description), maxDescription)
	if desc == "" {
		desc = t.Title
	}
	id, server, remote, call := c.srv.ID, c.srv.Name, t.Name, c.callFn
	return tool.Def{
		Name: ToolName(server, remote), Description: desc, Schema: schema(t.InputSchema),
		// ReadOnlyHint 仅控制同批次并发调度, 不授予额外权限.
		ReadOnly: t.Annotations != nil && t.Annotations.ReadOnlyHint,
		Timeout:  time.Duration(c.srv.TimeoutSec) * time.Second,
		Call: func(ctx context.Context, env tool.Env, input json.RawMessage) tool.Result {
			return call(ctx, env, id, server, remote, input)
		},
	}
}

type callScopeKey struct{}

type callScope struct {
	workspaceID int64
	sessionID   int64
}

func (c *conn) call(ctx context.Context, env tool.Env, name string, input []byte) tool.Result {
	c.mu.Lock()
	cs, msg := c.session, c.err
	c.mu.Unlock()
	if cs == nil {
		if msg == "" {
			msg = "connecting"
		}
		return tool.Errorf("MCP server %s is not connected (%s); try again later", c.srv.Name, msg)
	}
	args := json.RawMessage(input)
	if t := bytes.TrimSpace(input); len(t) == 0 || string(t) == "null" {
		args = json.RawMessage(`{}`)
	}
	if env != nil {
		ctx = context.WithValue(ctx, callScopeKey{}, callScope{
			workspaceID: env.WorkspaceID(),
			sessionID:   env.SessionID(),
		})
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		if errors.Is(err, mcp.ErrConnectionClosed) {
			go cs.Close() // 主动关闭已断会话以触发重连循环
		}
		return tool.Errorf("MCP server %s: calling %s failed: %v", c.srv.Name, name, err)
	}
	return result(env, c.srv.Name, res)
}

// ToolName 生成规范工具名 mcp__<server>__<tool>, 替换非法字符并在超出 maxToolName 时附加原名短哈希截断.
func ToolName(server, name string) string {
	full := tool.MCPPrefix + server + "__" + unsafeRE.ReplaceAllString(name, "_")
	if len(full) <= maxToolName {
		return full
	}
	sum := sha256.Sum256([]byte(name))
	return full[:maxToolName-9] + "_" + hex.EncodeToString(sum[:4])
}

func schema(in any) json.RawMessage {
	empty := json.RawMessage(`{"type":"object","properties":{}}`)
	m, _ := in.(map[string]any)
	if m == nil {
		return empty
	}
	if _, ok := m["type"]; !ok {
		m["type"] = "object"
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return empty
	}
	return raw
}

// result 转换 MCP 工具结果: 图片与 PDF 经 tool.SaveMedia 冻结供模型直读, 其余二进制写入工作空间 Dir.
func result(env tool.Env, server string, res *mcp.CallToolResult) tool.Result {
	var parts []string
	var media []tool.Media
	file := func(kind, mimeType string, data []byte) {
		var p string
		var err error
		if mt := tool.MediaTypeOf(extension(mimeType)); mt != "" {
			var m tool.Media
			if m, err = tool.SaveMedia(env.Workspace(), mt, data); err == nil {
				p = m.Path
				media = append(media, m)
			}
		} else {
			p, err = save(env, server, mimeType, data)
		}
		if err != nil {
			parts = append(parts, fmt.Sprintf("[%s not saved: %v]", kind, err))
			return
		}
		parts = append(parts, fmt.Sprintf("[%s: %s]", kind, p))
	}
	for _, content := range res.Content {
		switch v := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, v.Text)
		case *mcp.ImageContent:
			file("image", v.MIMEType, v.Data)
		case *mcp.AudioContent:
			file("audio", v.MIMEType, v.Data)
		case *mcp.ResourceLink:
			parts = append(parts, fmt.Sprintf("[resource: %s %s]", v.Name, v.URI))
		case *mcp.EmbeddedResource:
			if r := v.Resource; r != nil && len(r.Blob) > 0 {
				file("resource "+r.URI, r.MIMEType, r.Blob)
			} else if r != nil {
				parts = append(parts, fmt.Sprintf("[resource: %s]\n%s", r.URI, r.Text))
			}
		default:
			if raw, err := json.Marshal(content); err == nil {
				parts = append(parts, string(raw))
			}
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(raw))
		}
	}
	out := strings.Join(parts, "\n")
	if out == "" {
		out = "(the tool returned no content)"
	}
	return tool.Result{Output: out, IsError: res.IsError, Media: media}
}

// save 按内容哈希将二进制写入工作空间 Dir, 返回会话侧绝对路径.
func save(env tool.Env, server, mimeType string, data []byte) (string, error) {
	ws := env.Workspace()
	if ws == nil || ws.Ocellus() == nil {
		return "", errors.New("the workspace has no directory available")
	}
	sum := sha256.Sum256(data)
	p := fmt.Sprintf("%s/%s-%s%s", Dir, server, hex.EncodeToString(sum[:6]), extension(mimeType))
	if err := ws.Ocellus().WriteFile(p, data); err != nil {
		return "", err
	}
	return ws.OcellusPath(p), nil
}

func extension(mimeType string) string {
	mt, _, _ := mime.ParseMediaType(mimeType)
	switch mt {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "application/pdf":
		return ".pdf"
	}
	if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}

type transport struct {
	transport mcp.Transport
	cmd       *exec.Cmd
	stderr    *tail
}

func (c *conn) transport() (*transport, error) {
	switch c.srv.Transport {
	case TransportStdio:
		// 仅继承 procenv 白名单环境变量并叠加配置项, 隔离宿主密钥.
		cmd := exec.Command(c.srv.Command, c.srv.Args...)
		vars, _, _ := sandbox.ParseEnv(c.env)
		given := make(map[string]string, len(vars))
		for _, kv := range vars {
			k, v, _ := strings.Cut(kv, "=")
			given[k] = v
		}
		cmd.Env = procenv.Inherited(given)
		if c.dir != "" {
			if err := os.MkdirAll(c.dir, 0o700); err != nil {
				return nil, fmt.Errorf("create the working directory: %w", err)
			}
			cmd.Dir = c.dir
		}
		stderr := &tail{}
		cmd.Stderr = stderr
		// 避免派生子进程持有 stderr 句柄导致 Wait 无限阻塞.
		cmd.WaitDelay = time.Second
		// 独立进程组, 便于断连时连同 npx 等派生进程一并回收.
		cmd.SysProcAttr = procenv.GroupAttr()
		return &transport{transport: &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, cmd: cmd, stderr: stderr}, nil
	case TransportHTTP:
		return &transport{transport: &mcp.StreamableClientTransport{Endpoint: c.srv.URL, HTTPClient: c.httpClient()}}, nil
	case TransportSSE:
		return &transport{transport: &mcp.SSEClientTransport{Endpoint: c.srv.URL, HTTPClient: c.httpClient()}}, nil
	}
	return nil, fmt.Errorf("unknown transport %q", c.srv.Transport)
}

func (t *transport) cleanup() {
	if t.cmd != nil && t.cmd.Process != nil {
		procenv.KillGroup(t.cmd.Process.Pid)
	}
}

func (t *transport) explain(err error) error {
	if t.stderr == nil {
		return err
	}
	if s := t.stderr.String(); s != "" {
		return fmt.Errorf("%w\nstderr:\n%s", err, s)
	}
	return err
}

func (c *conn) httpClient() *http.Client {
	return &http.Client{Transport: headerTransport{base: http.DefaultTransport, headers: c.headers}}
}

type headerTransport struct {
	base    http.RoundTripper
	headers http.Header
}

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	sc, hasScope := r.Context().Value(callScopeKey{}).(callScope)
	needScope := hasScope && (sc.workspaceID > 0 || sc.sessionID > 0)
	if len(t.headers) > 0 || needScope {
		r = r.Clone(r.Context())
		for k, v := range t.headers {
			r.Header[k] = slices.Clone(v)
		}
		if sc.workspaceID > 0 && r.Header.Get("X-Ocellus-Workspace-ID") == "" {
			r.Header.Set("X-Ocellus-Workspace-ID", strconv.FormatInt(sc.workspaceID, 10))
		}
		if sc.sessionID > 0 && r.Header.Get("X-Ocellus-Session-ID") == "" {
			r.Header.Set("X-Ocellus-Session-ID", strconv.FormatInt(sc.sessionID, 10))
		}
	}
	return t.base.RoundTrip(r)
}

// tail 仅保留最近写入的 stderrTail 字节.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > stderrTail {
		t.buf = t.buf[len(t.buf)-stderrTail:]
	}
	t.mu.Unlock()
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	b := slices.Clone(t.buf)
	t.mu.Unlock()
	for len(b) > 0 && !utf8.FullRune(b) { // 丢弃截断处残缺的 UTF-8 首字节
		b = b[1:]
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
}
