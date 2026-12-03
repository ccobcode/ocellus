package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func envelope(t *testing.T, w *httptest.ResponseRecorder) Envelope {
	t.Helper()
	var env Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, w.Body)
	}
	if env.Code != w.Code {
		t.Fatalf("code %d differs from the HTTP status %d", env.Code, w.Code)
	}
	return env
}

// 请求体超过上限是 413, 不是合法的 JSON 是 400, 上限之内的合法 JSON 照常解出.
func TestDecodeLimitStatus(t *testing.T) {
	for _, c := range []struct {
		body   string
		status int
		key    string
	}{
		{`{"name":"` + strings.Repeat("x", 64) + `"}`, http.StatusRequestEntityTooLarge, "request.tooLarge"},
		{`{"name":`, http.StatusBadRequest, "request.badBody"},
		{`{"name":"ok"}`, http.StatusOK, ""},
	} {
		w := httptest.NewRecorder()
		var v struct {
			Name string `json:"name"`
		}
		decoded := DecodeLimit(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.body)), &v, 32)
		if decoded != (c.status == http.StatusOK) || w.Code != c.status {
			t.Errorf("%.20q: decoded=%v status=%d, want %d (%s)", c.body, decoded, w.Code, c.status, w.Body)
		}
		if c.key != "" && envelope(t, w).Key != c.key {
			t.Errorf("%.20q: key %q, want %q", c.body, envelope(t, w).Key, c.key)
		}
	}
}

// 成功的信封 code 等于状态 (201 的 code 是 201), message 是 success.
func TestTheEnvelopeCodeIsTheHTTPStatus(t *testing.T) {
	w := httptest.NewRecorder()
	Status(w, http.StatusCreated, map[string]int{"id": 1})
	if env := envelope(t, w); env.Code != http.StatusCreated || env.Message != "success" || env.Key != "" {
		t.Fatalf("%+v", env)
	}
}

type keyed struct{ error }

func (keyed) ErrorKey() (string, map[string]any) { return "thing.special", map[string]any{"id": 7} }
func (k keyed) Unwrap() error                    { return k.error }

type withStatus struct{ code int }

func (e withStatus) Error() string   { return "plugin said no" }
func (e withStatus) HTTPStatus() int { return e.code }

// 错误表: 行给状态码与 key (Detail 的行把跟在错误之后的说明作插值 error), 错误自带的 key 优先, 自带状态码的照它;
// 认不出的是 500, 只给 key internal, 原文不出去.
func TestErrorsTable(t *testing.T) {
	errMissing, errBusy, errBad := errors.New("missing"), errors.New("busy"), errors.New("bad thing")
	table := Errors{
		{Err: errMissing, Status: http.StatusNotFound, Key: "notFound"},
		{Err: errBusy, Status: http.StatusConflict, Key: "thing.busy"},
		{Err: errBad, Status: http.StatusBadRequest, Key: "thing.invalid", Detail: true},
	}
	for _, c := range []struct {
		err     error
		status  int
		key     string
		message string
		args    bool
	}{
		{fmt.Errorf("read thing 3: %w", errMissing), http.StatusNotFound, "notFound", "read thing 3: missing", false},
		{keyed{fmt.Errorf("x: %w", errBusy)}, http.StatusConflict, "thing.special", "x: busy", true},
		{withStatus{http.StatusBadRequest}, http.StatusBadRequest, "", "plugin said no", false},
		{fmt.Errorf("save: %w: line 3 is not NAME=value", errBad), http.StatusBadRequest, "thing.invalid", "save: bad thing: line 3 is not NAME=value", true},
		{errors.New("pq: relation \"secret_table\" does not exist"), http.StatusInternalServerError, "internal", "internal error", false},
	} {
		w := httptest.NewRecorder()
		table.Fail(w, c.err)
		env := envelope(t, w)
		if w.Code != c.status || env.Key != c.key || env.Message != c.message || (env.Args != nil) != c.args {
			t.Errorf("%v: %d %+v, want %d key %q message %q", c.err, w.Code, env, c.status, c.key, c.message)
		}
		if c.key == "thing.invalid" && env.Args["error"] != "line 3 is not NAME=value" {
			t.Errorf("the detail after the error is the error arg: %+v", env.Args)
		}
	}
}

// 内部错误照常回 500; 上下文被取消 (请求方断开) 时不记错误日志, 其余内部错误记一条.
func TestInternalSkipsTheLogForCanceledRequests(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(prev)

	for _, c := range []struct {
		err    error
		logged bool
	}{
		{fmt.Errorf("failed to connect: dial tcp 127.0.0.1:15432: %w", context.Canceled), false},
		{fmt.Errorf("query: %w", context.DeadlineExceeded), true},
		{errors.New("pq: relation does not exist"), true},
	} {
		logged.Reset()
		w := httptest.NewRecorder()
		Internal(w, c.err)
		if env := envelope(t, w); w.Code != http.StatusInternalServerError || env.Key != "internal" {
			t.Errorf("%v: %d %+v, want 500 internal", c.err, w.Code, env)
		}
		if got := strings.Contains(logged.String(), "request failed"); got != c.logged {
			t.Errorf("%v: logged %v, want %v", c.err, got, c.logged)
		}
	}
}

// 查询参数: 给了就必须合法, 第一条问题写成 400 (key request.badParam, 带参数名与原值); limit 超过上限也是 400.
func TestQueryParams(t *testing.T) {
	q := Query(httptest.NewRequest(http.MethodGet, "/?limit=20&offset=40&workspace_id=3&archived=true", nil))
	limit, offset := q.Page(50, 100)
	if limit != 20 || offset != 40 || q.ID("workspace_id") != 3 || !q.Bool("archived") || q.Bool("deleted") || q.Fail(httptest.NewRecorder()) {
		t.Fatalf("valid parameters: %d %d", limit, offset)
	}
	if limit, _ := Query(httptest.NewRequest(http.MethodGet, "/", nil)).Page(50, 100); limit != 50 {
		t.Fatalf("no limit uses the default: %d", limit)
	}
	if ids := Query(httptest.NewRequest(http.MethodGet, "/?ids=3,%207", nil)).IDs("ids"); len(ids) != 2 || ids[0] != 3 || ids[1] != 7 {
		t.Fatalf("ids: %v", ids)
	}
	if ids := Query(httptest.NewRequest(http.MethodGet, "/", nil)).IDs("ids"); ids != nil {
		t.Fatalf("no ids is nil: %v", ids)
	}
	for _, raw := range []string{"limit=-1", "limit=abc", "limit=101", "offset=x", "workspace_id=0", "workspace_id=007x", "archived=yes", "ids=3,x", "ids=0"} {
		q := Query(httptest.NewRequest(http.MethodGet, "/?"+raw, nil))
		q.Page(50, 100)
		q.ID("workspace_id")
		q.Bool("archived")
		q.IDs("ids")
		w := httptest.NewRecorder()
		name, value, _ := strings.Cut(raw, "=")
		if !q.Fail(w) || w.Code != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d", raw, w.Code)
		}
		if env := envelope(t, w); env.Key != "request.badParam" || env.Args["name"] != name || env.Args["value"] != value {
			t.Fatalf("%s: %+v", raw, env)
		}
	}
}

// 路径里的 id 是正整数, 不合法时写好 400.
func TestPathID(t *testing.T) {
	for raw, valid := range map[string]bool{"42": true, "0": false, "-1": false, "x": false} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("id", raw)
		w := httptest.NewRecorder()
		id, ok := PathID(w, r, "id")
		if ok != valid || (valid && id != 42) || (!valid && (w.Code != http.StatusBadRequest || envelope(t, w).Key != "request.badPath")) {
			t.Errorf("%s: %d %v %d", raw, id, ok, w.Code)
		}
	}
}
