package llm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/openai/openai-go/v3"
)

// 模型请求的期限与重试。一个挂住的假服务端（不返回，或流到一半停住）要在配置的期限内报错，不拖到本轮的运行超时。

// fastRetry 把重试退避缩短（测试用）。
func fastRetry(t *testing.T) {
	t.Helper()
	old := retryPolicy
	retryPolicy.Initial = 5 * time.Millisecond
	t.Cleanup(func() { retryPolicy = old })
}

var formats = []string{"anthropic", "openai"}

// firstFrame 是一个标准流的开头（还没有任何文本）。
func firstFrame(format string) string {
	if format == "openai" {
		return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n"
	}
	return "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
}

// textFrames 是带一段文本并正常结束的流的其余部分。
func textFrames(format string) string {
	if format == "openai" {
		return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"hi"}}]}` + "\n\n" +
			`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
			"data: [DONE]\n\n"
	}
	return "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
}

// textPrefix 是 textFrames 截到第一段文本为止的部分：发完它，调用方已经收到了文本。
func textPrefix(format string) string {
	frames := textFrames(format)
	if format == "openai" {
		return frames[:strings.Index(frames, "\n\n")+2]
	}
	return frames[:strings.Index(frames, "event: content_block_stop")]
}

// hangingServer 收到请求后一直不返回，直到客户端断开或测试结束；hits 是收到的请求数。
func hangingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := new(atomic.Int32)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) })
	return srv, hits
}

// startHTTP2 以 TLS 启动 srv 并开 HTTP/2，让 http.DefaultTransport（适配器的传输）信任它的证书，走 HTTP/2；测试结束时关掉 srv，还原传输。
// 要在 provider 之前调用：适配器构造时取 http.DefaultTransport。
func startHTTP2(t *testing.T, srv *httptest.Server) {
	t.Helper()
	srv.EnableHTTP2 = true
	srv.StartTLS()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() {
		http.DefaultTransport = old
		srv.Close()
	})
}

func provider(t *testing.T, format, url string, cfg Config) loop.Provider {
	t.Helper()
	p, err := New(loop.Profile{Format: format}, url, "k", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stream(p loop.Provider, ctx context.Context, got *[]string) (loop.Reply, error) {
	return p.Stream(ctx, loop.Request{Profile: loop.Profile{Model: "m", MaxOutput: 1024}}, func(ev loop.Event) error {
		if got != nil {
			*got = append(*got, ev.Text)
		}
		return nil
	})
}

// 服务端收到请求之后一直不返回：空闲超时到了就报错（可重试，用尽后带着已重试的次数），远早于调用方的 ctx 期限（本轮的运行超时）。
func TestAHungServerFailsWithinTheIdleTimeoutAndIsRetriedAFixedNumberOfTimes(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			srv, hits := hangingServer(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // 相当于本轮的运行超时
			defer cancel()
			began := time.Now()
			_, err := stream(provider(t, format, srv.URL, Config{IdleTimeout: 150 * time.Millisecond, MaxRetries: 1}), ctx, nil)
			if !errors.Is(err, errIdle) || !strings.Contains(err.Error(), "after 1 retries") {
				t.Fatalf("空闲超时报错, 带着重试次数: %v", err)
			}
			if d := time.Since(began); d > 3*time.Second {
				t.Fatalf("在空闲超时内报错, 不拖到运行超时: %v", d)
			}
			if hits.Load() != 2 {
				t.Fatalf("试了 1 + 1 次: %d", hits.Load())
			}
		})
	}
}

// 流到一半停住：无论是否交出过内容，空闲超时都按配置重试，用尽后报错。
func TestAStalledStreamRetriesEvenAfterContentWasDelivered(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		for _, delivered := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/delivered=%v", format, delivered), func(t *testing.T) {
				var hits atomic.Int32
				done := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, firstFrame(format))
					if delivered {
						_, _ = io.WriteString(w, textPrefix(format)) // 只发到第一段文本为止，之后停住
					}
					w.(http.Flusher).Flush()
					select {
					case <-done:
					case <-r.Context().Done():
					}
				}))
				defer srv.Close()
				defer close(done)
				var got []string
				began := time.Now()
				_, err := stream(provider(t, format, srv.URL, Config{IdleTimeout: 200 * time.Millisecond, MaxRetries: 2}), context.Background(), &got)
				if !errors.Is(err, errIdle) {
					t.Fatalf("流停住, 空闲超时报错: %v (交出的内容 %q)", err, got)
				}
				if d := time.Since(began); d > 4*time.Second {
					t.Fatalf("在空闲超时内报错: %v", d)
				}
				want := int32(3) // 1 + 2 次重试
				if delivered {
					if len(got) == 0 {
						t.Fatal("应当已经交出了文本")
					}
				}
				if hits.Load() != want {
					t.Fatalf("请求次数 %d, want %d", hits.Load(), want)
				}
			})
		}
	}
}

// 超时后第二次成功：重试事件沿用现有预算，最终回复只包含成功尝试的内容。
func TestATimedOutStreamCanRecoverAfterDeliveringText(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		for _, idle := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/idle=%v", format, idle), func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if hits.Add(1) == 1 {
						_, _ = io.WriteString(w, firstFrame(format)+textPrefix(format))
						w.(http.Flusher).Flush()
						<-r.Context().Done()
						return
					}
					_, _ = io.WriteString(w, firstFrame(format)+textFrames(format))
				}))
				defer srv.Close()
				cfg := Config{IdleTimeout: time.Second, RequestTimeout: 150 * time.Millisecond, MaxRetries: 2}
				if idle {
					cfg.IdleTimeout, cfg.RequestTimeout = cfg.RequestTimeout, cfg.IdleTimeout
				}
				var retries []loop.Retry
				reply, err := provider(t, format, srv.URL, cfg).Stream(context.Background(), loop.Request{Profile: loop.Profile{Model: "m", MaxOutput: 1024}}, func(ev loop.Event) error {
					if ev.Retry != nil {
						retries = append(retries, *ev.Retry)
					}
					return nil
				})
				if err != nil || hits.Load() != 2 || len(reply.Parts) != 1 || len(retries) != 1 || retries[0].Attempt != 1 || retries[0].Max != 2 {
					t.Fatalf("超时后重试成功: err=%v hits=%d reply=%+v retries=%+v", err, hits.Load(), reply, retries)
				}
			})
		}
	}
}

// toolArgsPrefix 是一个工具调用开了头，参数只流出一段就停住的流（接在 firstFrame 之后）。
func toolArgsPrefix(format string) string {
	if format == "openai" {
		return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"Write","arguments":"{\"path\""}}]}}]}` + "\n\n"
	}
	return "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"Write\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\"\"}}\n\n"
}

// 工具调用的参数流到一半停住：参数增量带着工具名交给调用方（显示进度用），但不算交出了内容，照常重试；每次等着重试时交给调用方一个 retry 事件
// （第几次，至多几次，何时再试，刚才失败的原因）。
func TestAStreamStalledInToolArgumentsIsStillRetried(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var hits atomic.Int32
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, firstFrame(format)+toolArgsPrefix(format))
				w.(http.Flusher).Flush()
				select {
				case <-done:
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			defer close(done)
			var got []loop.Event
			p := provider(t, format, srv.URL, Config{IdleTimeout: 200 * time.Millisecond, MaxRetries: 2})
			_, err := p.Stream(context.Background(), loop.Request{Profile: loop.Profile{Model: "m", MaxOutput: 1024}}, func(ev loop.Event) error {
				got = append(got, ev)
				return nil
			})
			if !errors.Is(err, errIdle) {
				t.Fatalf("流停住, 空闲超时报错: %v", err)
			}
			if hits.Load() != 3 {
				t.Fatalf("参数增量不算交出内容, 应当重试: 请求次数 %d, want 3", hits.Load())
			}
			var kinds []string
			for _, ev := range got {
				kinds = append(kinds, ev.Kind)
			}
			if strings.Join(kinds, " ") != "tool_input retry tool_input retry tool_input" || got[0].Name != "Write" || got[0].Text != `{"path"` {
				t.Fatalf("每次尝试交出一段带工具名的参数增量, 两次之间告诉调用方在等重试: %+v", got)
			}
			for i, ev := range []loop.Event{got[1], got[3]} {
				if r := ev.Retry; r == nil || r.Attempt != i+1 || r.Max != 2 || !strings.Contains(r.Error, "went idle") || r.At.IsZero() {
					t.Fatalf("第 %d 次重试: %+v", i+1, ev.Retry)
				}
			}
		})
	}
}

// 暂时性的失败（500、429）重试到成功；参数错误（400）不重试。
func TestTransientFailuresAreRetriedButClientErrorsAreNot(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var hits atomic.Int32
			codes := []int{500, 429}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(hits.Add(1))
				if n <= len(codes) {
					w.WriteHeader(codes[n-1])
					_, _ = io.WriteString(w, `{"error":{"message":"busy"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, firstFrame(format)+textFrames(format))
			}))
			defer srv.Close()
			var got []string
			reply, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 3}), context.Background(), &got)
			if err != nil || hits.Load() != 3 || len(reply.Parts) == 0 {
				t.Fatalf("500, 429 之后第三次成功: err=%v hits=%d reply=%+v", err, hits.Load(), reply)
			}

			var bad atomic.Int32
			srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bad.Add(1)
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"error":{"message":"bad request"}}`)
			}))
			defer srv2.Close()
			if _, err := stream(provider(t, format, srv2.URL, Config{MaxRetries: 3}), context.Background(), nil); err == nil || bad.Load() != 1 {
				t.Fatalf("400 不重试: err=%v hits=%d", err, bad.Load())
			}
		})
	}
}

// 同两家 SDK: 409 重试；错误响应带的 x-should-retry 优先于状态码（false 让 500 不再重试，true 让 400 重试）。
func TestConflictsAreRetriedAndXShouldRetryWins(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		for _, c := range []struct {
			name   string
			code   int
			header string
			hits   int32
		}{
			{"409", 409, "", 3},
			{"500 x-should-retry false", 500, "false", 1},
			{"400 x-should-retry true", 400, "true", 3},
		} {
			t.Run(format+"/"+c.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					if c.header != "" {
						w.Header().Set("X-Should-Retry", c.header)
					}
					w.WriteHeader(c.code)
					_, _ = io.WriteString(w, `{"error":{"message":"x"}}`)
				}))
				defer srv.Close()
				if _, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 2}), context.Background(), nil); err == nil || hits.Load() != c.hits {
					t.Fatalf("err=%v hits=%d, want %d", err, hits.Load(), c.hits)
				}
			})
		}
	}
}

// 归因：每种错误类型一个归因，timeout_error 归因为 timeout；类型认不得时看状态码。
func TestClassifyCauses(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"timeout_error", &openai.Error{StatusCode: 504, Type: "timeout_error"}, "timeout"},
		{"overloaded", &openai.Error{StatusCode: 529, Type: "overloaded_error"}, "server"},
		{"request_too_large", &openai.Error{StatusCode: 413, Type: "request_too_large"}, "invalid_request"},
		{"context_length_exceeded", &openai.Error{StatusCode: 400, Type: "invalid_request_error", Code: "context_length_exceeded"}, "context_window"},
		{"不会好的类型优先", &openai.Error{StatusCode: 429, Type: "requests", Code: "insufficient_quota"}, "billing"},
		{"409 没有类型", &openai.Error{StatusCode: 409}, "server"},
		{"请求超时", errRequestTimeout, "timeout"},
		{"残缺 (只有文字)", errors.New("Partial response received"), "malformed"},
		{"连接被拒绝", &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}, "network"},
	} {
		if got := classify(c.err, nil).Cause; got != c.want {
			t.Errorf("%s: Cause = %q, want %q", c.name, got, c.want)
		}
	}
}

// 请求超出上下文窗口：各家与中转站的 400 都归为 context_window，不重试（loop 据此压缩之后接着跑）；
// 输出上限超过模型能力是配置有误，压缩救不了，仍归为 invalid_request。
func TestAContextOverflowIsAContextWindowFailure(t *testing.T) {
	for _, c := range []struct{ name, message, want string }{
		{"Anthropic", "prompt is too long: 210000 tokens > 200000 maximum", "context_window"},
		{"Anthropic 输入加输出", "input length and `max_tokens` exceed context limit: 188240 + 21333 > 200000, decrease input length or `max_tokens` and try again", "context_window"},
		{"OpenRouter 转 Relace", "Requested token count exceeds the model's maximum context length of 1048576 tokens. You requested a total of 1104001 tokens: 722441 tokens from the input messages and 381560 tokens for the completion.", "context_window"},
		{"OpenRouter", "This endpoint's maximum context length is 131072 tokens. However, you requested about 140000 tokens", "context_window"},
		{"OpenAI", "Your input exceeds the context window of this model", "context_window"},
		{"Gemini", "The input token count (1196265) exceeds the maximum number of tokens allowed (1048575)", "context_window"},
		{"Together", "The input (140000 tokens) is longer than the model's context length (131072 tokens).", "context_window"},
		{"llama.cpp", "the request exceeds the available context size, try increasing it", "context_window"},
		{"MiniMax", "invalid params, context window exceeds limit", "context_window"},
		{"中转站只在文本里带代码", "upstream error: context_length_exceeded", "context_window"},
		{"输出上限超过模型能力", "max_tokens: 381560 > 128000, which is the maximum allowed number of output tokens", "invalid_request"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": c.message}})
			}))
			defer srv.Close()
			_, err := stream(provider(t, "anthropic", srv.URL, Config{}), context.Background(), nil)
			if fr, ok := errors.AsType[*loop.FailedRequest](err); !ok || fr.Cause != c.want || hits.Load() != 1 {
				t.Fatalf("归为 %s, 不重试: %v (%+v), %d 次", c.want, err, fr, hits.Load())
			}
		})
	}
}

// 中转站以 403 报余额不足且不带 billing 类型：归为 billing（冷却几分钟），不当作密钥失效（冷却一天）。
func TestABalanceErrorBehindA403IsABillingFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`)
	}))
	defer srv.Close()
	_, err := stream(provider(t, "anthropic", srv.URL, Config{}), context.Background(), nil)
	if fr, ok := errors.AsType[*loop.FailedRequest](err); !ok || fr.Cause != "billing" {
		t.Fatalf("归为 billing: %v (%+v)", err, fr)
	}
}

// 单次调用的总期限：即使已交出内容且持续有心跳，超时也按配置重试，用尽后报错。
func TestTheRequestTimeoutBoundsASlowDrippingStream(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, firstFrame(format)+textPrefix(format))
				w.(http.Flusher).Flush()
				for {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(30 * time.Millisecond):
						_, _ = io.WriteString(w, ": ping\n\n")
						w.(http.Flusher).Flush()
					}
				}
			}))
			defer srv.Close()
			began := time.Now()
			_, err := stream(provider(t, format, srv.URL, Config{RequestTimeout: 400 * time.Millisecond, IdleTimeout: time.Minute, MaxRetries: 3}), context.Background(), nil)
			if !errors.Is(err, errRequestTimeout) {
				t.Fatalf("总期限到了报错: %v", err)
			}
			if d := time.Since(began); d > 4*time.Second || hits.Load() != 4 {
				t.Fatalf("每次尝试受总期限约束, 重试三次后报错: %v hits=%d", d, hits.Load())
			}
		})
	}
}

// 调用方不要了（本轮取消 / 运行超时）：原样返回 ctx 的错误，不重试。
func TestACancelledCallerIsNotRetried(t *testing.T) {
	fastRetry(t)
	srv, hits := hangingServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := stream(provider(t, "openai", srv.URL, Config{MaxRetries: 3}), ctx, nil)
	if err == nil || hits.Load() != 1 {
		t.Fatalf("不重试: err=%v hits=%d", err, hits.Load())
	}
}

// 默认值与硬上限：0 用默认值，超过上限按上限算，不允许不限时；重试次数 0 是默认值，负数是不重试。
func TestConfigDefaultsAndHardCaps(t *testing.T) {
	d := Config{}.normalized()
	if d.RequestTimeout != DefaultRequestTimeout || d.IdleTimeout != DefaultIdleTimeout || d.MaxRetries != DefaultMaxRetries {
		t.Fatalf("默认值: %+v", d)
	}
	c := Config{RequestTimeout: 100 * time.Hour, IdleTimeout: 100 * time.Hour, MaxRetries: 100}.normalized()
	if c.RequestTimeout != MaxRequestTimeout || c.IdleTimeout != MaxIdleTimeout || c.MaxRetries != MaxRetriesCap {
		t.Fatalf("硬上限: %+v", c)
	}
	if n := (Config{MaxRetries: -1}).normalized().MaxRetries; n != 0 {
		t.Fatalf("负数不重试: %d", n)
	}
}

// 收到数据会重置空闲计时：心跳间隔（50ms）小于空闲超时（200ms），总时长（700ms）大于空闲超时 —— 不报错，正常结束。
func TestDataArrivingResetsTheIdleTimer(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, firstFrame(format))
				w.(http.Flusher).Flush()
				for i := 0; i < 14; i++ { // 14 * 50ms = 700ms
					time.Sleep(50 * time.Millisecond)
					if format == "openai" {
						_, _ = io.WriteString(w, ": ping\n\n")
					} else {
						_, _ = io.WriteString(w, "event: ping\ndata: {\"type\": \"ping\"}\n\n")
					}
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, textFrames(format))
			}))
			defer srv.Close()
			began := time.Now()
			reply, err := stream(provider(t, format, srv.URL, Config{IdleTimeout: 200 * time.Millisecond, MaxRetries: -1}), context.Background(), nil)
			if err != nil || len(reply.Parts) == 0 {
				t.Fatalf("心跳间隔小于空闲超时, 不该报错: %v %+v", err, reply)
			}
			if time.Since(began) < 600*time.Millisecond {
				t.Fatalf("总时长应当大于空闲超时: %v", time.Since(began))
			}
		})
	}
}

// 流里服务端发来的错误（SDK 把 StatusCode 记成 200）：按错误类型判断是否暂时性 —— 过载 / 服务端出错 / 限流重试（还没交出内容的话），参数错误 / 余额不足不重试。
func TestErrorsInsideTheStreamAreClassifiedByTheirType(t *testing.T) {
	fastRetry(t)
	anth := func(typ string) string {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"" + typ + "\",\"message\":\"x\"}}\n\n"
	}
	oai := func(typ, code string) string {
		return "data: {\"error\":{\"message\":\"x\",\"type\":\"" + typ + "\",\"code\":" + code + "}}\n\n"
	}
	cases := []struct {
		format string
		label  string
		frame  string
		retry  bool
	}{
		{"anthropic", "overloaded_error", anth("overloaded_error"), true},
		{"anthropic", "api_error", anth("api_error"), true},
		{"anthropic", "rate_limit_error", anth("rate_limit_error"), true},
		{"anthropic", "invalid_request_error", anth("invalid_request_error"), false},
		{"anthropic", "authentication_error", anth("authentication_error"), false},
		{"openai", "server_error", oai("server_error", "null"), true},
		{"openai", "rate_limit_error", oai("rate_limit_error", "null"), true},
		{"openai", "invalid_request_error", oai("invalid_request_error", "null"), false},
		{"openai", "insufficient_quota", oai("insufficient_quota", `"insufficient_quota"`), false},
	}
	for _, c := range cases {
		t.Run(c.format+"/"+c.label, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := hits.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					_, _ = io.WriteString(w, firstFrame(c.format)+c.frame) // 第一次：还没交出内容就出错
					return
				}
				_, _ = io.WriteString(w, firstFrame(c.format)+textFrames(c.format))
			}))
			defer srv.Close()
			reply, err := stream(provider(t, c.format, srv.URL, Config{MaxRetries: 2}), context.Background(), nil)
			if c.retry && (err != nil || hits.Load() != 2 || len(reply.Parts) == 0) {
				t.Fatalf("暂时性错误应当重试到成功: err=%v hits=%d", err, hits.Load())
			}
			if !c.retry && (err == nil || hits.Load() != 1) {
				t.Fatalf("不是暂时性错误不该重试: err=%v hits=%d", err, hits.Load())
			}
		})
	}
	// 交出内容之后的流内错误：不重试（重试会让调用方收到重复的内容）。
	for _, format := range formats {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			tail := anth("overloaded_error")
			if format == "openai" {
				tail = oai("server_error", "null")
			}
			_, _ = io.WriteString(w, firstFrame(format)+textPrefix(format)+tail)
		}))
		var got []string
		_, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 2}), context.Background(), &got)
		srv.Close()
		if err == nil || hits.Load() != 1 || len(got) == 0 {
			t.Fatalf("%s: 已交出内容, 流内错误不重试: err=%v hits=%d got=%v", format, err, hits.Load(), got)
		}
	}
}

// 不会自己好的网络错误不重试：证书不被信任，域名不存在，URL 写错（不支持的协议）；连接被拒绝这类才重试。
// （用耗时区分：重试一次至少要等 retryPolicy.Initial 的四分之三；不重试的立刻返回。）
func TestNetworkErrorsThatWillNotFixThemselvesAreNotRetried(t *testing.T) {
	old := retryPolicy
	retryPolicy.Initial = 800 * time.Millisecond
	defer func() { retryPolicy = old }()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsSrv.Close()
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close() // 端口关了：连接被拒绝
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	httpsToPlain := "https://" + strings.TrimPrefix(plain.URL, "http://") // base URL 的协议写错：https 连到明文端口
	// （对端发来 TLS 告警的分类见 TestTLSAlertsFromThePeer：服务端写真实的字节，按连接数判断重试与否，不靠计时。）

	for _, format := range formats {
		for _, c := range []struct {
			name  string
			url   string
			retry bool
		}{
			{"x509 证书不被信任", tlsSrv.URL, false},
			{"域名不存在", "http://no-such-host.invalid:1", false},
			{"不支持的协议", "ftp://example.com", false},
			{"连接被拒绝", closedURL, true},
			{"https 连到明文端口 (协议写错)", httpsToPlain, false},
		} {
			t.Run(format+"/"+c.name, func(t *testing.T) {
				began := time.Now()
				_, err := stream(provider(t, format, c.url, Config{MaxRetries: 1}), context.Background(), nil)
				d := time.Since(began)
				if err == nil {
					t.Fatal("应当报错")
				}
				if c.retry && d < 550*time.Millisecond {
					t.Fatalf("暂时性的应当重试 (等了退避): %v %v", d, err)
				}
				if !c.retry && d > 300*time.Millisecond {
					t.Fatalf("不会自己好的不该重试: 用了 %v: %v", d, err)
				}
			})
		}
	}
}

// classify 对各种错误是否重试的判断（表驱动，补上端到端测不到的）。
func TestClassifyDecidesRetry(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"空闲超时", errIdle, true},
		{"提前断开", io.ErrUnexpectedEOF, true},
		{"连接被重置", &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "read", Err: syscall.ECONNRESET}}, true},
		{"拨号失败", &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: errors.New("i/o timeout")}}, true},
		{"x509 未知签发者", &url.Error{Op: "Post", URL: "https://x", Err: x509.UnknownAuthorityError{}}, false},
		{"x509 主机名不匹配", &url.Error{Op: "Post", URL: "https://x", Err: x509.HostnameError{}}, false},
		{"tls 证书校验", &url.Error{Op: "Post", URL: "https://x", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}, false},
		{"域名不存在", &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}}}, false},
		{"DNS 暂时失败", &url.Error{Op: "Post", URL: "http://x", Err: &net.DNSError{Err: "server misbehaving", Name: "x", IsTemporary: true}}, true},
		{"不支持的协议", &url.Error{Op: "Post", URL: "ftp://x", Err: errors.New(`unsupported protocol scheme "ftp"`)}, false},
		{"普通错误", errors.New("boom"), false},
		// 传输层的错误默认可重试（HTTP/2 的错误类型没导出，不是 net.Error），只排除已知不会自己好的。
		{"HTTP/2 流被重置 (请求时)", &url.Error{Op: "Post", URL: "https://x", Err: errors.New("stream error: stream ID 1; INTERNAL_ERROR; received from peer")}, true},
		{"HTTP/2 流被重置 (读响应体时, 没有 url.Error 包装)", fmt.Errorf("读流失败: %w", errors.New("stream error: stream ID 3; INTERNAL_ERROR; received from peer")), true},
		{"HTTP/2 GOAWAY", &url.Error{Op: "Post", URL: "https://x", Err: errors.New("http2: server sent GOAWAY and closed the connection; LastStreamID=1, ErrCode=NO_ERROR, debug=\"\"")}, true},
		{"HTTP/2 GOAWAY (读响应体时)", errors.New("http2: server sent GOAWAY and closed the connection; LastStreamID=5, ErrCode=ENHANCE_YOUR_CALM, debug=\"\""), true},
		{"HTTP/2 连接丢了", errors.New("http2: client connection lost"), true},
		// 响应体阶段的连接级错误（http2.ConnectionError 的文字、类型没导出）。
		{"HTTP/2 连接级错误 (PROTOCOL_ERROR)", fmt.Errorf("读流失败: %w", errors.New("connection error: PROTOCOL_ERROR")), true},
		{"HTTP/2 连接级错误 (FRAME_SIZE_ERROR)", errors.New("connection error: FRAME_SIZE_ERROR"), true},
		// 握手已经过了之后记录层出错（crypto/tls 在这种路径上给的 RecordHeaderError 不带 Conn）：不是 "对端不说 TLS"，照常重试。
		// 对端不说 TLS 的（带 Conn）见 TestTLSAlertsFromThePeer，那里用真实的字节。
		{"RecordHeaderError 不带 Conn", &url.Error{Op: "Post", URL: "https://x", Err: tls.RecordHeaderError{Msg: "tls: record header version mismatch"}}, true},
		{"url.Error 包着没见过的传输错误", &url.Error{Op: "Post", URL: "https://x", Err: errors.New("some new transport failure")}, true},
		{"非法请求头", &url.Error{Op: "Post", URL: "https://x", Err: errors.New(`net/http: invalid header field value for "Authorization"`)}, false},
		{"重定向太多", &url.Error{Op: "Post", URL: "https://x", Err: errors.New("stopped after 10 redirects")}, false},
		// 先看错误类型再看状态码。
		{"429 限流", &openai.Error{StatusCode: 429, Type: "requests", Code: "rate_limit_exceeded"}, true},
		{"429 余额不足 (OpenAI)", &openai.Error{StatusCode: 429, Type: "insufficient_quota", Code: "insufficient_quota"}, false},
		{"429 余额不足 (只有 code)", &openai.Error{StatusCode: 429, Code: "insufficient_quota"}, false},
		{"401 鉴权", &openai.Error{StatusCode: 401, Type: "invalid_request_error", Code: "invalid_api_key"}, false},
		{"500 没有类型", &openai.Error{StatusCode: 500}, true},
		{"409 锁超时", &openai.Error{StatusCode: 409}, true},
	}
	for _, c := range cases {
		if got := classify(c.err, nil).Retry; got != c.want {
			t.Errorf("%s: Retry = %v, want %v", c.name, got, c.want)
		}
	}
}

// HTTP/2 的流重置（和 GOAWAY）的类型没导出，也不是 net.Error：只按 "认得的暂时性错误" 放行会漏掉它们，一次服务端重置就让整轮失败。
// 用一个会中断 handler 的 HTTP/2 TLS 服务端：前两次请求被中断（响应头之前，或响应体读到一半），第三次成功；要重试到成功。
func TestAnHTTP2StreamResetIsRetried(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		for _, phase := range []string{"before-headers", "mid-body"} {
			t.Run(format+"/"+phase, func(t *testing.T) {
				var hits atomic.Int32
				var h2 atomic.Int32
				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.ProtoMajor == 2 {
						h2.Add(1)
					}
					if n := hits.Add(1); n <= 2 {
						if phase == "mid-body" {
							w.Header().Set("Content-Type", "text/event-stream")
							_, _ = io.WriteString(w, firstFrame(format))
							w.(http.Flusher).Flush()
							time.Sleep(20 * time.Millisecond)
						}
						panic(http.ErrAbortHandler) // HTTP/2：服务端对这条流发 RST_STREAM(INTERNAL_ERROR)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, firstFrame(format)+textFrames(format))
				}))
				startHTTP2(t, srv)

				var got []string
				reply, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 3}), context.Background(), &got)
				if err != nil || hits.Load() != 3 || len(reply.Parts) == 0 {
					t.Fatalf("两次流重置之后第三次成功: err=%v hits=%d reply=%+v", err, hits.Load(), reply)
				}
				if h2.Load() != 3 {
					t.Fatalf("三次都走的 HTTP/2: %d", h2.Load())
				}
			})
		}
	}
}

// TestAnHTTP2StreamResetIsRetried 的反面：一直被重置的话重试用尽，报错带着已重试的次数（不会无限重试）。
func TestAnHTTP2ServerThatKeepsResettingGivesUpAfterTheRetries(t *testing.T) {
	fastRetry(t)
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		panic(http.ErrAbortHandler)
	}))
	startHTTP2(t, srv)
	_, err := stream(provider(t, "openai", srv.URL, Config{MaxRetries: 2}), context.Background(), nil)
	if err == nil || hits.Load() != 3 || !strings.Contains(err.Error(), "after 2 retries") {
		t.Fatalf("重试用尽: err=%v hits=%d", err, hits.Load())
	}
}

// OpenAI 余额不足用的是 429（和限流同一个状态码）：先看错误类型，不重试；限流（429 + rate_limit_exceeded）照常重试。
func TestAnExhaustedQuotaIsNotRetriedEvenThoughItIs429(t *testing.T) {
	fastRetry(t)
	var quota atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		quota.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`)
	}))
	defer srv.Close()
	if _, err := stream(provider(t, "openai", srv.URL, Config{MaxRetries: 3}), context.Background(), nil); err == nil || quota.Load() != 1 {
		t.Fatalf("429 insufficient_quota 不重试: err=%v hits=%d", err, quota.Load())
	}

	var limited atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"Rate limit reached","type":"requests","param":null,"code":"rate_limit_exceeded"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, firstFrame("openai")+textFrames("openai"))
	}))
	defer srv2.Close()
	if reply, err := stream(provider(t, "openai", srv2.URL, Config{MaxRetries: 3}), context.Background(), nil); err != nil || limited.Load() != 3 || len(reply.Parts) == 0 {
		t.Fatalf("429 限流照常重试到成功: err=%v hits=%d", err, limited.Load())
	}
}

// rawTLSPeer 是一个只会写原始字节的 "TLS 服务端"：收到连接先读一点客户端发来的（ClientHello），回一段固定的字节，关掉。连接数（hits）就是尝试的次数 ——
// 不靠计时判断重试与否。用的是真实的字节，不是伪造的错误值：客户端（crypto/tls）自己解析它们，得到的就是生产里会遇到的错误。
func rawTLSPeer(t *testing.T, reply []byte) (url string, hits *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	hits = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 4096)
				_, _ = c.Read(buf) // ClientHello
				_, _ = c.Write(reply)
			}()
		}
	}()
	return "https://" + ln.Addr().String(), hits
}

// tlsAlert 是一条致命告警的 TLS 记录：内容类型 21（alert），版本 3.3，长度 2，级别 2（fatal），告警号。
func tlsAlert(code byte) []byte { return []byte{21, 3, 3, 0, 2, 2, code} }

// 对端发来的 TLS 告警：握手与证书类的（握手失败，证书不被接受，要求客户端证书，没有共同的协议版本 ...）重试不会变，不重试；
// 记录层的（bad record MAC、record overflow、unexpected message、error decrypting message ...）与 internal error 可能是暂时的，照常重试。
// 所以不能凡是 "remote error: tls:" 都判为不重试。
func TestTLSAlertsFromThePeer(t *testing.T) {
	fastRetry(t)
	cases := []struct {
		name  string
		reply []byte
		retry bool
	}{
		{"bad record MAC", tlsAlert(20), true},
		{"decryption failed", tlsAlert(21), true},
		{"record overflow", tlsAlert(22), true},
		{"unexpected message", tlsAlert(10), true},
		{"error decoding message", tlsAlert(50), true},
		{"error decrypting message", tlsAlert(51), true},
		{"internal error", tlsAlert(80), true},
		{"handshake failure", tlsAlert(40), false},
		{"bad certificate", tlsAlert(42), false},
		{"unsupported certificate", tlsAlert(43), false},
		{"unknown certificate", tlsAlert(46), false},
		{"unknown certificate authority", tlsAlert(48), false},
		{"access denied", tlsAlert(49), false},
		{"protocol version not supported", tlsAlert(70), false},
		{"unrecognized name", tlsAlert(112), false},
		{"missing extension", tlsAlert(109), false},
		{"unsupported extension", tlsAlert(110), false},
		{"certificate unobtainable", tlsAlert(111), false},
		{"unknown PSK identity", tlsAlert(115), false},
		{"encrypted client hello required", tlsAlert(121), false},
		{"insufficient security level", tlsAlert(71), false},
		{"certificate required", tlsAlert(116), false},
		{"no application protocol", tlsAlert(120), false},
		// 对端不说 TLS：回的是别的东西（base URL 的协议写错）。回的是 HTTP（明文端口）：net/http 报 http.ErrSchemeMismatch；回的是别的字节：tls.RecordHeaderError。
		{"明文端口回了 HTTP", []byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"), false},
		{"回了不是 TLS 的字节", []byte("this is not tls at all, sorry...\r\n"), false},
	}
	for _, format := range formats {
		for _, c := range cases {
			t.Run(format+"/"+c.name, func(t *testing.T) {
				u, hits := rawTLSPeer(t, c.reply)
				_, err := stream(provider(t, format, u, Config{MaxRetries: 1}), context.Background(), nil)
				if err == nil {
					t.Fatal("应当报错")
				}
				want := int32(1)
				if c.retry {
					want = 2
				}
				if got := hits.Load(); got != want {
					t.Fatalf("连接 %d 次, want %d (retry=%v): %v", got, want, c.retry, err)
				}
			})
		}
	}
}

// 上游把工具调用切坏（invalid_response_error / malformed_tool_call）：这一轮本来就要重开，已流出的半截文本不算数，
// 所以即使已经交出内容也照常重试。
func TestAMalformedToolCallIsRetriedEvenAfterTextWasDelivered(t *testing.T) {
	fastRetry(t)
	anth := func(typ string) string {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"" + typ + "\",\"message\":\"x\"}}\n\n"
	}
	oai := func(typ string) string {
		return "data: {\"error\":{\"message\":\"x\",\"type\":\"" + typ + "\",\"code\":null}}\n\n"
	}
	cases := []struct {
		format string
		label  string
		frame  string
	}{
		{"anthropic", "invalid_response_error", anth("invalid_response_error")},
		{"anthropic", "malformed_tool_call", anth("malformed_tool_call")},
		{"openai", "invalid_response_error", oai("invalid_response_error")},
		{"openai", "malformed_tool_call", oai("malformed_tool_call")},
	}
	for _, c := range cases {
		t.Run(c.format+"/"+c.label, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Content-Type", "text/event-stream")
					frames := textFrames(c.format)
					_, _ = io.WriteString(w, firstFrame(c.format)+frames[:strings.Index(frames, "\n\n")+2]+c.frame)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, firstFrame(c.format)+textFrames(c.format))
			}))
			defer srv.Close()
			var got []string
			reply, err := stream(provider(t, c.format, srv.URL, Config{MaxRetries: 2}), context.Background(), &got)
			if err != nil || hits.Load() != 2 || len(got) == 0 || len(reply.Parts) == 0 {
				t.Fatalf("残缺的工具调用应当重试到成功: err=%v hits=%d got=%v reply=%+v", err, hits.Load(), got, reply)
			}
		})
	}
}

// 已经交出内容之后的普通暂时性错误仍然不重试（重试会重复正文）；只有本来就作废的一轮（verdict.Voided）例外：请求超时，响应残缺，或模型陷入重复输出。
// 输出超过上限的不算（它可能是一个很长的正常回复）。
func TestOnlyVoidedAttemptsOverrideTheEmittedRule(t *testing.T) {
	// Error() 要读 Request / Response，单测里补上最小的占位。
	apiErr := func(typ string) *anthropic.Error {
		e := &anthropic.Error{Request: httptest.NewRequest("POST", "http://x/v1/messages", nil),
			Response: &http.Response{StatusCode: 200, Header: http.Header{}}}
		if err := e.UnmarshalJSON([]byte(`{"error":{"type":"` + typ + `","message":"x"}}`)); err != nil {
			t.Fatal(err)
		}
		return e
	}
	aerr := apiErr("malformed_tool_call")
	if !classify(fmt.Errorf("anthropic stream: %w", aerr), nil).Voided {
		t.Error("malformed_tool_call 应算残缺")
	}
	oerr := &openai.Error{Type: "invalid_response_error"}
	if !classify(fmt.Errorf("openai stream: %w", oerr), nil).Voided {
		t.Error("invalid_response_error 应算残缺")
	}
	if !classify(errors.New("Partial response received, but the final tool call was malformed"), nil).Voided {
		t.Error("只有文字的残缺响应也要认")
	}
	if classify(apiErr("overloaded_error"), nil).Voided {
		t.Error("过载不是残缺")
	}
	if classify(errors.New("bad request"), nil).Voided {
		t.Error("普通错误不是残缺")
	}
}

// 请求被拒（4xx）时，错误文本里说 malformed 讲的是请求本身，不是上游响应残缺：照 4xx 归 invalid_request，不作废也不重试
// （归成 malformed 会让该模型被接替并冷却）；流内错误与没有响应的传输错误里的同样文本仍算残缺。
func TestAClientErrorMentioningMalformedIsNotAMalformedResponse(t *testing.T) {
	anthropicErr := func(status int, typ, msg string) *anthropic.Error {
		e := &anthropic.Error{StatusCode: status, Request: httptest.NewRequest("POST", "http://x/v1/messages", nil),
			Response: &http.Response{StatusCode: status, Header: http.Header{}}}
		if err := e.UnmarshalJSON([]byte(`{"error":{"type":"` + typ + `","message":"` + msg + `"}}`)); err != nil {
			t.Fatal(err)
		}
		return e
	}
	rejected := func(status int) *recorder { return &recorder{last: &exchange{status: status, header: http.Header{}}} }
	for _, c := range []struct {
		name      string
		err       error
		rec       *recorder
		cause     string
		voided    bool
		retryable bool
	}{
		{"openai 400", fmt.Errorf("openai stream: %w: %s", &openai.Error{StatusCode: 400, Type: "invalid_request_error"}, "request body is malformed"), nil, "invalid_request", false, false},
		{"anthropic 400", fmt.Errorf("anthropic stream: %w", anthropicErr(400, "invalid_request_error", "messages: malformed content")), nil, "invalid_request", false, false},
		{"anthropic 422", fmt.Errorf("anthropic stream: %w", anthropicErr(422, "invalid_request_error", "malformed")), nil, "invalid_request", false, false},
		{"没有 SDK 错误, 响应是 400", errors.New("the request was malformed"), rejected(400), "invalid_request", false, false},
		{"anthropic 流内错误 (状态 200)", fmt.Errorf("anthropic stream: %w", anthropicErr(200, "overloaded_error", "malformed frame")), rejected(200), "malformed", true, true},
		{"上游 502 的文本", errors.New("502 Bad Gateway: malformed upstream response"), rejected(502), "malformed", true, false},
		{"没有响应的传输错误", errors.New("Partial response received"), nil, "malformed", true, false},
	} {
		v := classify(c.err, c.rec)
		if v.Cause != c.cause || v.Voided != c.voided || v.Retry != c.retryable {
			t.Errorf("%s: %+v, want cause %q voided %v retry %v", c.name, v, c.cause, c.voided, c.retryable)
		}
	}
}

// 退避同 Claude Code：从 500ms 起每次翻倍，封顶 32 秒，随机少等至多四分之一。
func TestBackoffDoublesUpToACapWithJitter(t *testing.T) {
	for attempt := 0; attempt <= MaxRetriesCap; attempt++ {
		want := min(500*time.Millisecond<<attempt, 32*time.Second)
		for range 50 {
			if d := retryDelay(attempt); d > want || d < want*3/4 {
				t.Fatalf("第 %d 次失败后等 %v, 应在 [%v, %v]", attempt, d, want*3/4, want)
			}
		}
	}
}

// 服务端用 retry-after-ms / Retry-After 说了要等多久：等够再试；要等的超过一分钟就不重试。
func TestRetryAfterFromTheServerIsHonoured(t *testing.T) {
	fastRetry(t)
	for _, format := range formats {
		for _, c := range []struct {
			name, header, value string
			retry               bool
			atLeast             time.Duration
		}{
			{"retry-after-ms", "Retry-After-Ms", "300", true, 300 * time.Millisecond},
			{"Retry-After 秒数", "Retry-After", "1", true, time.Second},
			{"超过一分钟", "Retry-After", "120", false, 0},
		} {
			t.Run(format+"/"+c.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hits.Add(1) == 1 {
						w.Header().Set(c.header, c.value)
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusTooManyRequests)
						if format == "openai" {
							_, _ = io.WriteString(w, `{"error":{"message":"slow down","type":"rate_limit_exceeded"}}`)
						} else {
							_, _ = io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
						}
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, firstFrame(format)+textFrames(format))
				}))
				defer srv.Close()
				began := time.Now()
				_, err := stream(provider(t, format, srv.URL, Config{MaxRetries: 2}), context.Background(), nil)
				d := time.Since(began)
				if c.retry && (err != nil || hits.Load() != 2 || d < c.atLeast) {
					t.Fatalf("应当等够再试: err=%v hits=%d 用了 %v", err, hits.Load(), d)
				}
				if !c.retry && (err == nil || hits.Load() != 1 || !strings.Contains(err.Error(), "not retried")) {
					t.Fatalf("要等太久就不再重试: err=%v hits=%d", err, hits.Load())
				}
			})
		}
	}
}

// 归类写出的每个 Cause 字面量（Cause："x" 与 .Cause = "x"）都在 loop.FailureCauses 里：新增归因必须同步登记，库的约束才跟着放行。
func TestEveryClassifiedCauseIsListed(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	str := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(lit.Value)
		return v, err == nil
	}
	for _, e := range files {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if k, ok := n.Key.(*ast.Ident); ok && k.Name == "Cause" {
					if v, ok := str(n.Value); ok {
						seen[v] = true
					}
				}
			case *ast.AssignStmt:
				for i, l := range n.Lhs {
					if sel, ok := l.(*ast.SelectorExpr); ok && sel.Sel.Name == "Cause" && len(n.Lhs) == len(n.Rhs) {
						if v, ok := str(n.Rhs[i]); ok {
							seen[v] = true
						}
					}
				}
			}
			return true
		})
	}
	if len(seen) < 8 {
		t.Fatalf("没扫到归类的 Cause 字面量: %v", seen)
	}
	for cause := range seen {
		if !slices.Contains(loop.FailureCauses, cause) {
			t.Errorf("归类会产出 Cause %q, 但不在 loop.FailureCauses 里", cause)
		}
	}
}
