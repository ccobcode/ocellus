package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 失败现场捕获: guarded 将 recorder 写入 ctx, captureTransport 记录各次尝试往来,
// 仅在最终失败时读取请求体并拼装 loop.FailedRequest.

const (
	keepMessages    = 2        // 请求体保留的末尾消息数
	maxResponseTail = 64 << 10 // 响应体保留的末尾字节数
)

type recorderKey struct{}

// recorder 保存单次模型调用 (含重试) 最近一次尝试的 HTTP 往来.
type recorder struct {
	mu   sync.Mutex
	last *exchange
}

type exchange struct {
	url       *url.URL
	reqHeader http.Header
	getBody   func() (io.ReadCloser, error)
	body      []byte // 无 GetBody 时发送前缓存的请求体
	status    int
	header    http.Header
	tail      []byte
	size      int64
}

func withRecorder(ctx context.Context, r *recorder) context.Context {
	return context.WithValue(ctx, recorderKey{}, r)
}

// reset 在每次尝试前清空上次往来, 避免未发出请求的失败误用上一次现场.
func (r *recorder) reset() {
	r.mu.Lock()
	r.last = nil
	r.mu.Unlock()
}

// response 返回最近一次尝试的状态码与响应头 (r 为 nil 或未收到响应时返回零值).
func (r *recorder) response() (int, http.Header) {
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		return 0, nil
	}
	return r.last.status, r.last.header
}

// fill 将最近一次尝试的去敏往来写入 fr.
func (r *recorder) fill(fr *loop.FailedRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.last
	if x == nil {
		return
	}
	fr.URL = cleanURL(x.url)
	fr.Status = x.status
	fr.RequestHeaders = headerMap(x.reqHeader, credentialName)
	body := x.body
	if body == nil && x.getBody != nil {
		if rc, err := x.getBody(); err == nil {
			body, _ = io.ReadAll(rc)
			_ = rc.Close()
		}
	}
	fr.RequestBody, fr.MessagesOmitted = keepLastMessages(body)
	fr.RequestBody = stripMedia(fr.RequestBody)
	if x.header != nil {
		fr.ResponseHeaders = headerMap(x.header, func(name string) bool { return strings.EqualFold(name, "Set-Cookie") })
		fr.RequestID = x.header.Get("Request-Id")
		if fr.RequestID == "" {
			fr.RequestID = x.header.Get("X-Request-Id")
		}
	}
	fr.ResponseBody = bytes.Clone(x.tail[max(0, len(x.tail)-maxResponseTail):])
	fr.ResponseSize = x.size
}

// captureTransport 在 ctx 含 recorder 时记录 HTTP 往来, 否则直接转发.
type captureTransport struct {
	base http.RoundTripper
}

func (t captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec, _ := req.Context().Value(recorderKey{}).(*recorder)
	if rec == nil {
		return t.base.RoundTrip(req)
	}
	x := &exchange{url: req.URL, reqHeader: req.Header.Clone(), getBody: req.GetBody}
	if req.GetBody == nil && req.Body != nil && req.Body != http.NoBody {
		body, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		x.body = body
		req = req.WithContext(req.Context()) // 浅拷贝请求, 避免修改调用方实例
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	rec.mu.Lock()
	rec.last = x
	rec.mu.Unlock()
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	rec.mu.Lock()
	x.status, x.header = resp.StatusCode, resp.Header.Clone()
	rec.mu.Unlock()
	resp.Body = &tailBody{rc: resp.Body, rec: rec, x: x}
	return resp, nil
}

// tailBody 在流式读取响应时滚动保留末尾字节.
type tailBody struct {
	rc  io.ReadCloser
	rec *recorder
	x   *exchange
}

func (b *tailBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.rec.mu.Lock()
		b.x.size += int64(n)
		b.x.tail = append(b.x.tail, p[:n]...)
		if len(b.x.tail) > 2*maxResponseTail {
			b.x.tail = append([]byte(nil), b.x.tail[len(b.x.tail)-maxResponseTail:]...)
		}
		b.rec.mu.Unlock()
	}
	return n, err
}

func (b *tailBody) Close() error { return b.rc.Close() }

// keepLastMessages 截断请求体 messages 至末尾 keepMessages 条 (OpenAI 首条为 tool 时向前补齐对应 assistant 消息), 解析失败时原样返回.
func keepLastMessages(body []byte) ([]byte, int) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return body, 0
	}
	var msgs []json.RawMessage
	if json.Unmarshal(top["messages"], &msgs) != nil || len(msgs) <= keepMessages {
		return body, 0
	}
	start := len(msgs) - keepMessages
	for start > 0 && messageRole(msgs[start]) == "tool" {
		start--
	}
	if start == 0 {
		return body, 0
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	top["messages"] = mustRaw(msgs[start:])
	if enc.Encode(top) != nil {
		return body, 0
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), start
}

// inlineMedia 匹配 Anthropic base64 data 与 OpenAI data URL 中的内嵌媒体.
var inlineMedia = regexp.MustCompile(`("data"\s*:\s*"|"(?:url|file_data)"\s*:\s*"data:[^;"]+;base64,)[A-Za-z0-9+/=]{256,}`)

// stripMedia 将内嵌媒体 base64 替换为占位符.
func stripMedia(body []byte) []byte {
	return inlineMedia.ReplaceAll(body, []byte(`${1}(omitted)`))
}

func mustRaw(v []json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func messageRole(m json.RawMessage) string {
	var v struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(m, &v)
	return v.Role
}

// credentialName 报告请求头或查询参数名是否属于凭据字段.
func credentialName(name string) bool {
	n := strings.ToLower(name)
	if n == "cookie" || strings.Contains(n, "auth") {
		return true
	}
	for _, w := range []string{"key", "token", "secret", "signature", "password"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

func headerMap(h http.Header, drop func(string) bool) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		if !drop(k) {
			out[k] = strings.Join(v, ", ")
		}
	}
	return out
}

// cleanURL 移除 URL 用户信息并将凭据类查询参数值替换为 REDACTED.
func cleanURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	c := *u
	c.User = nil
	if c.RawQuery != "" {
		q := c.Query()
		for k := range q {
			if credentialName(k) {
				q.Set(k, "REDACTED")
			}
		}
		c.RawQuery = q.Encode()
	}
	return c.String()
}

func attemptOf(began time.Time, status int, err error) loop.Attempt {
	return loop.Attempt{At: began, Ms: time.Since(began).Milliseconds(), Status: status, Error: err.Error()}
}
