package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// refsHarness gives one page of history with refs, session in workspace 3.
type refsHarness struct{ harnessAPI }

func (refsHarness) HistoryRounds(context.Context, int64, int, int, int) ([]session.Message, error) {
	parts, _ := json.Marshal([]map[string]string{
		{"type": "text", "text": "看 @{kit/note:n1} 与 @{workspace:3}, 再看 @{kit/note:n1}"},
		{"type": "tool_use", "text": "@{workspace:1}"},
	})
	return []session.Message{{SessionID: 9, Seq: 0, Role: "user", Parts: parts}}, nil
}

func (refsHarness) Session(context.Context, int64) (*session.Session, error) {
	return &session.Session{ID: 9, WorkspaceID: 3}, nil
}

func (refsHarness) SessionsByID(_ context.Context, ids []int64) (map[int64]*session.Session, error) {
	out := map[int64]*session.Session{}
	if slices.Contains(ids, 4) {
		out[4] = &session.Session{ID: 4, WorkspaceID: 3, Title: "会话四"}
	}
	return out, nil
}

// Workspace and plugin ref kinds resolve through one endpoint; missing entries return null,
// errored plugins are omitted; file refs are skipped; without a workspace only workspaces and sessions resolve.
func TestRefsResolveHostAndPluginKindsInOneRead(t *testing.T) {
	broken := contrib.MentionKind{Plugin: "bad", Kind: "bad/x", Resolve: func(context.Context, int64, []string) (map[string]*contrib.MentionEntry, error) {
		return nil, errors.New("库坏了")
	}}
	h := newHandler(t, Deps{
		Harness: refsHarness{},
		Catalog: stubCatalog{Catalog: emptyCatalog(t), mentions: []contrib.MentionKind{noteKind, broken}},
		LookupWorkspace: func(_ context.Context, id int64) (automator.WorkspaceInfo, error) {
			return automator.WorkspaceInfo{Exists: id == 3 || id == 1, Name: fmt.Sprintf("空间%d", id)}, nil
		},
	})
	refs := func(path string) map[string]json.RawMessage {
		t.Helper()
		w := do(h, "GET", path, "")
		var body struct {
			Data struct {
				Refs        map[string]json.RawMessage `json:"refs"`
				WorkspaceID int64                      `json:"workspace_id"`
				Messages    []session.Message          `json:"messages"`
			} `json:"data"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body.String())
		}
		return body.Data.Refs
	}
	got := refs("/refs?workspace=3&ref=workspace:1&ref=workspace:8" +
		"&ref=kit/note:n1&ref=kit/note:n2&ref=gone/x:1&ref=bad/x:1&ref=session:4&ref=session:5&ref=file:a.go")
	want := map[string]string{
		"workspace:1": `{"label":"空间1"}`,
		"workspace:8": `null`,
		"kit/note:n1": `{"label":"笔记一","meta":{"state":"open"}}`,
		"kit/note:n2": `null`,
		"gone/x:1":    `null`,
		"session:4":   `{"label":"会话四"}`,
		"session:5":   `null`,
	}
	for ref, body := range want {
		if string(got[ref]) != body {
			t.Errorf("%s = %s, want %s", ref, got[ref], body)
		}
	}
	for _, ref := range []string{"bad/x:1", "file:a.go"} {
		if _, in := got[ref]; in {
			t.Errorf("%s should not be answered: %s", ref, got[ref])
		}
	}
	if len(got) != len(want) {
		t.Errorf("extra refs: %v", got)
	}

	// Without workspace: workspaces still resolve, plugin kinds are skipped.
	got = refs("/refs?ref=kit/note:n1&ref=workspace:3")
	if len(got) != 1 || string(got["workspace:3"]) != `{"label":"空间3"}` {
		t.Errorf("without a workspace only workspaces are read: %v", got)
	}

	for path, code := range map[string]int{
		"/refs?workspace=3":                 http.StatusBadRequest,
		"/refs?workspace=3&ref=workspace":   http.StatusBadRequest,
		"/refs?workspace=3&ref=%7Bx:1%7D":   http.StatusBadRequest,
		"/refs?workspace=x&ref=workspace:3": http.StatusBadRequest,
		"/refs?workspace=4&ref=workspace:3": http.StatusNotFound,
	} {
		if w := do(h, "GET", path, ""); w.Code != code {
			t.Errorf("%s = %d %s, want %d", path, w.Code, w.Body.String(), code)
		}
	}

	w := do(h, "GET", "/sessions/9/messages?rounds=3", "")
	var page struct {
		Data struct {
			Refs        map[string]json.RawMessage `json:"refs"`
			WorkspaceID int64                      `json:"workspace_id"`
			Messages    []session.Message          `json:"messages"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatalf("page = %d %s", w.Code, w.Body.String())
	}
	keys := make([]string, 0, len(page.Data.Refs))
	for k := range page.Data.Refs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if page.Data.WorkspaceID != 3 || len(page.Data.Messages) != 1 || !slices.Equal(keys, []string{"kit/note:n1", "workspace:3"}) {
		t.Fatalf("a page carries the refs in its text and the session's workspace: %s", w.Body.String())
	}
}
