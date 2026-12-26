package llm

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/openai/openai-go/v3"
	openaisse "github.com/openai/openai-go/v3/packages/ssestream"
)

// verdict 表示模型调用失败的归类结果：是否可重试，本次流式尝试是否作废（允许已流出内容后重试）以及错误归因（见 loop.FailedRequest.Cause）。
type verdict struct {
	Retry  bool
	Voided bool // 请求超时或响应残缺导致本次流式输出作废，允许重跑
	Cause  string
}

// apiTypes 映射服务端错误类型/代码（Anthropic type、OpenAI type/code）到归类结果。
var apiTypes = map[string]verdict{
	"overloaded_error":    {Retry: true, Cause: "server"},
	"api_error":           {Retry: true, Cause: "server"},
	"server_error":        {Retry: true, Cause: "server"},
	"service_unavailable": {Retry: true, Cause: "server"},
	"engine_overloaded":   {Retry: true, Cause: "server"},
	"timeout_error":       {Retry: true, Cause: "timeout"},
	"rate_limit_error":    {Retry: true, Cause: "rate_limit"},
	"rate_limit_exceeded": {Retry: true, Cause: "rate_limit"},
	// 上游截断响应或返回畸形工具调用。
	"invalid_response_error": {Retry: true, Voided: true, Cause: "malformed"},
	"malformed_tool_call":    {Retry: true, Voided: true, Cause: "malformed"},
	// OpenAI insufficient_quota 返回 HTTP 429，属计费错误，不可重试。
	"insufficient_quota":         {Cause: "billing"},
	"billing_error":              {Cause: "billing"},
	"billing_hard_limit_reached": {Cause: "billing"},
	"billing_not_active":         {Cause: "billing"},
	"authentication_error":       {Cause: "auth"},
	"invalid_api_key":            {Cause: "auth"},
	"permission_error":           {Cause: "auth"},
	"invalid_request_error":      {Cause: "invalid_request"},
	// OpenAI 上下文超窗代码（其余供应商按错误文本识别，见 overflowTexts）。
	"context_length_exceeded": {Cause: "context_window"},
	"not_found_error":         {Cause: "invalid_request"},
	"request_too_large":       {Cause: "invalid_request"},
}

// overflowTexts 为各家供应商与中转站报告上下文超窗的错误文本（小写）；多数只给 invalid_request_error，没有专门的类型或代码。
// 不收可能指限流或模型输出上限的宽泛说法（如 "too many tokens"），那些错误压缩之后仍会失败。
var overflowTexts = []string{
	"prompt is too long",                           // Anthropic：输入超窗
	"exceed context limit",                         // Anthropic 早期模型：输入 + max_tokens 超窗
	"maximum context length",                       // OpenAI 兼容端点、OpenRouter、Mistral
	"exceeds the context window",                   // OpenAI
	"context_length_exceeded",                      // 中转站把 OpenAI 代码写进文本
	"exceeds the maximum number of tokens allowed", // Gemini
	"longer than the model's context length",       // Together AI
	"exceeds the available context size",           // llama.cpp
	"context window exceeds limit",                 // MiniMax
}

// classify 归类单次失败尝试，统一驱动重试决策与失败归因（rec 提供末次响应状态码与响应头，可为 nil）。
// 超时作废重试；服务端错误按类型优先于状态码判断并遵循 X-Should-Retry 头；
// 其余按传输层错误分类；余额不足的文本归为 billing，超窗的文本（overflowTexts）归为 context_window；残缺响应标记 Voided，
// 其错误文本只在没有 4xx 状态码时认（请求被拒的 4xx 文本里提到 malformed 说的是请求，不是上游响应残缺）。
func classify(err error, rec *recorder) verdict {
	if errors.Is(err, errIdle) || errors.Is(err, errRequestTimeout) {
		return verdict{Retry: true, Voided: true, Cause: "timeout"}
	}
	status, header := rec.response()
	code := status
	var v verdict
	if e, ok := apiErrorOf(err); ok {
		v = e.verdict(status)
		code = e.code(status)
		if e.status >= 400 {
			switch header.Get("X-Should-Retry") {
			case "true":
				v.Retry = true
			case "false":
				v.Retry = false
			}
		}
	} else {
		transport, retry := network(err)
		v.Retry = retry
		if sv, ok := statusVerdict(status); ok {
			v.Cause = sv.Cause
		} else if status == 0 || transport {
			v.Cause = "network"
		} else {
			v.Cause = "other"
		}
	}
	text := strings.ToLower(err.Error())
	// 中转站常以 401/403 报余额不足（如 {"code":"INSUFFICIENT_BALANCE"}），不带标准 billing 类型；按鉴权冷却要等一天。
	if strings.Contains(text, "insufficient") && (strings.Contains(text, "balance") || strings.Contains(text, "credit") || strings.Contains(text, "fund")) {
		v = verdict{Cause: "billing"}
	}
	if slices.ContainsFunc(overflowTexts, func(s string) bool { return strings.Contains(text, s) }) {
		v = verdict{Cause: "context_window"}
	}
	if (code < 400 || code >= 500) && (strings.Contains(text, "malformed") || strings.Contains(text, "partial response")) {
		v.Voided, v.Cause = true, "malformed"
	}
	return v
}

// apiError 封装服务端错误状态码（流内错误为 200 或 0）与按具体程度排序的类型/代码。
type apiError struct {
	status int
	types  []string
}

// verdict 按不可重试类型优先，已知类型次之，最终回退到 HTTP 状态码归类服务端错误。
func (e apiError) verdict(status int) verdict {
	var found *verdict
	for _, t := range e.types {
		if v, ok := apiTypes[t]; ok {
			if !v.Retry {
				return v
			}
			if found == nil {
				found = &v
			}
		}
	}
	if found != nil {
		return *found
	}
	if v, ok := statusVerdict(e.code(status)); ok {
		return v
	}
	return verdict{Cause: "other"}
}

// code 返回错误对应的 HTTP 状态码；流内错误（自身状态为 0 或 200）取末次响应的状态码 status。
func (e apiError) code(status int) int {
	if e.status == 0 || e.status == http.StatusOK {
		return status
	}
	return e.status
}

// statusVerdict 归类 HTTP 错误状态码（408、409、429 与 5xx 可重试，沿用官方 SDK）。
func statusVerdict(code int) (verdict, bool) {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return verdict{Cause: "auth"}, true
	case code == http.StatusPaymentRequired:
		return verdict{Cause: "billing"}, true
	case code == http.StatusRequestTimeout:
		return verdict{Retry: true, Cause: "timeout"}, true
	case code == http.StatusConflict:
		return verdict{Retry: true, Cause: "server"}, true
	case code == http.StatusTooManyRequests:
		return verdict{Retry: true, Cause: "rate_limit"}, true
	case code >= 500:
		return verdict{Retry: true, Cause: "server"}, true
	case code >= 400:
		return verdict{Cause: "invalid_request"}, true
	}
	return verdict{}, false
}

// apiErrorOf 提取两家 SDK 错误与 OpenAI SSE 流内错误事件。
func apiErrorOf(err error) (apiError, bool) {
	if a, ok := errors.AsType[*anthropic.Error](err); ok {
		return apiError{status: a.StatusCode, types: []string{string(a.Type())}}, true
	}
	if o, ok := errors.AsType[*openai.Error](err); ok {
		return apiError{status: o.StatusCode, types: []string{o.Code, o.Type}}, true
	}
	if se, ok := errors.AsType[*openaisse.StreamError](err); ok {
		var body struct {
			Error struct {
				Type string `json:"type"`
				Code any    `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(se.Event.Data, &body) != nil {
			return apiError{}, true
		}
		code, _ := body.Error.Code.(string)
		return apiError{types: []string{code, body.Error.Type}}, true
	}
	return apiError{}, false
}

// handshakeAlerts 为不可重试的 TLS 握手与证书告警前缀（来自 crypto/tls）。
var handshakeAlerts = []string{
	"handshake failure", "bad certificate", "unsupported certificate", "revoked certificate", "expired certificate", "unknown certificate",
	"unknown certificate authority", "access denied", "protocol version not supported", "insufficient security level", "certificate required",
	"no application protocol", "illegal parameter", "unrecognized name", "missing extension", "unsupported extension", "certificate unobtainable",
	"unknown PSK identity", "encrypted client hello required",
}

// network 归类非服务端错误：transport 标记传输层错误，retry 标记可重试。
// 传输层错误默认可重试，排除证书校验失败，DNS 未找到，URL/协议配置错误及 TLS 握手告警。
func network(err error) (transport, retry bool) {
	var (
		op          *net.OpError
		ue          *url.Error
		unknownAuth x509.UnknownAuthorityError
		invalid     x509.CertificateInvalidError
		hostname    x509.HostnameError
		verify      *tls.CertificateVerificationError
		recordHdr   tls.RecordHeaderError // 对端非 TLS 服务（通常为 base URL 协议错误）
		addr        *net.AddrError
		invalidAddr net.InvalidAddrError
		unknownNet  net.UnknownNetworkError
		parse       *net.ParseError
		invalidHost url.InvalidHostError
		escape      url.EscapeError
	)
	text := err.Error()
	// net/http 未导出 HTTP/2 流重置，GOAWAY 与连接错误类型，按错误文本识别。
	http2 := strings.Contains(text, "http2: ") || strings.Contains(text, "stream error: stream ID") || strings.Contains(text, "connection error: ")
	dns, isDNS := errors.AsType[*net.DNSError](err)
	transport = isDNS || errors.As(err, &op) || errors.As(err, &ue) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrDeadlineExceeded) || http2
	if errors.As(err, &unknownAuth) || errors.As(err, &invalid) || errors.As(err, &hostname) || errors.As(err, &verify) ||
		(errors.As(err, &recordHdr) && recordHdr.Conn != nil) || errors.Is(err, http.ErrSchemeMismatch) || // 协议不匹配或非 TLS 端口（Conn 非空表示握手前收到非 TLS 记录）
		errors.As(err, &addr) || errors.As(err, &invalidAddr) || errors.As(err, &unknownNet) || errors.As(err, &parse) ||
		errors.As(err, &invalidHost) || errors.As(err, &escape) {
		return transport, false
	}
	if isDNS {
		return true, !dns.IsNotFound && (dns.IsTimeout || dns.IsTemporary)
	}
	// crypto/tls 未导出 tls.alert，按前缀仅排除握手与证书类永久告警。
	if i := strings.Index(text, "remote error: tls: "); i >= 0 {
		rest := text[i+len("remote error: tls: "):]
		for _, permanent := range handshakeAlerts {
			if strings.HasPrefix(rest, permanent) {
				return transport, false
			}
		}
	}
	for _, permanent := range []string{"unsupported protocol scheme", "no Host in request URL", "invalid header field", "net/http: invalid method", "stopped after 10 redirects"} {
		if strings.Contains(text, permanent) {
			return transport, false // http.Client 未导出类型的永久配置错误
		}
	}
	if transport {
		return true, true
	}
	// 其余 net.Error 仅对明确超时重试。
	for e := err; e != nil; e = errors.Unwrap(e) {
		if ne, ok := e.(net.Error); ok && ne.Timeout() {
			return true, true
		}
	}
	return false, false
}
