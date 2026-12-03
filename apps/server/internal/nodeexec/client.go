package nodeexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
)

const (
	requestTimeout = 30 * time.Second
	maxResponse    = 8 << 20
)

type APIError struct {
	Status  int
	Key     string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("the gateway answered %d: %s", e.Status, e.Message)
}

func statusOf(err error) int {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.Status
	}
	return 0
}

func fatal(err error) bool {
	switch statusOf(err) {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusUpgradeRequired:
		return true
	}
	return false
}

// client 调用中心节点接口, 并通过 offer 追踪响应头中的最新节点版本 (nodeapi.ReleaseHeader).
type client struct {
	base    string
	token   string
	version string
	http    *http.Client
	offer   atomic.Pointer[string]
}

func (c *client) offered() string {
	if v := c.offer.Load(); v != nil {
		return *v
	}
	return ""
}

func (c *client) note(resp *http.Response) {
	v := strings.TrimSpace(resp.Header.Get(nodeapi.ReleaseHeader))
	c.offer.Store(&v)
}

func (c *client) setHeaders(h http.Header) {
	h.Set("Authorization", "Bearer "+c.token)
	h.Set("User-Agent", "ocellus-node/"+c.version)
	h.Set(nodeapi.ProtocolHeader, strconv.Itoa(nodeapi.Protocol))
	h.Set(nodeapi.VersionHeader, c.version)
}

func apiError(resp *http.Response) *APIError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	var env struct {
		Message string `json:"message"`
		Key     string `json:"key"`
	}
	if json.Unmarshal(raw, &env) != nil {
		env.Message = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
	}
	return &APIError{Status: resp.StatusCode, Key: env.Key, Message: env.Message}
}

func newClient(gateway, token, version string) *client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 16
	return &client{base: strings.TrimRight(gateway, "/"), token: token, version: version, http: &http.Client{Transport: tr}}
}

func (c *client) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.setHeaders(req.Header)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	c.note(resp)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return err
	}
	var env struct {
		Message string          `json:"message"`
		Key     string          `json:"key"`
		Data    json.RawMessage `json:"data"`
	}
	if jerr := json.Unmarshal(raw, &env); jerr != nil {
		// 非 Ocellus JSON 信封 (如反代错误页) 截取正文片段.
		env.Message = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
		if resp.StatusCode/100 == 2 {
			return fmt.Errorf("the gateway answered %d with a body that is not JSON: %q", resp.StatusCode, env.Message)
		}
	}
	if resp.StatusCode/100 != 2 {
		return &APIError{Status: resp.StatusCode, Key: env.Key, Message: env.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

func (c *client) call(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return c.post(ctx, path, in, out)
}

func (c *client) claim(ctx context.Context, in nodeapi.ClaimRequest) (nodeapi.Claim, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeapi.ClaimWait+requestTimeout)
	defer cancel()
	var out nodeapi.Claim
	err := c.post(ctx, "/api/v1/nodes/claim", in, &out)
	return out, err
}

func (c *client) heartbeat(ctx context.Context, in nodeapi.HeartbeatRequest) (nodeapi.Heartbeat, error) {
	var out nodeapi.Heartbeat
	err := c.call(ctx, "/api/v1/nodes/heartbeat", in, &out)
	return out, err
}

func taskPath(id int64, action string) string {
	return "/api/v1/nodes/tasks/" + strconv.FormatInt(id, 10) + "/" + action
}

func (c *client) batch(ctx context.Context, id int64, b nodeapi.Batch) error {
	return c.call(ctx, taskPath(id, "batches"), b, nil)
}

func (c *client) complete(ctx context.Context, id int64, r nodeapi.Result) error {
	return c.call(ctx, taskPath(id, "complete"), r, nil)
}

func (c *client) fail(ctx context.Context, id int64, reason string) error {
	return c.call(ctx, taskPath(id, "fail"), nodeapi.Failure{Reason: reason}, nil)
}

func (c *client) release(ctx context.Context, id int64) error {
	return c.call(ctx, taskPath(id, "release"), struct{}{}, nil)
}

func probePath(id int64, action string) string {
	return "/api/v1/nodes/probes/" + strconv.FormatInt(id, 10) + "/" + action
}

func (c *client) probeComplete(ctx context.Context, id int64, r nodeapi.ProbeResult) error {
	return c.call(ctx, probePath(id, "complete"), r, nil)
}

func (c *client) probeFail(ctx context.Context, id int64, reason string) error {
	return c.call(ctx, probePath(id, "fail"), nodeapi.Failure{Reason: reason}, nil)
}

func (c *client) probeRelease(ctx context.Context, id int64) error {
	return c.call(ctx, probePath(id, "release"), struct{}{}, nil)
}

const maxRelease = 512 << 20

// download 下载指定平台节点程序写入 dst, 边写边校验响应头 SHA-256.
func (c *client) download(ctx context.Context, goos, goarch string, dst io.Writer) (string, string, error) {
	q := url.Values{"os": {goos}, "arch": {goarch}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+nodeapi.ReleasePath+"?"+q.Encode(), nil)
	if err != nil {
		return "", "", err
	}
	c.setHeaders(req.Header)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", apiError(resp)
	}
	version := strings.TrimSpace(resp.Header.Get(nodeapi.ReleaseHeader))
	want := strings.ToLower(strings.TrimSpace(resp.Header.Get(nodeapi.ReleaseSHA256Header)))
	if version == "" || len(want) != sha256.Size*2 {
		return "", "", errors.New("the gateway answered the node release without its version or SHA-256")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, maxRelease+1))
	if err != nil {
		return "", "", err
	}
	if n > maxRelease {
		return "", "", fmt.Errorf("the node release is over %d MB", maxRelease>>20)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", "", fmt.Errorf("the node release %s has SHA-256 %s, the gateway said %s", version, got, want)
	}
	return version, want, nil
}
