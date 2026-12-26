// Package dialer 提供多跳拨号链（节点隧道、SSH、HTTP/SOCKS5 代理），直连 SSRF 防护，单口 HTTP/SOCKS5 代理服务与反向隧道。
package dialer

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	DefaultConnectTimeout = 12 * time.Second
	// ProxyConnectTimeout 为经代理或点链建立到目标连接的时限：Tor 首次建立电路远慢于直连；直连拨号另受 DefaultConnectTimeout 约束。
	ProxyConnectTimeout        = 45 * time.Second
	DefaultSSHHandshakeTimeout = 15 * time.Second
)

const (
	HopNode  = "node"
	HopSSH   = "ssh"
	HopProxy = "proxy"
)

// HopResourceKinds 为跳板类型到可用资源种类的唯一映射，供选路与网桥校验读取（proxy 跳由 URL 配置）。
var HopResourceKinds = map[string][]string{
	HopSSH:   {"ssh"},
	HopProxy: nil,
}

func ResourceServesHop(hopKind, resourceKind string) bool {
	return slices.Contains(HopResourceKinds[hopKind], strings.ToLower(strings.TrimSpace(resourceKind)))
}

// providerAPIKinds 为公网直达服务商接口且不锚定主机的资源种类。
var providerAPIKinds = map[string]bool{
	"aws":           true,
	"alibaba-cloud": true,
	"tencent-cloud": true,
	"openai":        true,
	"anthropic":     true,
}

func ProviderAPIKind(kind string) bool {
	return providerAPIKinds[strings.ToLower(strings.TrimSpace(kind))]
}

// ViaProviderAPI 报告资源是否直达公网服务商接口（含未指定接入点的 s3 密钥）。
func ViaProviderAPI(kind, address, endpoint string) bool {
	if ProviderAPIKind(kind) {
		return true
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == "s3" && strings.TrimSpace(address) == "" && strings.TrimSpace(endpoint) == ""
}

type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type NodeDialFunc func(ctx context.Context, nodeID int64, network, addr string) (net.Conn, error)

// AuthRejectedError 区分目标明确拒绝凭据与网络传输错误。
type AuthRejectedError struct{ Reason string }

func (e AuthRejectedError) Error() string { return e.Reason }

type SSHCandidate struct {
	ID       int64
	Address  string
	Username string
	Password string
	Extra    map[string]any
}

type Hop struct {
	Kind       string
	Label      string
	NodeID     int64
	Address    string
	Candidates []SSHCandidate
	ProxyURL   string
}

type OpenOptions struct {
	NodeDial NodeDialFunc
}

// TargetRefusedError 表示 Addr 明确拒绝了连接，区别于途中某一跳不可用（那时 Addr 为该跳的地址）。
type TargetRefusedError struct {
	Addr string
	Err  error
}

func (e *TargetRefusedError) Error() string { return e.Err.Error() }
func (e *TargetRefusedError) Unwrap() error { return e.Err }

// markRefused 标出 addr 拒绝连接，由直连或远端（节点，SSH 服务器或代理）报告；远端只回传文字，按文字识别。
func markRefused(addr string, err error) error {
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "connection refused") {
		return err
	}
	return &TargetRefusedError{Addr: addr, Err: err}
}

// Chain 为 0..N 跳拨号链；零跳时直连。
type Chain struct {
	dial    DialFunc
	closers []io.Closer
	mu      sync.Mutex
	closed  bool
}

// OpenChain 依次建立各跳；任一跳失败时关闭已建立的中间跳。
func OpenChain(ctx context.Context, hops []Hop, opts OpenOptions) (*Chain, error) {
	c := &Chain{dial: (&net.Dialer{Timeout: DefaultConnectTimeout, KeepAlive: 30 * time.Second}).DialContext}

	for i, hop := range hops {
		if i == 0 {
			c.dial = pinFirstHop(c.dial)
		}
		switch hop.Kind {
		case HopNode:
			if i != 0 {
				c.Close()
				return nil, fmt.Errorf("hop %d: node anchor may only appear as the first hop", i)
			}
			if hop.NodeID <= 0 {
				c.Close()
				return nil, fmt.Errorf("hop %d: node_id is required", i)
			}
			if opts.NodeDial == nil {
				c.Close()
				return nil, fmt.Errorf("hop %d: node %d tunnel dialer is not available", i, hop.NodeID)
			}
			nodeID := hop.NodeID
			c.dial = func(dctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := opts.NodeDial(dctx, nodeID, network, addr)
				return conn, markRefused(addr, err)
			}

		case HopSSH:
			prevDial := c.dial
			var (
				cli     *ssh.Client
				lastErr error
			)
			for _, cand := range hop.Candidates {
				addr := strings.TrimSpace(hop.Address)
				if addr == "" {
					addr = strings.TrimSpace(cand.Address)
				}
				if addr == "" {
					lastErr = errors.New("empty SSH hop address")
					continue
				}
				connected, err := ConnectSSHOverDialer(ctx, prevDial, addr, cand)
				if err == nil {
					cli = connected
					break
				}
				lastErr = err
			}
			if cli == nil {
				c.Close()
				if lastErr == nil {
					lastErr = errors.New("no usable SSH resource")
				}
				label := hop.Label
				if label == "" {
					label = hop.Address
				}
				return nil, fmt.Errorf("bridge hop %s: %w", label, lastErr)
			}
			c.closers = append(c.closers, cli)
			sshCli := cli
			c.dial = func(dctx context.Context, network, addr string) (net.Conn, error) {
				if network == "unix" {
					return DialSSHUnixSocket(dctx, sshCli, addr)
				}
				conn, err := sshCli.DialContext(dctx, "tcp", addr)
				return conn, markRefused(addr, err)
			}

		case HopProxy:
			wrapped, err := WrapProxyDialer(c.dial, hop.ProxyURL)
			if err != nil {
				c.Close()
				return nil, fmt.Errorf("bridge proxy hop %d: %w", i, err)
			}
			c.dial = wrapped

		default:
			c.Close()
			return nil, fmt.Errorf("hop %d: unsupported hop kind %q", i, hop.Kind)
		}
	}
	return c, nil
}

func (c *Chain) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	closers := c.closers
	c.closers = nil
	c.mu.Unlock()

	var firstErr error
	for i := len(closers) - 1; i >= 0; i-- {
		if err := closers[i].Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DialContext 经链拨号，支持 "unix://<path>" 地址与 network=="unix"。
func (c *Chain) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if strings.HasPrefix(strings.ToLower(address), "unix://") {
		network = "unix"
		address = address[len("unix://"):]
	}
	return c.dial(ctx, network, address)
}

func IsSSHAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unable to authenticate") ||
		strings.Contains(msg, "no supported methods remain") ||
		strings.Contains(msg, "permission denied")
}

func BuildSSHAuthMethods(resource SSHCandidate) ([]ssh.AuthMethod, error) {
	raw := resource.Password
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, AuthRejectedError{Reason: "empty SSH password or private key"}
	}
	if strings.Contains(trimmed, "PRIVATE KEY-----") {
		var passphrase string
		if resource.Extra != nil {
			if p, ok := resource.Extra["passphrase"].(string); ok {
				passphrase = p
			}
		}
		var (
			signer ssh.Signer
			err    error
		)
		if passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(trimmed), []byte(passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(trimmed))
		}
		if err != nil {
			return nil, AuthRejectedError{Reason: fmt.Sprintf("invalid SSH private key: %v", err)}
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	return []ssh.AuthMethod{
		ssh.Password(raw),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			ans := make([]string, len(questions))
			for i := range questions {
				ans[i] = raw
			}
			return ans, nil
		}),
	}, nil
}

func ConnectSSHOverDialer(ctx context.Context, dial DialFunc, addr string, resource SSHCandidate) (*ssh.Client, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "22")
	}
	auths, err := BuildSSHAuthMethods(resource)
	if err != nil {
		return nil, err
	}
	user := strings.TrimSpace(resource.Username)
	if user == "" {
		user = "root"
	}
	dctx, cancel := context.WithTimeout(ctx, ProxyConnectTimeout)
	rawConn, err := dial(dctx, "tcp", addr)
	cancel()
	if err != nil {
		return nil, err
	}
	_ = rawConn.SetDeadline(time.Now().Add(DefaultSSHHandshakeTimeout))
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         DefaultSSHHandshakeTimeout,
	}
	cc, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	_ = rawConn.SetDeadline(time.Time{})
	if err != nil {
		_ = rawConn.Close()
		if IsSSHAuthError(err) {
			return nil, AuthRejectedError{Reason: err.Error()}
		}
		return nil, err
	}
	return ssh.NewClient(cc, chans, reqs), nil
}

// streamLocalChannelOpen 对应 OpenSSH direct-streamlocal@openssh.com 载荷。
type streamLocalChannelOpen struct {
	SocketPath string
	Reserved0  string
	Reserved1  uint32
}

func DialSSHUnixSocket(ctx context.Context, cli *ssh.Client, sockPath string) (net.Conn, error) {
	if strings.TrimSpace(sockPath) == "" {
		return nil, errors.New("empty remote unix socket path")
	}
	type openRes struct {
		ch  ssh.Channel
		err error
	}
	done := make(chan openRes, 1)
	go func() {
		ch, reqs, err := cli.OpenChannel("direct-streamlocal@openssh.com", ssh.Marshal(streamLocalChannelOpen{
			SocketPath: sockPath,
		}))
		if err == nil {
			go ssh.DiscardRequests(reqs)
		}
		done <- openRes{ch: ch, err: err}
	}()
	select {
	case <-ctx.Done():
		// 超时后仍可能开通成功，由后台收尾关闭，防止通道泄漏。
		go func() {
			if r := <-done; r.err == nil {
				_ = r.ch.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-done:
		if r.err != nil {
			return nil, fmt.Errorf("open remote unix socket %s: %w", sockPath, r.err)
		}
		return &sshChannelConn{Channel: r.ch, remote: unixSocketAddr(sockPath)}, nil
	}
}

type unixSocketAddr string

func (unixSocketAddr) Network() string  { return "unix" }
func (a unixSocketAddr) String() string { return string(a) }

type sshChannelConn struct {
	ssh.Channel
	remote net.Addr
}

func (c *sshChannelConn) LocalAddr() net.Addr                { return unixSocketAddr("ssh-streamlocal") }
func (c *sshChannelConn) RemoteAddr() net.Addr               { return c.remote }
func (c *sshChannelConn) SetDeadline(_ time.Time) error      { return nil }
func (c *sshChannelConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *sshChannelConn) SetWriteDeadline(_ time.Time) error { return nil }

func ValidateProxyURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("proxy url is required")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (expected http, https, socks5, or socks5h)", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, errors.New("proxy url host is required")
	}
	u.Scheme = scheme
	return u, nil
}

// RedactProxyURL 掩码代理 URL 中的密码，无效 URL 返回空串。
func RedactProxyURL(raw string) string {
	u, err := ValidateProxyURL(raw)
	if err != nil {
		return ""
	}
	if u.User != nil {
		user := u.User.Username()
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(user, "*****")
		}
	}
	return u.String()
}

func proxyEndpoint(u *url.URL) string {
	if _, _, err := net.SplitHostPort(u.Host); err == nil {
		return u.Host
	}
	port := "1080"
	switch u.Scheme {
	case "http":
		port = "8080"
	case "https":
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// ProxyAddress 返回代理地址的 host:port（缺省端口按协议补齐）；地址为空或非法时返回空串。
func ProxyAddress(raw string) string {
	u, err := ValidateProxyURL(raw)
	if err != nil {
		return ""
	}
	return proxyEndpoint(u)
}

func proxyAuth(u *url.URL) (user, pass string, ok bool) {
	if u.User == nil {
		return "", "", false
	}
	user = u.User.Username()
	pass, _ = u.User.Password()
	return user, pass, user != "" || pass != ""
}

// CheckProxy 经 baseDial 连上代理并完成它自身的握手（https 的 TLS，socks5 的协商与鉴权），不请求任何目标。
func CheckProxy(ctx context.Context, baseDial DialFunc, rawURL string) error {
	u, err := ValidateProxyURL(rawURL)
	if err != nil {
		return err
	}
	addr := proxyEndpoint(u)
	conn, err := baseDial(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("proxy %s does not answer: %w", addr, err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	switch u.Scheme {
	case "https":
		err = tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}).HandshakeContext(ctx)
	case "socks5", "socks5h":
		user, pass, hasAuth := proxyAuth(u)
		err = socks5Negotiate(conn, user, pass, hasAuth)
	}
	if err != nil {
		return fmt.Errorf("proxy %s refused the handshake: %w", addr, err)
	}
	return nil
}

// WrapProxyDialer 在 baseDial 上叠加 HTTP CONNECT 或 SOCKS5 代理跳，域名原样交由出口代理侧解析。
func WrapProxyDialer(baseDial DialFunc, rawURL string) (DialFunc, error) {
	u, err := ValidateProxyURL(rawURL)
	if err != nil {
		return nil, err
	}
	proxyAddr := proxyEndpoint(u)
	user, pass, hasAuth := proxyAuth(u)

	switch u.Scheme {
	case "http", "https":
		useTLS := u.Scheme == "https"
		serverName := u.Hostname()
		return func(ctx context.Context, network, targetAddr string) (net.Conn, error) {
			if network == "unix" {
				return nil, errors.New("unix socket dialing is not supported over HTTP proxy")
			}
			if err := ValidTargetAddr(targetAddr); err != nil {
				return nil, err
			}
			conn, err := baseDial(ctx, "tcp", proxyAddr)
			if err != nil {
				return nil, fmt.Errorf("dial http proxy %s: %w", proxyAddr, err)
			}
			if useTLS {
				tlsConn := tls.Client(conn, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12})
				if err := tlsConn.HandshakeContext(ctx); err != nil {
					_ = conn.Close()
					return nil, fmt.Errorf("tls handshake with https proxy %s: %w", proxyAddr, err)
				}
				conn = tlsConn
			}
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			if dl, ok := ctx.Deadline(); ok {
				_ = conn.SetDeadline(dl)
			} else {
				_ = conn.SetDeadline(time.Now().Add(ProxyConnectTimeout))
			}
			var b strings.Builder
			b.WriteString("CONNECT ")
			b.WriteString(targetAddr)
			b.WriteString(" HTTP/1.1\r\nHost: ")
			b.WriteString(targetAddr)
			b.WriteString("\r\n")
			if hasAuth {
				tok := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
				b.WriteString("Proxy-Authorization: Basic ")
				b.WriteString(tok)
				b.WriteString("\r\n")
			}
			b.WriteString("\r\n")
			if _, err := io.WriteString(conn, b.String()); err != nil {
				stop()
				_ = conn.Close()
				return nil, fmt.Errorf("send CONNECT to proxy %s: %w", proxyAddr, err)
			}
			br := bufio.NewReader(conn)
			resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
			stop()
			if err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("read CONNECT response from proxy %s: %w", proxyAddr, err)
			}
			_ = resp.Body.Close()
			_ = conn.SetDeadline(time.Time{})
			if resp.StatusCode != http.StatusOK {
				_ = conn.Close()
				return nil, fmt.Errorf("http proxy %s rejected CONNECT %s: %s", proxyAddr, targetAddr, resp.Status)
			}
			if br.Buffered() > 0 {
				return &bufferedConn{Conn: conn, r: br}, nil
			}
			return conn, nil
		}, nil

	case "socks5", "socks5h":
		return func(ctx context.Context, network, targetAddr string) (net.Conn, error) {
			if network == "unix" {
				return nil, errors.New("unix socket dialing is not supported over SOCKS5 proxy")
			}
			if err := ValidTargetAddr(targetAddr); err != nil {
				return nil, err
			}
			host, portStr, _ := net.SplitHostPort(targetAddr)
			portNum, err := strconv.Atoi(portStr)
			if err != nil || portNum < 1 || portNum > 65535 {
				return nil, fmt.Errorf("invalid target port %q", portStr)
			}
			conn, err := baseDial(ctx, "tcp", proxyAddr)
			if err != nil {
				return nil, fmt.Errorf("dial socks5 proxy %s: %w", proxyAddr, err)
			}
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			if dl, ok := ctx.Deadline(); ok {
				_ = conn.SetDeadline(dl)
			} else {
				_ = conn.SetDeadline(time.Now().Add(ProxyConnectTimeout))
			}
			if err := socks5ClientHandshake(conn, host, uint16(portNum), user, pass, hasAuth); err != nil {
				stop()
				_ = conn.Close()
				return nil, fmt.Errorf("socks5 proxy %s -> %s: %w", proxyAddr, targetAddr, markRefused(targetAddr, err))
			}
			stop()
			_ = conn.SetDeadline(time.Time{})
			return conn, nil
		}, nil
	}
	return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
}

// ValidTargetAddr 校验代理目标为 host:port 且主机名不含控制字符与空白，防止经 CONNECT 请求行注入报文。
func ValidTargetAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid target address %q: %w", addr, err)
	}
	if host == "" || port == "" {
		return fmt.Errorf("invalid target address %q", addr)
	}
	if strings.ContainsFunc(host+port, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return fmt.Errorf("invalid target address %q", addr)
	}
	return nil
}

func socks5Negotiate(conn net.Conn, user, pass string, hasAuth bool) error {
	var greeting []byte
	if hasAuth {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greeting = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greeting); err != nil {
		return err
	}
	var methodResp [2]byte
	if _, err := io.ReadFull(conn, methodResp[:]); err != nil {
		return err
	}
	if methodResp[0] != 0x05 {
		return fmt.Errorf("unexpected socks version %d", methodResp[0])
	}
	switch methodResp[1] {
	case 0x00:
	case 0x02:
		if len(user) > 255 || len(pass) > 255 {
			return errors.New("socks5 username or password exceeds 255 bytes")
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, user...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, pass...)
		if _, err := conn.Write(authReq); err != nil {
			return err
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return err
		}
		if authResp[1] != 0x00 {
			return errors.New("socks5 authentication failed")
		}
	default:
		return fmt.Errorf("socks5 proxy rejected auth methods (code 0x%02x)", methodResp[1])
	}
	return nil
}

func socks5ClientHandshake(conn net.Conn, host string, port uint16, user, pass string, hasAuth bool) error {
	if err := socks5Negotiate(conn, user, pass, hasAuth); err != nil {
		return err
	}
	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00)
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Is4() {
			req = append(req, 0x01)
			b4 := ip.As4()
			req = append(req, b4[:]...)
		} else {
			req = append(req, 0x04)
			b16 := ip.As16()
			req = append(req, b16[:]...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("socks5 target hostname exceeds 255 bytes")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], port)
	req = append(req, portBuf[:]...)
	if _, err := conn.Write(req); err != nil {
		return err
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	if hdr[0] != 0x05 {
		return fmt.Errorf("unexpected socks reply version %d", hdr[0])
	}
	if hdr[1] == 0x05 {
		return errors.New("connection refused (socks5 code 0x05)")
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("socks5 connect rejected (code 0x%02x)", hdr[1])
	}
	// 丢弃应答中的绑定地址与端口。
	var discardLen int
	switch hdr[3] {
	case 0x01:
		discardLen = 4 + 2
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return err
		}
		discardLen = int(l[0]) + 2
	case 0x04:
		discardLen = 16 + 2
	default:
		return fmt.Errorf("unsupported socks5 reply address type 0x%02x", hdr[3])
	}
	if _, err := io.CopyN(io.Discard, conn, int64(discardLen)); err != nil {
		return err
	}
	return nil
}

// bufferedConn 保留握手阶段已读入 bufio.Reader 的剩余字节。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}
