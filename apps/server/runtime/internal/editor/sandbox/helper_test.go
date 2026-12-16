//go:build unix

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// 一次性辅助容器删不掉时记 Warn (带容器 id 与目标), 容器已经不在了不算失败; 删除总是强制并连带卷, 调用方取消后照样发出.
func TestRemovingTheHelperContainerReportsAFailure(t *testing.T) {
	status := map[string]int{"gone": http.StatusNotFound, "stuck": http.StatusInternalServerError, "ok": http.StatusNoContent}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /v1.43/containers/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("force") != "1" && r.URL.Query().Get("force") != "true" {
			t.Errorf("删除辅助容器要强制: %s", r.URL.RawQuery)
		}
		code := status[r.PathValue("id")]
		w.WriteHeader(code)
		if code >= 400 {
			_, _ = fmt.Fprint(w, `{"message":"cannot remove"}`)
		}
	})
	api, err := newDockerAPI(fakeEngine(t, mux))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(prev)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, id := range []string{"ok", "gone"} {
		api.removeHelper(ctx, id, "ws-1")
	}
	if logged.Len() != 0 {
		t.Fatalf("删掉了与已经不在的不记日志: %s", logged.String())
	}
	api.removeHelper(ctx, "stuck", "ws-1")
	if out := logged.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "container=stuck") || !strings.Contains(out, "target=ws-1") {
		t.Fatalf("删不掉要记 Warn: %q", out)
	}
}
