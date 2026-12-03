package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

type cutInHarness struct {
	harnessAPI
	queued map[int64]bool // 输入 id → 还在排队 (会话 7 的)
}

func (c *cutInHarness) CutInInput(_ context.Context, sessionID, inputID int64) (bool, error) {
	if sessionID != 7 {
		return false, harness.ErrNotFound
	}
	if !c.queued[inputID] {
		return false, nil
	}
	c.queued[inputID] = false
	return true, nil
}

func (c *cutInHarness) CutInInputs(_ context.Context, sessionID int64) (int64, error) {
	if sessionID != 7 {
		return 0, harness.ErrNotFound
	}
	var n int64
	for id, queued := range c.queued {
		if queued {
			c.queued[id] = false
			n++
		}
	}
	return n, nil
}

func TestCutInAllInputsRoute(t *testing.T) {
	h := newHandler(t, Deps{Harness: &cutInHarness{queued: map[int64]bool{3: true, 4: true}}})
	for _, want := range []string{`"data":2`, `"data":0`} {
		w := do(h, "POST", "/sessions/7/inputs/cut-in", "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("cut in all: %d %s", w.Code, w.Body)
		}
	}
	for path, want := range map[string]int{
		"/sessions/8/inputs/cut-in": http.StatusNotFound,
		"/sessions/x/inputs/cut-in": http.StatusBadRequest,
	} {
		if w := do(h, "POST", path, ""); w.Code != want {
			t.Fatalf("%s: %d, want %d", path, w.Code, want)
		}
	}
}

// 排队的输入改成插队: 改了 200 {cut_in: true}; 已被取走, 已作废或已是插队 409; 会话不存在 404, id 不合法 400.
func TestCutInInputRoute(t *testing.T) {
	h := newHandler(t, Deps{Harness: &cutInHarness{queued: map[int64]bool{3: true}}})
	if w := do(h, "POST", "/sessions/7/inputs/3/cut-in", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cut_in":true`) {
		t.Fatalf("改成插队: %d %s", w.Code, w.Body)
	}
	for path, want := range map[string]int{
		"/sessions/7/inputs/3/cut-in": http.StatusConflict, // 已经是插队
		"/sessions/7/inputs/9/cut-in": http.StatusConflict, // 已被取走或作废
		"/sessions/8/inputs/3/cut-in": http.StatusNotFound,
		"/sessions/7/inputs/x/cut-in": http.StatusBadRequest,
		"/sessions/x/inputs/3/cut-in": http.StatusBadRequest,
	} {
		if w := do(h, "POST", path, ""); w.Code != want {
			t.Fatalf("%s: %d, want %d (%s)", path, w.Code, want, w.Body)
		}
	}
}
