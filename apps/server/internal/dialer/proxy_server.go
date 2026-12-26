package dialer

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrProxyAuthRequired = errors.New("proxy authentication required")
	ErrProxyForbidden    = errors.New("proxy access forbidden")
)

type ProxyRouteFunc func(ctx context.Context, username, password string) (DialFunc, error)

// ProxyServer 在单端口按首字节区分 SOCKS5（0x05）与 HTTP 代理。
type ProxyServer struct {
	Route       ProxyRouteFunc
	RequireAuth bool
	ReadTimeout time.Duration
}

func (s *ProxyServer) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.ServeConn(ctx, conn)
	}
}

func (s *ProxyServer) ServeConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	if s.Route == nil {
		return
	}
	handshakeTimeout := s.ReadTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = 15 * time.Second
	}
	_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 0x05 {
		s.serveSOCKS5(ctx, conn, br)
		return
	}
	s.serveHTTP(ctx, conn, br)
}

func (s *ProxyServer) serveSOCKS5(ctx context.Context, conn net.Conn, br *bufio.Reader) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	var hasNoAuth, hasUserPass bool
	for _, m := range methods {
		switch m {
		case 0x00:
			hasNoAuth = true
		case 0x02:
			hasUserPass = true
		}
	}

	var user, pass string
	switch {
	case hasUserPass:
		// 客户端支持用户名密码鉴权时优先协商 RFC 1929，以接收路由用用户名。
		if _, err := conn.Write([]byte{0x05, 0x02}); err != nil {
			return
		}
		var ver [1]byte
		if _, err := io.ReadFull(br, ver[:]); err != nil || ver[0] != 0x01 {
			_, _ = conn.Write([]byte{0x01, 0x01})
			return
		}
		var ulen [1]byte
		if _, err := io.ReadFull(br, ulen[:]); err != nil {
			return
		}
		ubuf := make([]byte, int(ulen[0]))
		if _, err := io.ReadFull(br, ubuf); err != nil {
			return
		}
		var plen [1]byte
		if _, err := io.ReadFull(br, plen[:]); err != nil {
			return
		}
		pbuf := make([]byte, int(plen[0]))
		if _, err := io.ReadFull(br, pbuf); err != nil {
			return
		}
		user, pass = string(ubuf), string(pbuf)

		dial, err := s.Route(ctx, user, pass)
		if err != nil {
			_, _ = conn.Write([]byte{0x01, 0x01})
			return
		}
		if _, err := conn.Write([]byte{0x01, 0x00}); err != nil {
			return
		}
		s.serveSOCKS5Request(ctx, conn, br, dial)
		return

	case hasNoAuth && !s.RequireAuth:
		if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
			return
		}
		dial, err := s.Route(ctx, "", "")
		if err != nil {
			// 读完请求头再回送 SOCKS5 错误应答。
			_, _ = readSOCKS5Target(br)
			writeSOCKS5Reply(conn, socks5ReplyCode(err, ""))
			return
		}
		s.serveSOCKS5Request(ctx, conn, br, dial)
		return

	default:
		_, _ = conn.Write([]byte{0x05, 0xFF})
		return
	}
}

func (s *ProxyServer) serveSOCKS5Request(ctx context.Context, conn net.Conn, br *bufio.Reader, dial DialFunc) {
	target, err := readSOCKS5Target(br)
	if err != nil {
		writeSOCKS5Reply(conn, 0x07) // command/address not supported
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	dctx, cancel := context.WithTimeout(ctx, ProxyConnectTimeout)
	upstream, err := dial(dctx, "tcp", target)
	cancel()
	if err != nil {
		writeSOCKS5Reply(conn, socks5ReplyCode(err, target))
		return
	}
	defer upstream.Close()

	writeSOCKS5Reply(conn, 0x00)
	clientConn := net.Conn(conn)
	if br.Buffered() > 0 {
		clientConn = &bufferedConn{Conn: conn, r: br}
	}
	pipeBidirectional(clientConn, upstream)
}

func readSOCKS5Target(br *bufio.Reader) (string, error) {
	var req [4]byte
	if _, err := io.ReadFull(br, req[:]); err != nil {
		return "", err
	}
	if req[0] != 0x05 || req[1] != 0x01 {
		return "", fmt.Errorf("unsupported socks5 cmd 0x%02x", req[1])
	}
	var host string
	switch req[3] {
	case 0x01: // IPv4
		var b [4]byte
		if _, err := io.ReadFull(br, b[:]); err != nil {
			return "", err
		}
		host = netip.AddrFrom4(b).String()
	case 0x03: // Domain name
		var l [1]byte
		if _, err := io.ReadFull(br, l[:]); err != nil {
			return "", err
		}
		buf := make([]byte, int(l[0]))
		if _, err := io.ReadFull(br, buf); err != nil {
			return "", err
		}
		host = string(buf)
	case 0x04: // IPv6
		var b [16]byte
		if _, err := io.ReadFull(br, b[:]); err != nil {
			return "", err
		}
		host = netip.AddrFrom16(b).String()
	default:
		return "", fmt.Errorf("unsupported socks5 atyp 0x%02x", req[3])
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(br, portBuf[:]); err != nil {
		return "", err
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if err := ValidTargetAddr(target); err != nil {
		return "", err
	}
	return target, nil
}

func writeSOCKS5Reply(conn net.Conn, rep byte) {
	_, _ = conn.Write([]byte{0x05, rep, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
}

// socks5ReplyCode 仅在目标自身拒绝时回送 0x05：TUN 据此向容器回 RST，途中故障不得报成目标端口关闭。
func socks5ReplyCode(err error, target string) byte {
	var refused *TargetRefusedError
	switch {
	case errors.Is(err, ErrTargetBlocked), errors.Is(err, ErrProxyForbidden), errors.Is(err, ErrProxyAuthRequired):
		return 0x02 // connection not allowed by ruleset
	case errors.As(err, &refused) && refused.Addr == target:
		return 0x05 // connection refused
	default:
		return 0x04 // host unreachable
	}
}

func parseBasicProxyAuth(hdr string) (user, pass string, ok bool) {
	hdr = strings.TrimSpace(hdr)
	if len(hdr) < 6 || !strings.EqualFold(hdr[:6], "Basic ") {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(hdr[6:]))
	if err != nil {
		return "", "", false
	}
	u, p, found := strings.Cut(string(raw), ":")
	if !found {
		return string(raw), "", true
	}
	return u, p, true
}

func (s *ProxyServer) serveHTTP(ctx context.Context, conn net.Conn, br *bufio.Reader) {
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	defer req.Body.Close()
	_ = conn.SetReadDeadline(time.Time{})

	user, pass, hasAuth := parseBasicProxyAuth(req.Header.Get("Proxy-Authorization"))
	if s.RequireAuth && !hasAuth {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"Ocellus Bridge\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	dial, err := s.Route(ctx, user, pass)
	if err != nil {
		writeHTTPProxyError(conn, err)
		return
	}

	if req.Method == http.MethodConnect {
		target := req.Host
		if target == "" {
			target = req.URL.Host
		}
		if _, _, splitErr := net.SplitHostPort(target); splitErr != nil {
			target = net.JoinHostPort(strings.Trim(target, "[]"), "443")
		}
		dctx, cancel := context.WithTimeout(ctx, ProxyConnectTimeout)
		upstream, err := dial(dctx, "tcp", target)
		cancel()
		if err != nil {
			writeHTTPProxyError(conn, err)
			return
		}
		defer upstream.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		clientConn := net.Conn(conn)
		if br.Buffered() > 0 {
			clientConn = &bufferedConn{Conn: conn, r: br}
		}
		pipeBidirectional(clientConn, upstream)
		return
	}

	if req.URL.Scheme == "" {
		req.URL.Scheme = "http"
	}
	if req.URL.Host == "" {
		req.URL.Host = req.Host
	}
	if req.URL.Host == "" {
		_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	outReq := req.Clone(ctx)
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Authorization")
	outReq.Header.Del("Proxy-Connection")
	outReq.Close = true

	tr := &http.Transport{
		DialContext:           dial,
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		writeHTTPProxyError(conn, err)
		return
	}
	defer resp.Body.Close()
	resp.Close = true
	_ = resp.Write(conn)
}

func writeHTTPProxyError(conn net.Conn, err error) {
	status := "502 Bad Gateway"
	extra := ""
	switch {
	case errors.Is(err, ErrProxyAuthRequired):
		status = "407 Proxy Authentication Required"
		extra = "Proxy-Authenticate: Basic realm=\"Ocellus Bridge\"\r\n"
	case errors.Is(err, ErrTargetBlocked), errors.Is(err, ErrProxyForbidden):
		status = "403 Forbidden"
	}
	msg := err.Error() + "\n"
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %s\r\n%sContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, extra, len(msg), msg)
}

func pipeBidirectional(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	copyHalf := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	go copyHalf(b, a)
	go copyHalf(a, b)
	wg.Wait()
}
