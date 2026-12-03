package nodeexec

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
)

// 公网平面上的 127.0.0.1 是这个节点自己: 节点不扫它, 以说明原因的失败交回任务 (它属于某台主机的局部平面).
func TestNodeRefusesHostScopedTargetsOfThePublicPlane(t *testing.T) {
	var mu sync.Mutex
	claimed := false
	reasons := make(chan string, 1)
	ok := func(w http.ResponseWriter, data any) {
		raw, _ := json.Marshal(map[string]any{"code": 200, "data": data})
		_, _ = w.Write(raw)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/nodes/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		ok(w, nodeapi.Heartbeat{Lost: []int64{}})
	})
	mux.HandleFunc("POST /api/v1/nodes/claim", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := !claimed
		claimed = true
		mu.Unlock()
		tasks := []nodeapi.Task{}
		if first {
			tasks = append(tasks, nodeapi.Task{ID: 7, Kind: nodeapi.KindIP, Payload: nodeapi.Payload{IP: "127.0.0.1"}, Attempts: 1, NetworkID: 1, NetworkKey: "public"})
		} else {
			select {
			case <-r.Context().Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
		ok(w, nodeapi.Claim{Tasks: tasks})
	})
	mux.HandleFunc("POST /api/v1/nodes/tasks/7/fail", func(w http.ResponseWriter, r *http.Request) {
		var in nodeapi.Failure
		_ = json.NewDecoder(r.Body).Decode(&in)
		reasons <- in.Reason
		ok(w, nil)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Gateway: srv.URL, Token: "tok", Name: "n", Capacity: 1, PortConcurrency: 1, Version: "1.0.0",
			StateDir: t.TempDir(), Ports: []int{1}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}()
	select {
	case reason := <-reasons:
		if !strings.Contains(reason, "loopback") || !strings.Contains(reason, "local plane") {
			t.Fatalf("fail reason = %q", reason)
		}
	case err := <-done:
		t.Fatalf("the node stopped before failing the task: %v", err)
	case <-ctx.Done():
		t.Fatal("the node did not fail the task")
	}
	cancel()
	<-done
}
