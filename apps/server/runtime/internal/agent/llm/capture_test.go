package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 失败请求的现场: 最终失败时错误上带着最后一次尝试的请求与响应, 每次尝试的结果, 以及失败的归类.

// toolRound 是一段以两个并行工具调用和它们的结果结尾的历史.
func toolRound() loop.Request {
	return loop.Request{
		Profile: loop.Profile{Provider: 7, Model: "m", MaxOutput: 1024},
		System:  []string{"sys"},
		Messages: []loop.Message{
			{Role: "user", Parts: []loop.Part{{Type: "text", Text: "a"}}},
			{Role: "assistant", Parts: []loop.Part{{Type: "text", Text: "b"}}},
			{Role: "user", Parts: []loop.Part{{Type: "text", Text: "c"}}},
			{Role: "assistant", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "t1", Name: "Read", Input: json.RawMessage(`{"path":"x"}`)},
				{Type: "tool_call", ToolUseID: "t2", Name: "Read", Input: json.RawMessage(`{"path":"y"}`)},
			}},
			{Role: "user", Parts: []loop.Part{
				{Type: "tool_result", ToolUseID: "t1", Output: "out1"},
				{Type: "tool_result", ToolUseID: "t2", Output: "out2"},
			}},
		},
	}
}

func failedRequest(t *testing.T, err error) *loop.FailedRequest {
	t.Helper()
	var fr *loop.FailedRequest
	if !errors.As(err, &fr) {
		t.Fatalf("最终失败要带着现场: %T %v", err, err)
	}
	return fr
}

// 400 不重试: 记下状态码, 供应商的请求 id, 响应体全文, 去掉凭据的请求头; 请求体的 messages 只留最后的工具调用与结果, 其余字段照旧.
func TestARejectedRequestCarriesTheLastExchange(t *testing.T) {
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			body := `{"type":"error","error":{"type":"invalid_request_error","message":"messages.4: tool_result 不对"}}`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Request-Id", "req_123")
				w.Header().Set("Set-Cookie", "s=1")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			_, err := provider(t, format, srv.URL, Config{}).Stream(context.Background(), toolRound(), func(loop.Event) error { return nil })
			fr := failedRequest(t, err)
			if fr.Error() != errors.Unwrap(fr).Error() {
				t.Fatalf("错误文本不变: %q", fr.Error())
			}
			if fr.Status != 400 || fr.Cause != "invalid_request" || fr.RequestID != "req_123" || fr.Format != format || fr.Provider != 7 || fr.Model != "m" {
				t.Fatalf("状态码, 归类, 请求 id, 格式, 供应商与模型: %+v", fr)
			}
			if len(fr.Attempts) != 1 || fr.Attempts[0].Status != 400 || fr.Attempts[0].Error == "" {
				t.Fatalf("不可重试, 只有一次尝试: %+v", fr.Attempts)
			}
			if !strings.HasPrefix(fr.URL, srv.URL+"/") {
				t.Fatalf("请求地址: %s", fr.URL)
			}
			if string(fr.ResponseBody) != body || fr.ResponseSize != int64(len(body)) {
				t.Fatalf("错误响应留全文: %q (%d)", fr.ResponseBody, fr.ResponseSize)
			}
			if _, ok := fr.ResponseHeaders["Set-Cookie"]; ok || fr.ResponseHeaders["Request-Id"] != "req_123" {
				t.Fatalf("响应头去掉 Set-Cookie, 其余照留: %v", fr.ResponseHeaders)
			}
			for k := range fr.RequestHeaders {
				if strings.EqualFold(k, "X-Api-Key") || strings.EqualFold(k, "Authorization") {
					t.Fatalf("请求头去掉凭据: %v", fr.RequestHeaders)
				}
			}
			if len(fr.RequestHeaders) == 0 {
				t.Fatal("其余请求头照留")
			}

			var sent struct {
				Model    string            `json:"model"`
				Messages []json.RawMessage `json:"messages"`
			}
			if err := json.Unmarshal(fr.RequestBody, &sent); err != nil {
				t.Fatalf("请求体仍是 JSON: %v", err)
			}
			// Anthropic: 助手的两个工具调用 + 用户的两个结果; OpenAI: 系统, 三条对话被省略, 留下助手的调用和两条 tool 消息.
			wantKept, wantOmitted := 2, 3
			if format == "openai" {
				wantKept, wantOmitted = 3, 4
			}
			if sent.Model != "m" || len(sent.Messages) != wantKept || fr.MessagesOmitted != wantOmitted {
				t.Fatalf("messages 留 %d 条, 省略 %d 条: 留了 %d 条, 省略 %d 条, model=%q", wantKept, wantOmitted, len(sent.Messages), fr.MessagesOmitted, sent.Model)
			}
			if !strings.Contains(string(sent.Messages[0]), "t1") || !strings.Contains(string(sent.Messages[len(sent.Messages)-1]), "out2") {
				t.Fatalf("留下的是最后的工具调用与结果: %s", fr.RequestBody)
			}
		})
	}
}

// 可重试的失败用尽重试: 每次尝试都记下, 归类为服务端的问题.
func TestRetriesThatRunOutRecordEveryAttempt(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
			}))
			defer srv.Close()
			_, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 2}), context.Background(), nil)
			fr := failedRequest(t, err)
			if hits.Load() != 3 || len(fr.Attempts) != 3 || !strings.Contains(fr.Error(), "after 2 retries") {
				t.Fatalf("试了 3 次, 都记下: hits=%d attempts=%+v err=%v", hits.Load(), fr.Attempts, fr)
			}
			for i, a := range fr.Attempts {
				if a.Status != 503 || a.At.IsZero() || (i > 0 && a.At.Before(fr.Attempts[i-1].At)) {
					t.Fatalf("每次尝试的状态码与开始时间: %+v", fr.Attempts)
				}
			}
			if fr.Cause != "server" || fr.Status != 503 {
				t.Fatalf("归类为服务端: %+v", fr)
			}
		})
	}
}

// 调用方不要了 (取消): 不是最终失败, 不带现场.
func TestACancelledCallCarriesNoFailedRequest(t *testing.T) {
	srv, _ := hangingServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := stream(provider(t, "anthropic", srv.URL, Config{}), ctx, nil)
	var fr *loop.FailedRequest
	if err == nil || errors.As(err, &fr) {
		t.Fatalf("取消的调用不带现场: %v", err)
	}
}

// 流到一半停住: 响应体只留末尾, 另记收到的总字节数; 归类为超时.
func TestAStalledStreamKeepsOnlyTheTailOfTheResponse(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for i := range 2000 { // SSE 注释, 不产生事件
			_, _ = fmt.Fprintf(w, ": padding %04d %s\n", i, strings.Repeat("x", 40))
		}
		_, _ = w.Write([]byte(": the end\n"))
		w.(http.Flusher).Flush()
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(done)
	_, err := stream(provider(t, "anthropic", srv.URL, Config{IdleTimeout: 200 * time.Millisecond, MaxRetries: -1}), context.Background(), nil)
	fr := failedRequest(t, err)
	if fr.Cause != "timeout" || fr.Status != 200 {
		t.Fatalf("空闲超时: %+v", fr)
	}
	if len(fr.ResponseBody) != maxResponseTail || fr.ResponseSize <= maxResponseTail || !strings.HasSuffix(string(fr.ResponseBody), ": the end\n") {
		t.Fatalf("只留末尾 %d 字节: 留了 %d, 共 %d", maxResponseTail, len(fr.ResponseBody), fr.ResponseSize)
	}
}

// 连不上: 没有响应, 归类为网络; 请求照样记下.
func TestAnUnreachableProviderIsANetworkFailure(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	_, err := stream(provider(t, "openai", addr, Config{MaxRetries: -1}), context.Background(), nil)
	fr := failedRequest(t, err)
	if fr.Cause != "network" || fr.Status != 0 || fr.URL == "" || len(fr.RequestBody) == 0 || fr.ResponseHeaders != nil {
		t.Fatalf("连不上: %+v", fr)
	}
}

// 地址里的用户名密码去掉, 凭据类的查询参数只留名字.
func TestCleanURLDropsCredentials(t *testing.T) {
	u, _ := url.Parse("https://user:pass@gw.example.com/v1/messages?api-version=1&key=abc")
	got := cleanURL(u)
	if strings.Contains(got, "user") || strings.Contains(got, "pass") || strings.Contains(got, "abc") || !strings.Contains(got, "api-version=1") || !strings.Contains(got, "key=REDACTED") {
		t.Fatalf("cleanURL: %s", got)
	}
}
