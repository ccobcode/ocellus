package nodeexec

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/scanner"
)

// .onion 任务不解析域名，地址原样交给代理出口：接通的端口报为没有 IP 的站点；一个端口都没接通按失败交回，没有路线的不执行。
func TestOnionTaskGoesThroughTheProxyByName(t *testing.T) {
	const onion = "exampleexampleexample.onion"
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>hidden</title>"))
	}))
	defer site.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	proxy := &dialer.ProxyServer{Route: func(context.Context, string, string) (dialer.DialFunc, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != onion+":8080" {
				return nil, errors.New("refused")
			}
			return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
		}, nil
	}}
	go func() { _ = proxy.Serve(t.Context(), ln) }()

	run := func(domain string, ports []int, routed bool) (nodeapi.Result, error) {
		task := nodeapi.Task{ID: 1, Kind: nodeapi.KindDomain, Payload: nodeapi.Payload{Domain: domain}, NetworkID: 1, NetworkKey: "public"}
		if routed {
			task.Hops = []nodeapi.Hop{{Kind: "proxy", ProxyURL: "socks5h://org1:x@" + ln.Addr().String()}}
		}
		a := &agent{cfg: Config{Ports: ports, PortConcurrency: 4}}
		return a.executeDomain(t.Context(), &job[nodeapi.Task]{task: task})
	}
	res, err := run(onion, []int{80, 8080}, true)
	if err != nil || len(res.Observations) != 1 {
		t.Fatalf("result %+v (%v), want the one open port", res, err)
	}
	var o scanner.Observation
	if err := json.Unmarshal(res.Observations[0], &o); err != nil {
		t.Fatal(err)
	}
	if o.IP != "" || o.Hostname != onion || o.Port != 8080 || o.HTTPTitle != "hidden" {
		t.Fatalf("observation %+v", o)
	}
	if _, err := run(onion, []int{80}, true); err == nil || !strings.Contains(err.Error(), "answered through the bridge") {
		t.Fatalf("nothing answered: err = %v", err)
	}
	if _, err := run(onion, []int{8080}, false); err == nil || !strings.Contains(err.Error(), "carries no route") {
		t.Fatalf("no route: err = %v", err)
	}
}
