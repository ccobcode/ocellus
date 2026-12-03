// Package mcpclient 管理外部 MCP 服务器的常驻连接 (stdio, http, sse), 以 mcp__<server>__<tool> 形式向会话提供工具.
// 每个启用的服务器由独立协程维持并按退避重连; 会话每轮开始时取已连上工具, 变更在下一轮生效.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/secret"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
	TransportSSE   = "sse"
)

const (
	StateDisabled   = "disabled"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateFailed     = "failed"
)

var ErrInvalid = errors.New("invalid MCP server configuration")

var ErrExists = store.ErrMCPServerExists

var (
	// 限制服务器名长度与字符集, 便于拼接至 mcp__<server>__<tool> 工具名.
	nameRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	headerRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$") // RFC 9110 token
)

// Input 为 MCP 服务器保存请求; Env 与 Headers 为 nil 时保留原加密值, 空串清空.
type Input struct {
	Name      string   `json:"name"`
	Transport string   `json:"transport"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	Env       *string  `json:"env"`
	URL       string   `json:"url"`
	Headers   *string  `json:"headers"`
	// Timeout 为工具超时 (秒), 0 表示使用运行设置默认值.
	Timeout int  `json:"timeout"`
	Enabled bool `json:"enabled"`
}

// View 为控制台展示的 MCP 服务器配置 (凭据仅暴露键名) 与实时状态.
type View struct {
	*store.MCPServer
	EnvNames    []string `json:"env_names"`
	HeaderNames []string `json:"header_names"`
	Status
}

type Status struct {
	State string     `json:"state"`
	Error string     `json:"error,omitempty"`
	Tools []ToolInfo `json:"tools"`
}

type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only,omitempty"`
}

// Manager 管理全部 MCP 服务器连接, 须经 New 构造.
type Manager struct {
	Changes *changes.Hub
	st      *store.Store
	key     []byte
	// dir 为 stdio 服务器的工作目录根 (<dir>/<name>); 为空时沿用进程工作目录.
	dir string

	mu     sync.Mutex
	conns  map[int64]*conn
	closed bool
}

func New(st *store.Store, key []byte, dir string) *Manager {
	return &Manager{st: st, key: key, dir: dir, conns: map[int64]*conn{}}
}

// Start 读取全部配置并异步启动已启用的连接.
func (m *Manager) Start(ctx context.Context) error {
	all, err := m.st.MCPServers(ctx)
	if err != nil {
		return fmt.Errorf("read the MCP server settings: %w", err)
	}
	for _, s := range all {
		m.restart(s)
	}
	return nil
}

// Close 断开全部连接并等待退出或 ctx 到期, 关闭后禁止再建连接.
func (m *Manager) Close(ctx context.Context) {
	m.mu.Lock()
	m.closed = true
	conns := m.conns
	m.conns = map[int64]*conn{}
	m.mu.Unlock()
	for _, c := range conns {
		c.stop()
	}
	for _, c := range conns {
		select {
		case <-c.done:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) Servers(ctx context.Context) ([]*View, error) {
	all, err := m.st.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*View, len(all))
	for i, s := range all {
		out[i] = m.view(s)
	}
	return out, nil
}

// Save 新增 (id 为 0) 或更新 MCP 服务器配置并重连, 等待首次连接结果或 ctx 到期.
func (m *Manager) Save(ctx context.Context, id int64, in Input) (*View, error) {
	s, err := in.server()
	if err != nil {
		return nil, err
	}
	s.ID = id
	setEnv, setHeaders := in.Env != nil, in.Headers != nil
	if setEnv && s.Transport == TransportStdio {
		if s.EnvEnc, err = m.seal(*in.Env); err != nil {
			return nil, err
		}
	}
	if setHeaders && s.Transport != TransportStdio {
		if s.HeadersEnc, err = m.seal(*in.Headers); err != nil {
			return nil, err
		}
	}
	// 清空另一种传输方式的凭据.
	if s.Transport == TransportStdio {
		setHeaders, s.HeadersEnc = true, ""
	} else {
		setEnv, s.EnvEnc = true, ""
	}
	saved, err := m.st.SaveMCPServer(ctx, s, setEnv, setHeaders)
	if err != nil {
		return nil, err
	}
	m.wait(ctx, m.restart(saved))
	return m.view(saved), nil
}

func (m *Manager) Delete(ctx context.Context, id int64) error {
	if err := m.st.DeleteMCPServer(ctx, id); err != nil {
		return err
	}
	m.mu.Lock()
	c := m.conns[id]
	delete(m.conns, id)
	m.mu.Unlock()
	if c != nil {
		c.stop()
	}
	return nil
}

// Reconnect 按已存配置立即重连并等待首次结果或 ctx 到期.
func (m *Manager) Reconnect(ctx context.Context, id int64) (*View, error) {
	s, err := m.st.MCPServer(ctx, id)
	if err != nil {
		return nil, err
	}
	m.wait(ctx, m.restart(s))
	return m.view(s), nil
}

// Tools 按服务器名与远端顺序返回已连接工具, 规整后重名时保留前者.
func (m *Manager) Tools() []tool.Def {
	var out []tool.Def
	seen := map[string]bool{}
	for _, c := range m.sorted() {
		for _, d := range c.connectedDefs() {
			if !seen[d.Name] {
				seen[d.Name] = true
				out = append(out, d)
			}
		}
	}
	return out
}

func (m *Manager) Instructions() map[string]string {
	out := map[string]string{}
	for _, c := range m.sorted() {
		if text := c.connectedInstructions(); text != "" {
			out[c.srv.Name] = text
		}
	}
	return out
}

func (m *Manager) sorted() []*conn {
	m.mu.Lock()
	out := make([]*conn, 0, len(m.conns))
	for _, c := range m.conns {
		out = append(out, c)
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b *conn) int { return strings.Compare(a.srv.Name, b.srv.Name) })
	return out
}

// restart 停止该服务器现有连接, 启用且未关闭时启动新连接.
func (m *Manager) restart(s *store.MCPServer) *conn {
	m.mu.Lock()
	old := m.conns[s.ID]
	delete(m.conns, s.ID)
	var c *conn
	if s.Enabled && !m.closed {
		c = m.newConn(s)
		m.conns[s.ID] = c
	}
	m.mu.Unlock()
	if old != nil {
		old.stop()
	}
	if c != nil {
		go c.run(old)
	}
	return c
}

func (m *Manager) wait(ctx context.Context, c *conn) {
	if c == nil {
		return
	}
	select {
	case <-c.tried:
	case <-ctx.Done():
	}
}

// newConn 构造连接并解密凭据; 凭据损坏时标记 broken, run 阶段直接置为失败.
func (m *Manager) newConn(s *store.MCPServer) *conn {
	c := newConn(*s, m.call)
	c.onChange = func() { m.Changes.Publish(changes.Fact{Topic: changes.TopicMCP, ID: s.ID}) }
	var err error
	if c.env, err = m.open(s.EnvEnc); err != nil {
		c.broken = fmt.Errorf("cannot decrypt the stored environment variables (was the encryption key changed?); enter them again and save: %w", err)
	}
	headers, err := m.open(s.HeadersEnc)
	if err != nil {
		c.broken = fmt.Errorf("cannot decrypt the stored headers (was the encryption key changed?); enter them again and save: %w", err)
	}
	if c.headers, err = parseHeaders(headers); err != nil && c.broken == nil {
		c.broken = err
	}
	if m.dir != "" {
		c.dir = filepath.Join(m.dir, s.Name)
	}
	return c
}

// call 按服务器 ID 动态查找现行连接, 使重连后会话持有的工具定义继续生效.
func (m *Manager) call(ctx context.Context, env tool.Env, id int64, server, name string, input []byte) tool.Result {
	m.mu.Lock()
	c := m.conns[id]
	m.mu.Unlock()
	if c == nil {
		return tool.Errorf("MCP server %s was removed or disabled", server)
	}
	return c.call(ctx, env, name, input)
}

func (m *Manager) view(s *store.MCPServer) *View {
	v := &View{MCPServer: s, EnvNames: []string{}, HeaderNames: []string{}, Status: Status{State: StateDisabled, Tools: []ToolInfo{}}}
	if text, err := m.open(s.EnvEnc); err == nil {
		if _, names, _ := sandbox.ParseEnv(text); names != nil {
			v.EnvNames = names
		}
	}
	if text, err := m.open(s.HeadersEnc); err == nil {
		if h, err := parseHeaders(text); err == nil {
			for name := range h {
				v.HeaderNames = append(v.HeaderNames, name)
			}
			slices.Sort(v.HeaderNames)
		}
	}
	m.mu.Lock()
	c := m.conns[s.ID]
	m.mu.Unlock()
	if c != nil {
		v.Status = c.status()
	}
	return v
}

func (m *Manager) seal(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	return secret.Encrypt(m.key, text)
}

func (m *Manager) open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	return secret.Decrypt(m.key, sealed)
}

// server 校验配置并仅保留当前传输方式对应字段.
func (in Input) server() (*store.MCPServer, error) {
	bad := func(format string, args ...any) (*store.MCPServer, error) {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
	}
	s := &store.MCPServer{Name: strings.TrimSpace(in.Name), Transport: in.Transport, TimeoutSec: in.Timeout, Enabled: in.Enabled, Args: []string{}}
	if !nameRE.MatchString(s.Name) {
		return bad("a name is letters, digits, hyphens and underscores, at most 32 characters")
	}
	if in.Timeout < 0 {
		return bad("the tool timeout cannot be negative")
	}
	switch in.Transport {
	case TransportStdio:
		s.Command = strings.TrimSpace(in.Command)
		if s.Command == "" {
			return bad("stdio needs a command")
		}
		for _, a := range in.Args {
			if strings.ContainsAny(a, "\x00\n") {
				return bad("an argument cannot contain a line break")
			}
			s.Args = append(s.Args, a)
		}
		if in.Env != nil {
			if _, _, err := sandbox.ParseEnv(*in.Env); err != nil {
				return bad("environment variables: %v", err)
			}
		}
	case TransportHTTP, TransportSSE:
		s.URL = strings.TrimSpace(in.URL)
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return bad("the URL must start with http:// or https://")
		}
		if in.Headers != nil {
			if _, err := parseHeaders(*in.Headers); err != nil {
				return bad("%v", err)
			}
		}
	default:
		return bad("the transport is stdio, http or sse")
	}
	return s, nil
}

// parseHeaders 解析每行一个 Name: value, 忽略空行与 # 注释行.
func parseHeaders(text string) (http.Header, error) {
	h := http.Header{}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || !headerRE.MatchString(name) {
			return h, fmt.Errorf("header line %d is not Name: value", i+1)
		}
		h.Set(name, strings.TrimSpace(value))
	}
	return h, nil
}
