package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// 单次模型调用的期限与重试默认及硬上限.
const (
	DefaultRequestTimeout = 15 * time.Minute
	MaxRequestTimeout     = time.Hour
	DefaultIdleTimeout    = 2 * time.Minute
	MaxIdleTimeout        = 15 * time.Minute
	DefaultMaxRetries     = 10
	MaxRetriesCap         = 15
)

// 服务端 Retry-After 超过此上限时直接失败.
const maxRetryAfter = time.Minute

// Config 控制单次模型调用的超时与重试; 零值取默认值, 超出硬上限按上限截断.
type Config struct {
	RequestTimeout time.Duration // 单次调用总期限 (含整个流式响应)
	IdleTimeout    time.Duration // 流式读取空闲超时 (含心跳等所有响应字节)
	// MaxRetries 为重试次数上限 (0 取默认, 负数禁用重试). 仅在未流出正文或本次尝试作废 (verdict.Voided) 时重试.
	MaxRetries int
}

func (c Config) normalized() Config {
	c.RequestTimeout = clamp(c.RequestTimeout, DefaultRequestTimeout, MaxRequestTimeout)
	c.IdleTimeout = clamp(c.IdleTimeout, DefaultIdleTimeout, MaxIdleTimeout)
	switch {
	case c.MaxRetries == 0:
		c.MaxRetries = DefaultMaxRetries
	case c.MaxRetries < 0:
		c.MaxRetries = 0
	case c.MaxRetries > MaxRetriesCap:
		c.MaxRetries = MaxRetriesCap
	}
	return c
}

func clamp[T time.Duration | int](v, def, max T) T {
	switch {
	case v <= 0:
		return def
	case v > max:
		return max
	}
	return v
}

// 请求总超时与空闲超时均归类为可重试且作废本次尝试.
var (
	errIdle           = errors.New("the model request went idle")
	errRequestTimeout = errors.New("the model request timed out")
)

// retryPolicy 为指数退避策略 (500ms 起翻倍至 32s, 沿用 Claude Code).
var retryPolicy = backoff.Policy{Initial: 500 * time.Millisecond, Max: 32 * time.Second}

// guarded 为适配器包装总期限, 有限次重试与失败现场捕获 (空闲超时由 idleTransport 负责); 调用方取消时原样返回错误.
type guarded struct {
	inner  adapter
	cfg    Config
	format string
}

func (g *guarded) Stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error) {
	var lastErr error
	var attempts []loop.Attempt
	rec := &recorder{}
	ctx = withRecorder(ctx, rec)
	for attempt := 0; ; attempt++ {
		emitted := false
		rec.reset()
		began := time.Now()
		cctx, cancel := context.WithTimeoutCause(ctx, g.cfg.RequestTimeout, errRequestTimeout)
		reply, err := g.inner.stream(cctx, req, func(ev loop.Event) error {
			// tool_input 仅作进度展示, 重复发送不产生重复正文, 不计入 emitted.
			if ev.Kind != "tool_input" {
				emitted = true
			}
			return onEvent(ev)
		})
		cause := context.Cause(cctx)
		cancel()
		if err == nil {
			return reply, nil
		}
		if ctx.Err() != nil { // 调用方 ctx 已取消, 直接返回
			return loop.Reply{}, err
		}
		if errors.Is(cause, errRequestTimeout) {
			err = fmt.Errorf("%w: the call was still running after %s: %v", errRequestTimeout, g.cfg.RequestTimeout, err)
		}
		if errors.Is(err, errIdle) {
			err = fmt.Errorf("%w: no new data for %s", errIdle, g.cfg.IdleTimeout)
		}
		lastErr = err
		status, _ := rec.response()
		attempts = append(attempts, attemptOf(began, status, err))
		v := classify(err, rec)
		// 已输出内容且非作废尝试时停止重试, 避免订阅方收到重复正文.
		if (emitted && !v.Voided) || attempt >= g.cfg.MaxRetries || !v.Retry {
			if attempt > 0 {
				err = fmt.Errorf("%w (after %d retries)", err, attempt)
			}
			return loop.Reply{}, g.failed(req, rec, attempts, err, v)
		}
		delay := retryDelay(attempt)
		if after, ok := rec.retryAfter(); ok {
			if after > maxRetryAfter {
				err = fmt.Errorf("%w (the server asks to retry after %s; not retried)", err, after.Round(time.Second))
				return loop.Reply{}, g.failed(req, rec, attempts, err, v)
			}
			delay = max(delay, after)
		}
		// 通知调用方退避状态 (不触发 emitted).
		_ = onEvent(loop.Event{Kind: "retry", Retry: &loop.Retry{Attempt: attempt + 1, Max: g.cfg.MaxRetries, At: time.Now().Add(delay), Error: err.Error()}})
		wait := time.NewTimer(delay)
		select {
		case <-wait.C:
		case <-ctx.Done():
			wait.Stop()
			return loop.Reply{}, lastErr
		}
	}
}

// retryDelay 计算第 attempt 次失败 (从 0 计) 的退避时长, 附带至多 25% 向下随机抖动.
func retryDelay(attempt int) time.Duration {
	return time.Duration(float64(retryPolicy.Delay(attempt)) * (1 - rand.Float64()/4))
}

// retryAfter 解析末次响应的 Retry-After-Ms 或 Retry-After 头 (秒数或 HTTP 日期).
func (r *recorder) retryAfter() (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil || r.last.header == nil {
		return 0, false
	}
	h := r.last.header
	var d time.Duration
	if ms, err := strconv.ParseFloat(h.Get("Retry-After-Ms"), 64); err == nil {
		d = time.Duration(ms * float64(time.Millisecond))
	} else if v := h.Get("Retry-After"); v != "" {
		if sec, err := strconv.ParseFloat(v, 64); err == nil {
			d = time.Duration(sec * float64(time.Second))
		} else if at, err := http.ParseTime(v); err == nil {
			d = time.Until(at)
		}
	}
	return d, d > 0
}

func (g *guarded) failed(req loop.Request, rec *recorder, attempts []loop.Attempt, err error, v verdict) error {
	fr := &loop.FailedRequest{Err: err, Format: g.format, Provider: req.Profile.Provider, Model: req.Profile.Model, Attempts: attempts, Cause: v.Cause}
	rec.fill(fr)
	return fr
}

// idleTransport 在传输层监控响应字节活跃度 (涵盖不经过 onEvent 的心跳帧), 超时以 errIdle 取消请求.
type idleTransport struct {
	base http.RoundTripper
	idle time.Duration
}

func (t idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	timer := time.AfterFunc(t.idle, func() { cancel(errIdle) })
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		timer.Stop()
		if errors.Is(context.Cause(ctx), errIdle) {
			err = errIdle
		}
		cancel(nil)
		return nil, err
	}
	resp.Body = &idleBody{rc: resp.Body, ctx: ctx, cancel: cancel, timer: timer, idle: t.idle}
	return resp, nil
}

type idleBody struct {
	rc     io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	idle   time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.timer.Reset(b.idle)
	}
	if err != nil {
		b.timer.Stop()
		if errors.Is(context.Cause(b.ctx), errIdle) {
			return n, errIdle
		}
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel(nil)
	return err
}

// httpClient 组装带失败现场捕获与空闲超时监控的 HTTP 客户端.
func httpClient(cfg Config) *http.Client {
	return &http.Client{Transport: captureTransport{base: idleTransport{base: http.DefaultTransport, idle: cfg.IdleTimeout}}}
}
