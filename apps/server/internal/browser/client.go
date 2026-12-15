package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errSessionNotLoaded = errors.New("browser session not loaded in container")

const baseURL = "http://browser"

// Client 经 docker exec 拨号与组织浏览器容器通信; stream 客户端无总超时限制, 随调用方 ctx 结束.
type Client struct {
	token     string
	transport *http.Transport
	http      *http.Client
	stream    *http.Client
}

// newClient 构造容器 HTTP 客户端; 空闲连接保留 50 秒 (短于服务端 keep-alive) 以减少 docker exec 次数.
func newClient(dial func(context.Context) (net.Conn, error), token string) *Client {
	tr := &http.Transport{
		DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     50 * time.Second,
		DisableCompression:  true,
	}
	return &Client{
		token:     token,
		transport: tr,
		http:      &http.Client{Transport: tr, Timeout: 135 * time.Second},
		stream:    &http.Client{Transport: tr},
	}
}

func (c *Client) closeIdle() {
	if c != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *Client) waitReady(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		_, err := c.ListSessions(ctx)
		if err == nil || errors.Is(err, ErrTokenRejected) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

type apiErrorBody struct {
	Error                 string          `json:"error"`
	Code                  string          `json:"code"`
	UpdatedContextOptions *ContextOptions `json:"updated_context_options"`
}

// contextChangedError 包装失败的 eval: 脚本失败前 recreate() 已切换的上下文选项仍须落库, 休眠后按它复原.
type contextChangedError struct {
	options ContextOptions
	err     error
}

func (e *contextChangedError) Error() string { return e.err.Error() }
func (e *contextChangedError) Unwrap() error { return e.err }

func (c *Client) doJSON(ctx context.Context, method, path string, in any, out any) error {
	var bodyReader io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode browser request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build browser request: %w", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("read browser response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return responseErr(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode browser response: %w", err)
		}
	}
	return nil
}

func responseErr(status int, raw []byte) error {
	var eb apiErrorBody
	_ = json.Unmarshal(raw, &eb)
	err := statusErr(status, eb, raw)
	if eb.UpdatedContextOptions != nil {
		return &contextChangedError{options: *eb.UpdatedContextOptions, err: err}
	}
	return err
}

func statusErr(status int, eb apiErrorBody, raw []byte) error {
	msg := strings.TrimSpace(eb.Error)
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	switch {
	case status == http.StatusNotFound && eb.Code == "session_not_loaded":
		return errSessionNotLoaded
	case status == http.StatusUnauthorized:
		return fmt.Errorf("%w: the token is not this container's", ErrTokenRejected)
	case eb.Code == "target_blocked":
		return fmt.Errorf("%w: %s", ErrTargetBlocked, msg)
	case eb.Code == "busy":
		return fmt.Errorf("%w: %s", ErrBusy, msg)
	case status == http.StatusBadRequest:
		return invalidf("%s", msg)
	}
	return fmt.Errorf("browser service HTTP %d: %s", status, msg)
}

type listSessionsResp struct {
	SessionIDs []string `json:"session_ids"`
}

func (c *Client) ListSessions(ctx context.Context) ([]string, error) {
	var out listSessionsResp
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out.SessionIDs, nil
}

type ensureSessionReq struct {
	SessionID      string          `json:"session_id"`
	Origin         string          `json:"origin"`
	Bridge         string          `json:"bridge,omitempty"`
	ContextOptions *ContextOptions `json:"context_options,omitempty"`
	TTLSec         int             `json:"ttl_sec"`
	StorageState   json.RawMessage `json:"storage_state,omitempty"`
}

type ensureSessionResp struct {
	SessionID   string   `json:"session_id"`
	ActiveTabID string   `json:"active_tab_id"`
	CurrentURL  string   `json:"current_url"`
	CookieNames []string `json:"cookie_names"`
}

func (c *Client) EnsureSession(ctx context.Context, req ensureSessionReq) (ensureSessionResp, error) {
	var out ensureSessionResp
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions", req, &out); err != nil {
		return ensureSessionResp{}, err
	}
	return out, nil
}

type closeSessionResp struct {
	Closed       bool            `json:"closed"`
	StorageState json.RawMessage `json:"storage_state"`
}

func (c *Client) CloseSession(ctx context.Context, sessionID string, returnState bool) (closeSessionResp, error) {
	q := ""
	if returnState {
		q = "?return_state=true"
	}
	var out closeSessionResp
	if err := c.doJSON(ctx, http.MethodDelete, "/v1/sessions/"+url.PathEscape(sessionID)+q, nil, &out); err != nil {
		return closeSessionResp{}, err
	}
	return out, nil
}

func (c *Client) Eval(ctx context.Context, sessionID string, in EvalInput) (EvalResult, error) {
	var out EvalResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(sessionID)+"/eval", in, &out); err != nil {
		return EvalResult{}, err
	}
	return out, nil
}

type stateResp struct {
	SessionID    string          `json:"session_id"`
	ActiveTabID  string          `json:"active_tab_id"`
	CurrentURL   string          `json:"current_url"`
	CookieNames  []string        `json:"cookie_names"`
	StorageState json.RawMessage `json:"storage_state"`
}

func (c *Client) GetState(ctx context.Context, sessionID string) (stateResp, error) {
	var out stateResp
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(sessionID)+"/state", map[string]any{}, &out); err != nil {
		return stateResp{}, err
	}
	return out, nil
}

func (c *Client) Screen(ctx context.Context, sessionID string, quality int, tabID string) (ScreenFrame, error) {
	q := url.Values{}
	if quality > 0 {
		q.Set("quality", fmt.Sprintf("%d", quality))
	}
	if tabID != "" {
		q.Set("tab_id", tabID)
	}
	endpoint := "/v1/sessions/" + url.PathEscape(sessionID) + "/screen"
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	var out ScreenFrame
	if err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &out); err != nil {
		return ScreenFrame{}, err
	}
	return out, nil
}

// Screencast 打开容器的 SSE 实时画面流; 调用方须负责关闭返回流.
func (c *Client) Screencast(ctx context.Context, sessionID string, quality int) (io.ReadCloser, error) {
	endpoint := fmt.Sprintf("%s/v1/sessions/%s/screencast?quality=%d", baseURL, url.PathEscape(sessionID), quality)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build browser request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.stream.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return nil, responseErr(resp.StatusCode, raw)
	}
	return resp.Body, nil
}

func (c *Client) Input(ctx context.Context, sessionID string, in TakeoverInput) (ScreenFrame, error) {
	var out ScreenFrame
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(sessionID)+"/input", in, &out); err != nil {
		return ScreenFrame{}, err
	}
	return out, nil
}
