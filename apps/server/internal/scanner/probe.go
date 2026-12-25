// Package scanner 实现节点侧端口扫描，Banner/TLS/HTTP/图标采集，Nerva 协议识别，指纹打标与 DNS 解析。
package scanner

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	maxBannerBytes  = 4096
	maxHTTPBodyRead = 64 * 1024
	maxIconBytes    = 256 * 1024

	PortConcurrency = 384
	// 常见端口与小范围探测留出内核首次 SYN 重传（1 秒）与跨境延迟余量。
	connectTimeout         = 600 * time.Millisecond
	priorityConnectTimeout = 1800 * time.Millisecond
	probeTimeout           = 3500 * time.Millisecond

	// fatalDialLimit 为中止扫描的累计致命建连错误阈值。
	fatalDialLimit = 16
)

var priorityPorts = []int{
	80, 443, 22, 21, 25, 53, 81, 88, 110, 111, 135, 139, 143, 389, 445, 465, 587, 636,
	873, 993, 995, 1080, 1433, 1521, 2049, 2181, 2375, 2376, 2379, 3000, 3306, 3389,
	4848, 5000, 5432, 5601, 5672, 5900, 5985, 6379, 6443, 7001, 8000, 8008, 8080, 8081,
	8088, 8443, 8848, 8888, 9000, 9001, 9090, 9092, 9200, 9300, 9443, 10250, 11211, 15672, 27017,
}

var DomainWebPorts = []int{
	80, 443, 81, 3000, 5000, 5601, 6443, 7001, 8000, 8008,
	8080, 8081, 8088, 8443, 8848, 8888, 9000, 9090, 9200, 9443,
}

var priorityPortSet = func() map[int]bool {
	m := make(map[int]bool, len(priorityPorts))
	for _, p := range priorityPorts {
		m[p] = true
	}
	return m
}()

var plainHTTPFirstPorts = map[int]bool{
	80: true, 81: true, 3000: true, 5000: true, 5601: true,
	8000: true, 8008: true, 8080: true, 8081: true, 8088: true,
	8848: true, 8888: true, 9000: true, 9090: true, 9200: true, 15672: true,
}

var domainLabelRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

func looksLikePlainHTTPToTLS(obs Observation) bool {
	if obs.HTTPStatusCode == nil || *obs.HTTPStatusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(obs.HTTPBody)
	return strings.Contains(lower, "https port") ||
		strings.Contains(lower, "https server") ||
		strings.Contains(lower, "ssl-enabled")
}

// Observation 为开放端口服务观测，JSON 字段与中心观测入库契约一致。
type Observation struct {
	IP                   string     `json:"ip"`
	Hostname             string     `json:"hostname,omitempty"`
	Port                 int        `json:"port"`
	Protocol             string     `json:"protocol,omitempty"`
	Security             string     `json:"security,omitempty"`
	RawBanner            string     `json:"raw_banner,omitempty"`
	HTTPStatusCode       *int       `json:"http_status_code,omitempty"`
	HTTPTitle            string     `json:"http_title,omitempty"`
	HTTPHeaders          string     `json:"http_headers,omitempty"`
	HTTPBody             string     `json:"http_body,omitempty"`
	IconHash             *int64     `json:"icon_hash,omitempty"`
	IconMD5              string     `json:"icon_md5,omitempty"`
	IconSHA256           string     `json:"icon_sha256,omitempty"`
	CertificateSHA256    string     `json:"certificate_sha256,omitempty"`
	CertificateSubject   string     `json:"certificate_subject,omitempty"`
	CertificateIssuer    string     `json:"certificate_issuer,omitempty"`
	CertificateNotBefore *time.Time `json:"certificate_not_before,omitempty"`
	CertificateNotAfter  *time.Time `json:"certificate_not_after,omitempty"`
	CertificateSANs      []string   `json:"certificate_sans,omitempty"`
	CertificateSerial    string     `json:"certificate_serial,omitempty"`
	TLSVersion           string     `json:"tls_version,omitempty"`
	TLSCipher            string     `json:"tls_cipher,omitempty"`
	Technologies         []string   `json:"technologies,omitempty"`
}

// ApplyRules 按观测所在的网络平面求值指纹规则；资产种类同中心入库（带 Hostname 为站点，其余为端点），观测时间为此刻。
func (o *Observation) ApplyRules(rules *rule.Set, networkID int64, networkKey string) {
	if rules == nil || rules.Len() == 0 {
		return
	}
	kind := rule.KindEndpoint
	if o.Hostname != "" {
		kind = rule.KindSite
	}
	sub := &rule.Subject{
		Kind:               kind,
		NetworkID:          networkID,
		NetworkKey:         networkKey,
		IP:                 o.IP,
		Hostname:           o.Hostname,
		Port:               o.Port,
		Transport:          "tcp",
		Protocol:           o.Protocol,
		Security:           o.Security,
		Status:             "alive",
		RawBanner:          o.RawBanner,
		HTTPStatusCode:     o.HTTPStatusCode,
		HTTPTitle:          o.HTTPTitle,
		HTTPHeaders:        o.HTTPHeaders,
		HTTPBody:           o.HTTPBody,
		IconHash:           o.IconHash,
		IconMD5:            o.IconMD5,
		IconSHA256:         o.IconSHA256,
		TLSVersion:         o.TLSVersion,
		TLSCipher:          o.TLSCipher,
		CertificateSHA256:  o.CertificateSHA256,
		CertificateSubject: o.CertificateSubject,
		CertificateIssuer:  o.CertificateIssuer,
		CertificateSerial:  o.CertificateSerial,
		CertificateSANs:    o.CertificateSANs,
		Technologies:       o.Technologies,
		LastSeenAt:         time.Now(),
	}
	rules.Match(sub)
	o.Technologies = sub.Technologies
	if o.HTTPTitle == "" && sub.HTTPTitle != "" {
		o.HTTPTitle = sub.HTTPTitle
	}
}

func CertDomains(sans []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range sans {
		d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		d = strings.TrimPrefix(d, "*.")
		if d == "" || len(d) > 253 || !strings.Contains(d, ".") || seen[d] {
			continue
		}
		if _, err := netip.ParseAddr(d); err == nil {
			continue
		}
		labels := strings.Split(d, ".")
		valid := true
		for _, l := range labels {
			if !domainLabelRE.MatchString(l) {
				valid = false
				break
			}
		}
		if !valid || strings.Trim(labels[len(labels)-1], "0123456789") == "" {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func CommonPorts() []int { return slices.Clone(priorityPorts) }

func AllPorts() []int {
	out := make([]int, 0, 65535)
	seen := make([]bool, 65536)
	for _, p := range priorityPorts {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for p := 1; p <= 65535; p++ {
		if !seen[p] {
			out = append(out, p)
		}
	}
	return out
}

// Scan 对单 IP 执行并发 TCP 端口扫描与服务探测；Hostname 非空时按站点探测，Dial 为空时直连。
// IP 为空时按 Hostname 拨号（由 Dial 的出口解析，用于 .onion）；Timeout 大于 0 时取代各项连接与探测时限。
// NetworkID 与 NetworkKey 为任务所在的网络平面，供指纹规则的 asset.network_id 与 host.network 求值。
type Scan struct {
	IP           string
	Hostname     string
	NetworkID    int64
	NetworkKey   string
	ExplicitPort int
	Ports        []int
	Concurrency  int
	Timeout      time.Duration
	Rules        *rule.Set
	OnOpen       func(Observation)
	Dial         func(ctx context.Context, network, address string) (net.Conn, error)

	done atomic.Int64
}

func (s *Scan) Done() int { return int(s.done.Load()) }

func (s *Scan) dialTimeout(port int) time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	if len(s.Ports) <= len(priorityPorts) || priorityPortSet[port] {
		return priorityConnectTimeout
	}
	return connectTimeout
}

func fatalDialKind(err error) string {
	switch {
	case errors.Is(err, syscall.EMFILE),
		errors.Is(err, syscall.ENFILE),
		errors.Is(err, syscall.ENOBUFS),
		errors.Is(err, syscall.EADDRNOTAVAIL):
		return "resource"
	case errors.Is(err, syscall.EHOSTUNREACH),
		errors.Is(err, syscall.ENETUNREACH),
		errors.Is(err, syscall.EPERM),
		errors.Is(err, syscall.EACCES):
		return "network"
	default:
		return ""
	}
}

func isSiteObservation(obs Observation, explicitPort int) bool {
	return obs.Port == explicitPort ||
		obs.HTTPStatusCode != nil ||
		obs.Security == "tls" ||
		obs.Protocol == "http" ||
		obs.Protocol == "https"
}

type dialFunc func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error)

func timed(dial func(ctx context.Context, network, address string) (net.Conn, error)) dialFunc {
	if dial == nil {
		return func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
			return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", addr)
		}
	}
	return func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		dctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return dial(dctx, "tcp", addr)
	}
}

func (s *Scan) Run(ctx context.Context) error {
	if len(s.Ports) == 0 {
		return ctx.Err()
	}
	workers := s.Concurrency
	if workers <= 0 {
		workers = PortConcurrency
	}
	dialFn := timed(s.Dial)
	host := cmp.Or(s.IP, s.Hostname)

	sctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	limit := int64(min(fatalDialLimit, len(s.Ports)))
	var opened, netErrs, resErrs atomic.Int64

	portCh := make(chan int, workers*2)
	var wg sync.WaitGroup
	for range min(workers, len(s.Ports)) {
		wg.Go(func() {
			for port := range portCh {
				if sctx.Err() != nil {
					return
				}
				conn, err := dialFn(sctx, net.JoinHostPort(host, strconv.Itoa(port)), s.dialTimeout(port))
				if err == nil {
					opened.Add(1)
					obs := probeOpenPort(sctx, conn, host, s.Hostname, port, cmp.Or(s.Timeout, probeTimeout), dialFn)
					obs.IP = s.IP
					if s.Hostname == "" && obs.Protocol != "http" {
						identify(sctx, &obs, dialFn)
					}
					if s.Hostname == "" || isSiteObservation(obs, s.ExplicitPort) {
						obs.ApplyRules(s.Rules, s.NetworkID, s.NetworkKey)
						if sctx.Err() == nil && s.OnOpen != nil {
							s.OnOpen(obs)
						}
					}
				} else if ctx.Err() == nil {
					switch fatalDialKind(err) {
					case "resource":
						if n := resErrs.Add(1); n >= limit {
							abort(fmt.Errorf("scan %s aborted after %d local socket errors: %w", s.IP, n, err))
						}
					case "network":
						if n := netErrs.Add(1); n >= limit && opened.Load() == 0 {
							abort(fmt.Errorf("scan %s aborted after %d unreachable dial errors: %w", s.IP, n, err))
						}
					}
				}
				s.done.Add(1)
			}
		})
	}

	for _, p := range s.Ports {
		select {
		case <-sctx.Done():
			close(portCh)
			wg.Wait()
			return context.Cause(sctx)
		case portCh <- p:
		}
	}
	close(portCh)
	wg.Wait()
	if sctx.Err() != nil {
		return context.Cause(sctx)
	}
	return nil
}

func probeOpenPort(ctx context.Context, initialConn net.Conn, ip, hostname string, port int, timeout time.Duration, dial dialFunc) Observation {
	obs := Observation{
		IP:       ip,
		Hostname: hostname,
		Port:     port,
		Security: "plain",
	}

	reusable := initialConn
	// 非常见 HTTP/TLS 端口先短读主动 Banner；超时无数据时复用同一连接继续握手。
	if port != 443 && port != 8443 && port != 9443 && !plainHTTPFirstPorts[port] {
		_ = initialConn.SetReadDeadline(time.Now().Add(220 * time.Millisecond))
		buf := make([]byte, maxBannerBytes)
		n, rerr := initialConn.Read(buf)
		if n > 0 {
			_ = initialConn.Close()
			banner := cleanText(buf[:n])
			obs.RawBanner = banner
			obs.Protocol = inferBannerProtocol(port, banner)
			return obs
		}
		var ne net.Error
		if rerr == nil || !errors.As(rerr, &ne) || !ne.Timeout() {
			_ = initialConn.Close()
			reusable = nil
		} else {
			_ = initialConn.SetReadDeadline(time.Time{})
		}
	}

	// 复用连接探测 HTTP/TLS，并借助 Keep-Alive 让首页与 /favicon.ico 共享连接。
	if plainHTTPFirstPorts[port] {
		if probePlainHTTP(ctx, &obs, ip, hostname, port, timeout, reusable, dial) {
			if looksLikePlainHTTPToTLS(obs) {
				tlsObs := Observation{IP: ip, Hostname: hostname, Port: port, Security: "plain"}
				if probeHTTPS(ctx, &tlsObs, ip, hostname, port, timeout, nil, dial) {
					return tlsObs
				}
			}
			return obs
		}
		if probeHTTPS(ctx, &obs, ip, hostname, port, timeout, nil, dial) {
			return obs
		}
	} else {
		if probeHTTPS(ctx, &obs, ip, hostname, port, timeout, reusable, dial) {
			return obs
		}
		if probePlainHTTP(ctx, &obs, ip, hostname, port, timeout, nil, dial) {
			return obs
		}
	}

	if hostname == "" {
		if banner, proto := probeLineBanner(ctx, ip, port, timeout, dial); banner != "" {
			obs.RawBanner = banner
			obs.Protocol = proto
			return obs
		}
	}
	obs.Protocol = inferPortProtocol(port)
	return obs
}

func takeConnOnce(c net.Conn) func() net.Conn {
	var once sync.Once
	return func() net.Conn {
		var out net.Conn
		once.Do(func() { out = c })
		return out
	}
}

func probePlainHTTP(ctx context.Context, obs *Observation, ip, hostname string, port int, timeout time.Duration, firstConn net.Conn, dial dialFunc) bool {
	take := takeConnOnce(firstConn)
	defer func() {
		if unused := take(); unused != nil {
			_ = unused.Close()
		}
	}()

	dialAddr := net.JoinHostPort(ip, strconv.Itoa(port))
	tr := &http.Transport{
		MaxIdleConnsPerHost:   2,
		ResponseHeaderTimeout: timeout,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if c := take(); c != nil {
				_ = c.SetDeadline(time.Time{})
				return c, nil
			}
			return dial(ctx, dialAddr, timeout)
		},
	}
	defer tr.CloseIdleConnections()

	client := newRedirectSafeClient(tr, hostname, timeout)
	hostHeader := hostAuthority(ip, hostname, port, "http")
	if !fetchHTTPMetadata(ctx, client, "http://"+hostHeader+"/", obs) {
		return false
	}
	obs.Protocol = "http"
	obs.Security = "plain"
	fetchFaviconHashes(ctx, client, "http://"+hostHeader+"/favicon.ico", obs)
	return true
}

func probeHTTPS(ctx context.Context, obs *Observation, ip, hostname string, port int, timeout time.Duration, firstConn net.Conn, dial dialFunc) bool {
	take := takeConnOnce(firstConn)
	defer func() {
		if unused := take(); unused != nil {
			_ = unused.Close()
		}
	}()

	sni := hostname
	if net.ParseIP(sni) != nil {
		sni = ""
	}
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // 测绘需采集自签名与过期目标证书元数据
		ServerName:         sni,
	}

	dialAddr := net.JoinHostPort(ip, strconv.Itoa(port))
	var tlsHandshaked atomic.Bool
	var stateOnce sync.Once

	tr := &http.Transport{
		MaxIdleConnsPerHost:   2,
		ResponseHeaderTimeout: timeout,
		TLSHandshakeTimeout:   timeout,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			raw := take()
			if raw == nil {
				var err error
				raw, err = dial(ctx, dialAddr, timeout)
				if err != nil {
					return nil, err
				}
			} else {
				_ = raw.SetDeadline(time.Time{})
			}
			tc := tls.Client(raw, tlsCfg.Clone())
			hctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			if err := tc.HandshakeContext(hctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			tlsHandshaked.Store(true)
			stateOnce.Do(func() { recordTLSState(obs, tc.ConnectionState()) })
			return tc, nil
		},
	}
	defer tr.CloseIdleConnections()

	client := newRedirectSafeClient(tr, hostname, timeout)
	hostHeader := hostAuthority(ip, hostname, port, "https")
	if fetchHTTPMetadata(ctx, client, "https://"+hostHeader+"/", obs) {
		obs.Protocol = "http"
		fetchFaviconHashes(ctx, client, "https://"+hostHeader+"/favicon.ico", obs)
		return true
	}
	if !tlsHandshaked.Load() {
		return false
	}
	if obs.Protocol == "" {
		obs.Protocol = inferPortProtocol(port)
		if obs.Protocol == "" {
			obs.Protocol = "tls"
		}
	}
	return true
}

func recordTLSState(obs *Observation, state tls.ConnectionState) {
	obs.Security = "tls"
	obs.TLSVersion = tlsVersionName(state.Version)
	obs.TLSCipher = tls.CipherSuiteName(state.CipherSuite)
	if len(state.PeerCertificates) == 0 {
		return
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	obs.CertificateSHA256 = hex.EncodeToString(sum[:])
	obs.CertificateSubject = leaf.Subject.String()
	obs.CertificateIssuer = leaf.Issuer.String()
	nb := leaf.NotBefore.UTC()
	na := leaf.NotAfter.UTC()
	obs.CertificateNotBefore = &nb
	obs.CertificateNotAfter = &na
	if leaf.SerialNumber != nil {
		obs.CertificateSerial = strings.ToLower(leaf.SerialNumber.Text(16))
	}
	var sans []string
	sans = append(sans, leaf.DNSNames...)
	for _, ipSAN := range leaf.IPAddresses {
		sans = append(sans, ipSAN.String())
	}
	obs.CertificateSANs = sans
}

func newRedirectSafeClient(tr *http.Transport, hostname string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 2 {
				return http.ErrUseLastResponse
			}
			prevHost := via[len(via)-1].URL.Hostname()
			if !strings.EqualFold(req.URL.Hostname(), prevHost) && (hostname == "" || !strings.EqualFold(req.URL.Hostname(), hostname)) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

func fetchHTTPMetadata(ctx context.Context, client *http.Client, targetURL string, obs *Observation) bool {
	reqCtx, cancel := context.WithTimeout(ctx, client.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "Ocellus-Survey/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	code := resp.StatusCode
	obs.HTTPStatusCode = &code
	obs.HTTPHeaders = formatHeaders(resp.Header)
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyRead))
	if len(bodyBytes) > 0 {
		obs.HTTPBody = cleanText(decodeBody(bodyBytes, resp.Header.Get("Content-Type")))
		obs.HTTPTitle = rule.ExtractHTMLTitle(obs.HTTPBody)
	}
	return true
}

func fetchFaviconHashes(ctx context.Context, client *http.Client, iconURL string, obs *Observation) {
	if obs.HTTPBody == "" && (obs.HTTPStatusCode == nil || *obs.HTTPStatusCode >= 500) {
		return
	}
	limit := 1500 * time.Millisecond
	if client.Timeout > probeTimeout {
		limit = client.Timeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, iconURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "Ocellus-Survey/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "image") && !strings.Contains(ct, "icon") && !strings.Contains(ct, "octet-stream") {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxIconBytes))
	if err != nil || len(raw) == 0 {
		return
	}
	mmh3 := rule.IconMMH3(raw)
	m5 := md5.Sum(raw)
	s256 := sha256.Sum256(raw)
	obs.IconHash = &mmh3
	obs.IconMD5 = hex.EncodeToString(m5[:])
	obs.IconSHA256 = hex.EncodeToString(s256[:])
}

func probeLineBanner(ctx context.Context, ip string, port int, timeout time.Duration, dial dialFunc) (string, string) {
	conn, err := dial(ctx, net.JoinHostPort(ip, strconv.Itoa(port)), timeout)
	if err != nil {
		return "", ""
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(800 * time.Millisecond))
	payload := "\r\n"
	if port == 6379 {
		payload = "INFO server\r\n"
	} else if port == 11211 {
		payload = "stats\r\n"
	}
	_, _ = io.WriteString(conn, payload)
	reader := bufio.NewReaderSize(conn, maxBannerBytes)
	buf := make([]byte, maxBannerBytes)
	n, _ := reader.Read(buf)
	if n <= 0 {
		return "", ""
	}
	banner := cleanText(buf[:n])
	return banner, inferBannerProtocol(port, banner)
}

func hostAuthority(ip, hostname string, port int, scheme string) string {
	h := hostname
	if h == "" {
		h = ip
	}
	if (scheme == "http" && port == 80) || (scheme == "https" && port == 443) {
		if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
			return "[" + h + "]"
		}
		return h
	}
	return net.JoinHostPort(h, strconv.Itoa(port))
}

func formatHeaders(h http.Header) string {
	var b strings.Builder
	_ = h.Write(&b)
	return strings.TrimRight(b.String(), "\r\n")
}

// decodeBody 按 BOM/Content-Type/HTML meta 转 UTF-8；DetermineEncoding 仅查前 1024 字节并回退 windows-1252，全文为合法 UTF-8 时保持 UTF-8。
func decodeBody(body []byte, ctype string) []byte {
	var enc encoding.Encoding = unicode.UTF8
	mt, params, _ := mime.ParseMediaType(ctype)
	if e, _ := charset.Lookup(params["charset"]); e != nil {
		enc = e
	} else if mt == "" || mt == "text/html" || mt == "application/xhtml+xml" {
		if e, name, _ := charset.DetermineEncoding(body, ""); name != "windows-1252" || !utf8.Valid(body) {
			enc = e
		}
	}
	out, _, err := transform.Bytes(unicode.BOMOverride(enc.NewDecoder()), body)
	if err != nil {
		return body
	}
	return out
}

func cleanText(raw []byte) string {
	return strings.ToValidUTF8(strings.TrimSpace(string(bytes.ReplaceAll(raw, []byte{0}, []byte(" ")))), "\uFFFD")
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS10:
		return "tls1.0"
	case tls.VersionTLS11:
		return "tls1.1"
	case tls.VersionTLS12:
		return "tls1.2"
	case tls.VersionTLS13:
		return "tls1.3"
	default:
		return ""
	}
}

func inferBannerProtocol(port int, banner string) string {
	lower := strings.ToLower(banner)
	switch {
	case strings.HasPrefix(lower, "ssh-"):
		return "ssh"
	case strings.Contains(lower, "redis_version") || strings.HasPrefix(lower, "-noauth") || strings.HasPrefix(lower, "+pong"):
		return "redis"
	case strings.Contains(lower, "mysql") || strings.Contains(lower, "mariadb"):
		return "mysql"
	case strings.Contains(lower, "postgresql"):
		return "postgresql"
	case strings.HasPrefix(lower, "220") && (port == 21 || strings.Contains(lower, "ftp")):
		return "ftp"
	case strings.HasPrefix(lower, "220") && (port == 25 || port == 587 || strings.Contains(lower, "smtp") || strings.Contains(lower, "esmtp")):
		return "smtp"
	case strings.HasPrefix(lower, "+ok"):
		return "pop3"
	case strings.HasPrefix(lower, "* ok"):
		return "imap"
	case strings.HasPrefix(lower, "stat "):
		return "memcached"
	default:
		return inferPortProtocol(port)
	}
}

func MergePorts(base []int, extra ...int) []int {
	seen := make(map[int]bool, len(base)+len(extra))
	out := make([]int, 0, len(base)+len(extra))
	for _, p := range append(slices.Clone(base), extra...) {
		if p >= 1 && p <= 65535 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func inferPortProtocol(port int) string {
	switch port {
	case 21:
		return "ftp"
	case 22:
		return "ssh"
	case 25, 465, 587:
		return "smtp"
	case 53:
		return "dns"
	case 80, 81, 443, 8000, 8080, 8443:
		return "http"
	case 3306:
		return "mysql"
	case 3389:
		return "rdp"
	case 5432:
		return "postgresql"
	case 6379:
		return "redis"
	case 27017:
		return "mongodb"
	default:
		return ""
	}
}
