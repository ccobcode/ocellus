package usage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

func TestTheReportSummarizesByBucketModelKindRoleWorkspaceAndSession(t *testing.T) {
	var aggs []store.UsageAggregate
	add := func(day, model, kind, role string, workspace, session int64, in, cached, cw, out, rs, n int) {
		aggs = append(aggs, store.UsageAggregate{Bucket: day, Model: model, Kind: kind, Role: role, WorkspaceID: workspace, SessionID: session,
			Input: in, Cached: cached, CacheWrite: cw, Output: out, Reasoning: rs, Requests: n})
	}
	add("2026-10-02", "m1", "turn", "agent", 1, 10, 100, 40, 5, 10, 2, 2)
	add("2026-10-01", "m1", "compaction", "agent", 1, 10, 50, 0, 0, 5, 0, 1)
	add("2026-10-01", "", "turn", "plug:worker", 2, 11, 1000, 0, 0, 100, 0, 3)
	add("2026-10-01", "m2", "turn", "plug:worker", 2, 12, 20, 0, 0, 1, 0, 1)
	add("2026-10-01", "m2", "title", "agent", 1, 0, 1, 0, 0, 1, 0, 1) // 没有会话的不进 by_session

	rep := summarize(aggs)
	if rep.Total != (Summary{InputTokens: 1171, CachedInputTokens: 40, CacheCreationInputTokens: 5, OutputTokens: 117, ReasoningOutputTokens: 2, Requests: 8}) {
		t.Fatalf("总计: %+v", rep.Total)
	}
	if len(rep.ByBucket) != 2 || rep.ByBucket[0].Bucket != "2026-10-01" || rep.ByBucket[1].Bucket != "2026-10-02" || rep.ByBucket[1].InputTokens != 100 {
		t.Fatalf("by_bucket 按时间升序: %+v", rep.ByBucket)
	}
	if len(rep.ByModel) != 3 || rep.ByModel[0].Model != "" || rep.ByModel[1].Model != "m1" || rep.ByModel[2].Model != "m2" {
		t.Fatalf("by_model 按 token 数降序, 没标注的模型是空串: %+v", rep.ByModel)
	}
	if len(rep.ByKind) != 3 || rep.ByKind[0].Kind != "turn" || rep.ByKind[1].Kind != "compaction" || rep.ByKind[1].InputTokens != 50 || rep.ByKind[2].Kind != "title" {
		t.Fatalf("by_kind 列出出现过的种类, 按 token 数降序: %+v", rep.ByKind)
	}
	if len(rep.ByRole) != 2 || rep.ByRole[0].Role != "plug:worker" || rep.ByRole[0].InputTokens != 1020 || rep.ByRole[1].Role != "agent" || rep.ByRole[1].Requests != 4 {
		t.Fatalf("by_role: %+v", rep.ByRole)
	}
	if len(rep.ByWorkspace) != 2 || rep.ByWorkspace[0].WorkspaceID != 2 || rep.ByWorkspace[1].WorkspaceID != 1 {
		t.Fatalf("by_workspace: %+v", rep.ByWorkspace)
	}
	if len(rep.BySession) != 3 || rep.BySession[0].SessionID != 11 || rep.BySession[0].WorkspaceID != 2 || rep.BySession[1].SessionID != 10 || rep.BySession[1].InputTokens != 150 || rep.BySession[2].SessionID != 12 {
		t.Fatalf("by_session: %+v", rep.BySession)
	}

	// 只列用量最多的 20 个会话.
	aggs = nil
	for i := 1; i <= 25; i++ {
		add("2026-10-01", "m", "turn", "agent", 1, int64(i), i, 0, 0, 0, 0, 1)
	}
	if rep := summarize(aggs); len(rep.BySession) != topSessions || rep.BySession[0].SessionID != 25 || rep.BySession[topSessions-1].SessionID != 6 {
		t.Fatalf("top %d: %+v", topSessions, rep.BySession)
	}
	// 没有用量: 各分组是空数组, 不是 null.
	empty, _ := json.Marshal(summarize(nil))
	for _, k := range []string{"by_bucket", "by_model", "by_kind", "by_role", "by_workspace", "by_session"} {
		if !strings.Contains(string(empty), `"`+k+`":[]`) {
			t.Errorf("%s 应是 []: %s", k, empty)
		}
	}
}
