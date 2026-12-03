package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

type rewriteHarness struct {
	harnessAPI
	got []harness.RewriteParams
}

func (r *rewriteHarness) Rewrite(_ context.Context, id int64, p harness.RewriteParams) (*session.Session, error) {
	switch {
	case id != 7:
		return nil, harness.ErrNotFound
	case p.Seq != 4:
		return nil, harness.ErrNotLastInput
	}
	r.got = append(r.got, p)
	return &session.Session{ID: 8, Title: "same title"}, nil
}

// 改写重发一次调用: 201 带新会话; seq 必填 (400), 不是最后一条人的输入 409, 会话不存在 404.
func TestRewriteRoute(t *testing.T) {
	stub := &rewriteHarness{}
	h := newHandler(t, Deps{Harness: stub})
	w := do(h, "POST", "/sessions/7/rewrite", `{"seq":4,"text":"again","screen":"the report page"}`)
	if s := data[session.Session](t, w); w.Code != http.StatusCreated || s.ID != 8 || s.Title != "same title" {
		t.Fatalf("rewrite: %d %s", w.Code, w.Body)
	}
	if len(stub.got) != 1 || stub.got[0] != (harness.RewriteParams{Seq: 4, Text: "again", Screen: "the report page"}) {
		t.Fatalf("one call with the body: %+v", stub.got)
	}
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/sessions/7/rewrite", `{"text":"again"}`, http.StatusBadRequest},
		{"/sessions/7/rewrite", `{"seq":3,"text":"again"}`, http.StatusConflict},
		{"/sessions/9/rewrite", `{"seq":4,"text":"again"}`, http.StatusNotFound},
		{"/sessions/x/rewrite", `{"seq":4,"text":"again"}`, http.StatusBadRequest},
	} {
		if w := do(h, "POST", c.path, c.body); w.Code != c.want {
			t.Fatalf("%s %s: %d, want %d (%s)", c.path, c.body, w.Code, c.want, w.Body)
		}
	}
}

func TestRewriteRouteRefusesTeamSessions(t *testing.T) {
	stub := &rewriteHarness{}
	h := newHandler(t, Deps{Harness: stub, Engine: ownedAutomators{}})
	w := do(h, "POST", "/sessions/7/rewrite", `{"seq":4,"text":"again"}`)
	if w.Code != http.StatusConflict || len(stub.got) != 0 {
		t.Fatalf("team session rewrite must return 409 without calling harness: %d %s (calls=%d)", w.Code, w.Body, len(stub.got))
	}
}
