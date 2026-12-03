package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type bugHarness struct {
	harnessAPI
	got      harness.UserBugReport
	archived map[int64]bool
}

func (b *bugHarness) ArchiveBugReport(_ context.Context, id int64, archived bool) error {
	if id != 5 {
		return harness.ErrNotFound
	}
	b.archived = map[int64]bool{id: archived}
	return nil
}

func (b *bugHarness) ReportBug(_ context.Context, id int64, in harness.UserBugReport) (*harness.BugReport, bool, error) {
	if id != 3 {
		return nil, false, harness.ErrNotFound
	}
	if strings.TrimSpace(in.WhatHappened) == "" {
		return nil, false, harness.ErrBugReportInvalid
	}
	b.got = in
	return &harness.BugReport{ID: 11, SessionID: id, Reporter: store.ReporterUser, Title: in.Title}, in.Title != "已有", nil
}

// 用户在会话里反馈: 新记下 201, 同标题已有 200 并带 created=false; 内容不合法 400, 会话不存在 404, id 不合法 400.
func TestReportBugRoute(t *testing.T) {
	bh := &bugHarness{}
	h := newHandler(t, Deps{Harness: bh})
	w := do(h, "POST", "/sessions/3/bug-reports", `{"category":"behavior","title":"答非所问","what_happened":"w","repro":"r"}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"created":true`) || !strings.Contains(w.Body.String(), `"reporter":"user"`) {
		t.Fatalf("记下: %d %s", w.Code, w.Body)
	}
	if bh.got != (harness.UserBugReport{Category: "behavior", Title: "答非所问", WhatHappened: "w", Repro: "r"}) {
		t.Fatalf("参数原样交给 Harness: %+v", bh.got)
	}
	if w := do(h, "POST", "/sessions/3/bug-reports", `{"category":"behavior","title":"已有","what_happened":"w"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"created":false`) {
		t.Fatalf("同标题已有: %d %s", w.Code, w.Body)
	}
	for path, want := range map[string]int{"/sessions/3/bug-reports": http.StatusBadRequest, "/sessions/4/bug-reports": http.StatusNotFound, "/sessions/x/bug-reports": http.StatusBadRequest} {
		if w := do(h, "POST", path, `{"category":"behavior","title":"t","what_happened":" "}`); w.Code != want {
			t.Fatalf("%s: %d, want %d (%s)", path, w.Code, want, w.Body)
		}
	}
}

// 归档与恢复: archived 原样交给 Harness; 没给 archived 或 id 不合法 400, 报告不存在 404.
func TestPatchBugReportRoute(t *testing.T) {
	bh := &bugHarness{}
	h := newHandler(t, Deps{Harness: bh})
	for _, archived := range []bool{true, false} {
		body := `{"archived":false}`
		if archived {
			body = `{"archived":true}`
		}
		if w := do(h, "PATCH", "/bug-reports/5", body); w.Code != http.StatusOK || bh.archived[5] != archived {
			t.Fatalf("archived=%v: %d %s %v", archived, w.Code, w.Body, bh.archived)
		}
	}
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/bug-reports/5", `{}`, http.StatusBadRequest},
		{"/bug-reports/x", `{"archived":true}`, http.StatusBadRequest},
		{"/bug-reports/6", `{"archived":true}`, http.StatusNotFound},
	} {
		if w := do(h, "PATCH", c.path, c.body); w.Code != c.want {
			t.Fatalf("%s %s: %d, want %d (%s)", c.path, c.body, w.Code, c.want, w.Body)
		}
	}
}
