package nodeexec

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

func TestNodeAgentClaimsProbesAndServesReverseTunnel(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-3-7-sonnet"}]}`))
	}))
	t.Cleanup(apiSrv.Close)

	// Start a TCP echo service on the "node's local network" to verify the reverse tunnel dials it.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echoLn.Close() })
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	completed := make(chan nodeapi.ProbeResult, 1)
	tunnelCh := make(chan *dialer.TunnelClient, 1)
	var claimed sync.Once

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == nodeapi.TunnelPath {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			tc, err := dialer.NewTunnelClient(websocket.NetConn(r.Context(), ws, websocket.MessageBinary))
			if err != nil {
				_ = ws.CloseNow()
				return
			}
			select {
			case tunnelCh <- tc:
			default:
			}
			tc.Wait()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeOK := func(data any) {
			raw, _ := json.Marshal(map[string]any{"code": 200, "message": "ok", "data": data})
			_, _ = w.Write(raw)
		}
		switch r.URL.Path {
		case "/api/v1/nodes/heartbeat":
			rules := rule.DefaultProbeRules()
			writeOK(nodeapi.Heartbeat{
				ProbeRuleRevision: rule.ProbeRevision(rules),
				ProbeRules:        rules,
			})
		case "/api/v1/nodes/claim":
			var out nodeapi.Claim
			claimed.Do(func() {
				out.Probes = []nodeapi.ProbeTask{{
					ID: 77,
					Resource: nodeapi.ProbeResource{
						ID:       3,
						Kind:     "anthropic",
						Address:  apiSrv.URL,
						Password: "sk-ant-valid",
					},
				}}
			})
			if len(out.Probes) == 0 {
				time.Sleep(80 * time.Millisecond)
			}
			writeOK(out)
		case "/api/v1/nodes/probes/77/complete":
			var res nodeapi.ProbeResult
			_ = json.NewDecoder(r.Body).Decode(&res)
			select {
			case completed <- res:
			default:
			}
			writeOK(struct{}{})
		default:
			t.Errorf("unexpected gateway call: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gw.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Gateway:         gw.URL,
			Token:           "ocn_1_secret",
			Name:            "test-node",
			Capacity:        2,
			PortConcurrency: 16,
			Version:         "test",
			StateDir:        t.TempDir(),
			Ports:           []int{80},
		})
	}()

	select {
	case res := <-completed:
		if !res.Valid || res.Identity["provider"] != "anthropic" {
			t.Fatalf("unexpected completed probe result: %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for probe 77 completion")
	}

	var tc *dialer.TunnelClient
	select {
	case tc = <-tunnelCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for node reverse tunnel")
	}
	defer tc.Close()

	conn, err := tc.DialContext(ctx, "tcp", echoLn.Addr().String())
	if err != nil {
		t.Fatalf("reverse tunnel dial failed: %v", err)
	}
	_, _ = io.WriteString(conn, "hello-node")
	buf := make([]byte, 10)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello-node" {
		t.Fatalf("reverse tunnel echo mismatch: %q (%v)", string(buf), err)
	}
	_ = conn.Close()

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("node Run returned error: %v", err)
	}
}
