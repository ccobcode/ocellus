package router

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// captureLog 把默认 logger 换成写进缓冲区的一份, 测试结束换回.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// 开发服务的反向代理: 浏览器中止的请求不记日志; 开发服务连不上时记一条并回 502.
func TestConsoleProxyCancellationIsNotAFailure(t *testing.T) {
	logged := captureLog(t)

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	h, err := consoleHandler(slow.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/src/main.tsx", nil))
	if strings.Contains(logged.String(), "console dev server proxy failed") {
		t.Fatalf("a canceled request was logged as a proxy failure:\n%s", logged)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	h, err = consoleHandler(gone.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusBadGateway || !strings.Contains(logged.String(), "console dev server proxy failed") {
		t.Fatalf("an unreachable dev server: status %d, log %q; want 502 and one log line", w.Code, logged)
	}
}

// 批量登记里一项的内部错误照常写成 internal error; 上下文被取消时不记错误日志.
func TestItemErrorSkipsTheLogForCanceledRequests(t *testing.T) {
	logged := captureLog(t)
	if got := itemError(fmt.Errorf("register 10.0.0.1: %w", context.Canceled)); got != "internal error" || logged.Len() != 0 {
		t.Fatalf("canceled: %q, log %q; want internal error and no log", got, logged)
	}
	if got := itemError(errors.New("boom")); got != "internal error" || !strings.Contains(logged.String(), "register host failed") {
		t.Fatalf("internal: %q, log %q; want internal error and one log line", got, logged)
	}
}
