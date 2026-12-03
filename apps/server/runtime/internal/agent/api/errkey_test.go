package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

type keyed struct{ error }

func (k keyed) ErrorKey() (string, map[string]any) { return "session.custom", map[string]any{"id": 7} }
func (k keyed) Unwrap() error                      { return k.error }

// failWith 经 apiErrors 写出 err, 返回状态码与信封.
func failWith(t *testing.T, err error) (int, httpx.Envelope) {
	t.Helper()
	w := httptest.NewRecorder()
	apiErrors.Fail(w, err)
	var env httpx.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != w.Code {
		t.Fatalf("%v: not an envelope with code %d: %s", err, w.Code, w.Body)
	}
	return w.Code, env
}

// Harness 导出的每个错误在表里都有一行: 状态码与控制台词表的 key (包过一层也认得).
func TestEveryHarnessErrorHasARowWithAKey(t *testing.T) {
	for err, want := range map[error]int{
		harness.ErrNotFound: http.StatusNotFound, harness.ErrStopped: http.StatusConflict, harness.ErrStopping: http.StatusConflict,
		harness.ErrReadOnly: http.StatusConflict, harness.ErrRoleGone: http.StatusConflict, harness.ErrBusy: http.StatusConflict,
		harness.ErrTooManyShells: http.StatusConflict, harness.ErrNoForegroundShell: http.StatusConflict,
		harness.ErrWorkspaceBusy: http.StatusConflict, harness.ErrNotRetryable: http.StatusConflict,
		harness.ErrNoCheckpoint: http.StatusNotFound, harness.ErrNoSuchRole: http.StatusBadRequest,
		harness.ErrNotTopLevel: http.StatusBadRequest, harness.ErrEmptyInput: http.StatusBadRequest,
		harness.ErrNoWorkspace: http.StatusBadRequest, harness.ErrBadAttachment: http.StatusBadRequest,
		harness.ErrBadRole: http.StatusBadRequest, harness.ErrBadScreen: http.StatusBadRequest, harness.ErrNoSender: http.StatusBadRequest,
		harness.ErrBadForkPoint: http.StatusBadRequest, harness.ErrNotLastInput: http.StatusConflict, harness.ErrNoSuchModel: http.StatusBadRequest,
		harness.ErrEmptyTitle: http.StatusBadRequest, harness.ErrBugReportInvalid: http.StatusBadRequest,
		harness.ErrTooManySchedules: http.StatusBadRequest, harness.ErrBadCursor: http.StatusBadRequest,
		harness.ErrNoModel: http.StatusServiceUnavailable, harness.ErrClosed: http.StatusServiceUnavailable,
	} {
		code, env := failWith(t, fmt.Errorf("session #3: %w", err))
		if code != want || env.Key == "" || env.Key == "internal" {
			t.Errorf("%v: %d %q, want %d with a key", err, code, env.Key, want)
		}
	}
}

// 错误自带的 key 优先于表里那一行的 (包在别的错误里也认得); 认不出的是 500, 只给 key internal, 原文不出去.
func TestTheErrorsOwnKeyWinsAndUnknownErrorsAreInternal(t *testing.T) {
	if code, env := failWith(t, fmt.Errorf("outer: %w", keyed{harness.ErrStopped})); code != http.StatusConflict || env.Key != "session.custom" || env.Args["id"] != float64(7) {
		t.Fatalf("the error's own key: %d %+v", code, env)
	}
	if code, env := failWith(t, errors.New("SQL logic error: no such table: agent_sessions (1)")); code != http.StatusInternalServerError ||
		env.Key != "internal" || env.Message != "internal error" {
		t.Fatalf("unknown errors: %d %+v", code, env)
	}
}

// 插件没能回答 (contrib.NoAnswer, 包在团队调用的错误里也认得) 是 502 与 key plugin.noAnswer, 超时也一样.
func TestAPluginThatCannotAnswerIs502(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errors.New("the process is not running")} {
		err := fmt.Errorf("%w: %w", automator.ErrTeamCall, &contrib.NoAnswer{Plugin: "motive", Err: cause})
		if code, env := failWith(t, err); code != http.StatusBadGateway || env.Key != "plugin.noAnswer" || env.Args["plugin"] != "motive" {
			t.Errorf("%v: %d %+v", cause, code, env)
		}
	}
}

// 用户自己填的内容不合规时, 说明作插值 error 交给控制台 (设置, MCP 服务器, Skill).
func TestInvalidInputCarriesItsDetail(t *testing.T) {
	err := fmt.Errorf("%w: model.max_retries must be between 0 and 10", config.ErrInvalidSettings)
	if code, env := failWith(t, err); code != http.StatusBadRequest || env.Key != "settings.invalid" || env.Args["error"] != "model.max_retries must be between 0 and 10" {
		t.Fatalf("%d %+v", code, env)
	}
}
