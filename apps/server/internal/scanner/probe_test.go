package scanner

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

func TestScanExtractsBannerHTTPAndTLS(t *testing.T) {
	// 1. Plain HTTP server
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.Header().Set("Content-Type", "image/x-icon")
			_, _ = w.Write([]byte("icon-bytes"))
			return
		}
		w.Header().Set("Server", "nginx/1.26.0")
		w.Header().Set("X-Jenkins", "2.440")
		_, _ = w.Write([]byte("<!doctype html><html><head><title>Dashboard [Jenkins]</title></head><body>Jenkins</body></html>"))
	}))
	defer httpSrv.Close()
	httpPort := mustPort(t, httpSrv.Listener.Addr().String())

	// 2. TLS HTTPS server with custom SAN certificate
	tlsCert := mustSelfSignedCert(t, "portal.example.test")
	tlsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tlsCert}})
	if err != nil {
		t.Fatal(err)
	}
	tlsSrv := &http.Server{
		ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html><head><title>Error</title></head><body>Whitelabel Error Page</body></html>"))
		}),
	}
	go func() { _ = tlsSrv.Serve(tlsLn) }()
	defer tlsSrv.Close()
	tlsPort := mustPort(t, tlsLn.Addr().String())

	// 3. Banner-first TCP server (SSH)
	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshLn.Close()
	go func() {
		for {
			c, err := sshLn.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
			_ = c.Close()
		}
	}()
	sshPort := mustPort(t, sshLn.Addr().String())

	// 4. Closed port
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := mustPort(t, closedLn.Addr().String())
	_ = closedLn.Close()

	rules := rule.CompileSet([]rule.Rule{
		{Key: "jenkins", Name: "Jenkins", Category: "service", DSL: `http.header="X-Jenkins" || http.body.title="Dashboard [Jenkins]"`},
		{Key: "spring-boot", Name: "Spring Boot", Category: "framework", DSL: `http.body.content="Whitelabel Error Page"`},
	})
	var mu sync.Mutex
	byPort := map[int]Observation{}
	scan := &Scan{
		IP:       "127.0.0.1",
		Hostname: "",
		Ports:    []int{closedPort, httpPort, tlsPort, sshPort},
		Rules:    rules,
		OnOpen: func(obs Observation) {
			mu.Lock()
			byPort[obs.Port] = obs
			mu.Unlock()
		},
	}
	if err := scan.Run(context.Background()); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if scan.Done() != 4 {
		t.Fatalf("scan processed %d ports, want 4", scan.Done())
	}
	if len(byPort) != 3 {
		t.Fatalf("expected 3 open ports, got %d (%+v)", len(byPort), byPort)
	}

	httpObs := byPort[httpPort]
	if httpObs.Protocol != "http" || httpObs.Security != "plain" || httpObs.HTTPStatusCode == nil || *httpObs.HTTPStatusCode != 200 {
		t.Fatalf("unexpected plain HTTP observation: %+v", httpObs)
	}
	if !strings.Contains(httpObs.HTTPHeaders, "X-Jenkins: 2.440") || httpObs.HTTPTitle != "Dashboard [Jenkins]" ||
		httpObs.IconHash == nil || httpObs.IconMD5 == "" || !slices.Contains(httpObs.Technologies, "Jenkins") {
		t.Fatalf("missing HTTP headers/title/icon/tech on plain HTTP observation: %+v", httpObs)
	}

	tlsObs := byPort[tlsPort]
	if tlsObs.Protocol != "http" || tlsObs.Security != "tls" || tlsObs.CertificateSHA256 == "" || tlsObs.TLSVersion == "" ||
		!slices.Contains(tlsObs.Technologies, "Spring Boot") {
		t.Fatalf("unexpected TLS observation: %+v", tlsObs)
	}
	if !slices.Equal(CertDomains(tlsObs.CertificateSANs), []string{"portal.example.test"}) || !strings.Contains(tlsObs.HTTPBody, "Whitelabel Error Page") {
		t.Fatalf("missing cert SAN or HTTPS body on TLS observation: %+v", tlsObs)
	}

	sshObs := byPort[sshPort]
	if sshObs.Protocol != "ssh" || !strings.Contains(sshObs.RawBanner, "OpenSSH_9.6") {
		t.Fatalf("unexpected SSH banner observation: %+v", sshObs)
	}
}

func TestScanAbortsOnFatalDialErrors(t *testing.T) {
	ports := make([]int, 500)
	for i := range ports {
		ports[i] = i + 1
	}

	// 1. Outbound blocked (EHOSTUNREACH) aborts quickly instead of silently returning 0 open ports.
	blocked := &Scan{
		IP:          "198.51.100.1",
		Ports:       ports,
		Concurrency: 8,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH}
		},
	}
	err := blocked.Run(context.Background())
	if !errors.Is(err, syscall.EHOSTUNREACH) {
		t.Fatalf("blocked scan error = %v, want EHOSTUNREACH", err)
	}
	if blocked.Done() >= len(ports) {
		t.Fatalf("blocked scan processed all %d ports instead of aborting early", blocked.Done())
	}

	// 2. Small targeted probe (2 ports) also fails when every port hits EHOSTUNREACH.
	small := &Scan{
		IP:          "198.51.100.1",
		Ports:       []int{80, 443},
		Concurrency: 2,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH}
		},
	}
	if err := small.Run(context.Background()); !errors.Is(err, syscall.EHOSTUNREACH) {
		t.Fatalf("small probe error = %v, want EHOSTUNREACH", err)
	}

	// 3. Local FD exhaustion (EMFILE) fails the scan even when a port already opened.
	var openCount int
	var mu sync.Mutex
	exhausted := &Scan{
		IP:          "198.51.100.2",
		Ports:       ports,
		Concurrency: 8,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			mu.Lock()
			first := openCount == 0
			openCount++
			mu.Unlock()
			if first {
				c1, c2 := net.Pipe()
				go func() {
					_, _ = c2.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
					_ = c2.Close()
				}()
				return c1, nil
			}
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EMFILE}
		},
	}
	if err := exhausted.Run(context.Background()); !errors.Is(err, syscall.EMFILE) {
		t.Fatalf("exhausted scan error = %v, want EMFILE", err)
	}

	// 4. Normal closed/filtered ports (ECONNREFUSED, timeout) finish without error.
	closed := &Scan{
		IP:          "198.51.100.3",
		Ports:       ports[:40],
		Concurrency: 8,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		},
	}
	if err := closed.Run(context.Background()); err != nil {
		t.Fatalf("closed ports scan returned unexpected error: %v", err)
	}
	if closed.Done() != 40 {
		t.Fatalf("closed scan done = %d, want 40", closed.Done())
	}
}

func TestScanDialTimeoutUsesLongerWindowForPriorityAndSmallScans(t *testing.T) {
	full := &Scan{Ports: AllPorts()}
	if got := full.dialTimeout(443); got != priorityConnectTimeout {
		t.Fatalf("full scan port 443 timeout = %v, want %v", got, priorityConnectTimeout)
	}
	if got := full.dialTimeout(54321); got != connectTimeout {
		t.Fatalf("full scan port 54321 timeout = %v, want %v", got, connectTimeout)
	}
	probe := &Scan{Ports: []int{54321}}
	if got := probe.dialTimeout(54321); got != priorityConnectTimeout {
		t.Fatalf("small probe port 54321 timeout = %v, want %v", got, priorityConnectTimeout)
	}
}

func mustPort(t *testing.T, addr string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustSelfSignedCert(t *testing.T, dnsName string) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{dnsName},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

// 经网桥跳板链扫描: 端口建连, HTTP 与 TLS 重连, Banner 与服务识别全都经 Dial, 目标地址原样交给它 (这里的目标只有 Dial 连得到).
func TestScanDialsEveryConnectionThroughDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><head><title>Behind the bridge</title></head></html>"))
	}))
	defer srv.Close()
	var mu sync.Mutex
	asked := map[string]int{}
	var got []Observation
	s := &Scan{
		IP:          "203.0.113.9",
		Ports:       []int{8080},
		Concurrency: 1,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			mu.Lock()
			asked[network+" "+address]++
			mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
		OnOpen: func(o Observation) { got = append(got, o) },
	}
	if err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].HTTPTitle != "Behind the bridge" || got[0].IP != "203.0.113.9" {
		t.Fatalf("经 Dial 探到的观测: %+v", got)
	}
	if len(asked) != 1 || asked["tcp 203.0.113.9:8080"] == 0 {
		t.Fatalf("每次建连都经 Dial 连目标: %v", asked)
	}
}

// 节点上的指纹求值带上任务的网络平面与资产种类: 按 asset.network_id, host.network 与 asset.kind 写的规则在节点上同样命中.
func TestApplyRulesSeesTheTaskNetworkAndAssetKind(t *testing.T) {
	rules := rule.CompileSet([]rule.Rule{
		{Key: "lan-ssh", Name: "LAN SSH", Category: "service", DSL: `asset.network_id=7 && service.protocol="ssh"`},
		{Key: "corp-net", Name: "Corp net", Category: "service", DSL: `host.network="corp"`},
		{Key: "any-site", Name: "Any site", Category: "service", DSL: `asset.kind="site"`},
	})
	endpoint := Observation{IP: "10.0.0.5", Port: 22, Protocol: "ssh"}
	endpoint.ApplyRules(rules, 7, "corp")
	if !slices.Contains(endpoint.Technologies, "LAN SSH") || !slices.Contains(endpoint.Technologies, "Corp net") || slices.Contains(endpoint.Technologies, "Any site") {
		t.Fatalf("端点按网络平面命中, 不是站点: %v", endpoint.Technologies)
	}
	site := Observation{IP: "10.0.0.5", Hostname: "app.corp", Port: 443, Protocol: "https"}
	site.ApplyRules(rules, 1, "")
	if !slices.Contains(site.Technologies, "Any site") || slices.Contains(site.Technologies, "LAN SSH") || slices.Contains(site.Technologies, "Corp net") {
		t.Fatalf("带主机名的观测是站点, 公网平面不命中内网规则: %v", site.Technologies)
	}
}
