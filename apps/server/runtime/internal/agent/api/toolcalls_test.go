package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

type toolCallHarness struct {
	harnessAPI
	query harness.ToolCallQuery
}

func (f *toolCallHarness) ToolCallReport(_ context.Context, q harness.ToolCallQuery) (*harness.ToolCallReport, error) {
	f.query = q
	return &harness.ToolCallReport{Tools: []harness.ToolUsage{}, Skills: []harness.SkillUsage{}}, nil
}

// 调用统计的参数同用量 (days, workspace_id, session_id, role); 给了 automator 就只看它名下的会话 (名下没有会话时就是一个都没有).
func TestToolCallsEndpointPassesTheScope(t *testing.T) {
	f := &toolCallHarness{}
	h := newHandler(t, Deps{Harness: f})
	before := time.Now()
	w := do(h, "GET", "/tool-calls?days=30&workspace_id=2&session_id=9&role=%20plug:worker%20", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	q := f.query
	if q.WorkspaceID != 2 || q.SessionID != 9 || q.Role != "plug:worker" || q.RootSessionIDs != nil ||
		q.From.Before(before.Add(-30*24*time.Hour-time.Minute)) || q.From.After(time.Now().Add(-30*24*time.Hour+time.Minute)) {
		t.Fatalf("查询参数: %+v", q)
	}
	for _, k := range []string{`"tools":[]`, `"skills":[]`, `"automators":[]`, `"from":"`} {
		if !strings.Contains(w.Body.String(), k) {
			t.Errorf("响应缺 %s: %s", k, w.Body.String())
		}
	}
	w = do(h, "GET", "/tool-calls?automator=acme:flow", "")
	if w.Code != http.StatusOK || f.query.RootSessionIDs == nil || len(f.query.RootSessionIDs) != 0 || !strings.Contains(w.Body.String(), `"from":null`) {
		t.Fatalf("Automator 名下没有会话: %d %+v", w.Code, f.query)
	}
	for _, bad := range []string{"days=x", "workspace_id=-1", "session_id=a"} {
		if w := do(h, "GET", "/tool-calls?"+bad, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", bad, w.Code)
		}
	}
}
