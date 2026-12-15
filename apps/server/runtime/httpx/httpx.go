// Package httpx 提供统一的 HTTP JSON 信封响应, 请求参数解析与 SSE 输出.
package httpx

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Envelope 是统一 JSON 响应体: code 等于 HTTP 状态码, 成功时 message 为 "success",
// 报错时 key 与 args 供控制台按 errors.<key> 本地化 (见 @docs/internals/i18n.md).
type Envelope struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Key     string         `json:"key,omitempty"`
	Args    map[string]any `json:"args,omitempty"`
	Data    any            `json:"data,omitempty"`
}

func write(w http.ResponseWriter, env Envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(env.Code)
	_ = json.NewEncoder(w).Encode(env)
}

func OK(w http.ResponseWriter, data any) { Status(w, http.StatusOK, data) }

func Created(w http.ResponseWriter, data any) { Status(w, http.StatusCreated, data) }

func Status(w http.ResponseWriter, status int, data any) {
	write(w, Envelope{Code: status, Message: "success", Data: data})
}

// Fail 写出错误响应; key 为控制台词表键, message 为英文原文, args 可为 nil.
func Fail(w http.ResponseWriter, status int, key, message string, args map[string]any) {
	write(w, Envelope{Code: status, Message: message, Key: key, Args: args})
}

// Internal 写出 500 内部错误 (固定 key internal), 仅记录非 context.Canceled 的错误原文到日志.
func Internal(w http.ResponseWriter, err error) {
	if !errors.Is(err, context.Canceled) {
		slog.Error("request failed", "err", err)
	}
	Fail(w, http.StatusInternalServerError, "internal", "internal error", nil)
}

// Page 是分页响应体, Total 为不受 limit/offset 影响的总数.
type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// Error 定义单条错误映射 (按 errors.Is 匹配). Detail 为真时, 提取 "<Err>: <说明>" 后的内容作为 args["error"].
type Error struct {
	Err    error
	Status int
	Key    string
	Detail bool
}

type Errors []Error

type keyedError interface {
	ErrorKey() (string, map[string]any)
}

type statusError interface {
	HTTPStatus() int
}

// Fail 优先取错误自带的 HTTPStatus 与 ErrorKey, 其次匹配表内首行写出响应; 未命中时按 Internal 处理.
func (t Errors) Fail(w http.ResponseWriter, err error) {
	status, key := 0, ""
	var args map[string]any
	var se statusError
	if errors.As(err, &se) {
		status = se.HTTPStatus()
	}
	for _, row := range t {
		if errors.Is(err, row.Err) {
			status = cmp.Or(status, row.Status)
			key = row.Key
			if _, detail, found := strings.Cut(err.Error(), row.Err.Error()+": "); row.Detail && found {
				args = map[string]any{"error": detail}
			}
			break
		}
	}
	if status == 0 {
		Internal(w, err)
		return
	}
	var ke keyedError
	if errors.As(err, &ke) {
		if k, a := ke.ErrorKey(); k != "" {
			key, args = k, a
		}
	}
	Fail(w, status, key, err.Error(), args)
}

// Params 解析查询参数并记录首个非法项, 由 Fail 统一写出 400.
type Params struct {
	v          url.Values
	bad, value string
}

func Query(r *http.Request) *Params { return &Params{v: r.URL.Query()} }

func (p *Params) Get(name string) string { return p.v.Get(name) }

func (p *Params) Has(name string) bool { return p.v.Has(name) }

// Invalid 记录首个非法参数名与原值, 供自定义校验使用.
func (p *Params) Invalid(name string) {
	if p.bad == "" {
		p.bad, p.value = name, p.v.Get(name)
	}
}

// Int 解析非负整数参数, 缺失时返回 def.
func (p *Params) Int(name string, def int) int {
	s := p.v.Get(name)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		p.Invalid(name)
		return def
	}
	return n
}

// ID 解析正整数参数, 缺失时返回 0.
func (p *Params) ID(name string) int64 {
	s := p.v.Get(name)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		p.Invalid(name)
		return 0
	}
	return n
}

// IDs 解析逗号分隔的正整数列表, 缺失时返回 nil.
func (p *Params) IDs(name string) []int64 {
	s := p.v.Get(name)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]int64, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || n <= 0 {
			p.Invalid(name)
			return nil
		}
		out = append(out, n)
	}
	return out
}

// Bool 解析 true/false 参数, 缺失时返回 false.
func (p *Params) Bool(name string) bool {
	switch p.v.Get(name) {
	case "", "false":
		return false
	case "true":
		return true
	}
	p.Invalid(name)
	return false
}

// OptBool 解析可选的 true/false 参数, 缺失时返回 nil.
func (p *Params) OptBool(name string) *bool {
	if p.v.Get(name) == "" {
		return nil
	}
	v := p.Bool(name)
	return &v
}

// Page 解析 limit/offset 分页参数; limit 缺省或为 0 时取 def, 上限 max.
func (p *Params) Page(def, max int) (limit, offset int) {
	limit, offset = p.Int("limit", 0), p.Int("offset", 0)
	if limit > max {
		p.Invalid("limit")
	}
	if limit == 0 || limit > max {
		limit = def
	}
	return limit, offset
}

// Fail 在存在非法参数时写出 400 并返回 true.
func (p *Params) Fail(w http.ResponseWriter) bool {
	if p.bad == "" {
		return false
	}
	Fail(w, http.StatusBadRequest, "request.badParam", fmt.Sprintf("invalid %s: %q", p.bad, p.value), map[string]any{"name": p.bad, "value": p.value})
	return true
}

// PathID 解析路径中的正整数参数, 非法时写出 400.
func PathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	s := r.PathValue(name)
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		Fail(w, http.StatusBadRequest, "request.badPath", fmt.Sprintf("invalid %s in the path: %q", name, s), map[string]any{"name": name, "value": s})
		return 0, false
	}
	return id, true
}

func Required(w http.ResponseWriter, name string) {
	Fail(w, http.StatusBadRequest, "request.required", name+" is required", map[string]any{"name": name})
}

// Decode 解析 JSON 请求体 (上限 1 MB), 失败时自动写出 400 或 413.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool { return DecodeLimit(w, r, v, 1<<20) }

// DecodeLimit 同 Decode, 使用自定义字节上限.
func DecodeLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	return decode(w, r, v, limit, false)
}

// DecodeStrict 解析 JSON 请求体 (上限 4 MB), 拒绝未知字段与尾随数据.
func DecodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	return decode(w, r, v, 4<<20, true)
}

func decode(w http.ResponseWriter, r *http.Request, v any, limit int64, strict bool) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err == nil && !strict {
		err = json.Unmarshal(body, v)
	}
	if err == nil && strict {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err = dec.Decode(v); err == nil && dec.More() {
			err = errors.New("unexpected data after the JSON value")
		}
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		Fail(w, http.StatusRequestEntityTooLarge, "request.tooLarge", fmt.Sprintf("the request body is over %d bytes", tooBig.Limit), map[string]any{"limit": tooBig.Limit})
		return false
	case err != nil:
		Fail(w, http.StatusBadRequest, "request.badBody", "the request body is not valid JSON: "+err.Error(), nil)
		return false
	}
	return true
}

// SSE 持续写出事件流并每 20 秒发送保活注释, 直至连接断开, frames 关闭或 done 关闭.
func SSE[T any](w http.ResponseWriter, r *http.Request, frames <-chan T, done <-chan struct{}, write func(io.Writer, T)) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case f, open := <-frames:
			if !open {
				return
			}
			write(w, f)
			if rc.Flush() != nil {
				return
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-r.Context().Done():
			return
		case <-done:
			return
		}
	}
}
