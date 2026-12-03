package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 会话列表的总数: 这一页没取满时是跳过的条数加这一页的条数, 不另外计数; 取满了, 或跳过的比总数还多 (一条都没有) 时照数; 搜索走一条查询,
// 带出命中消息的摘录.
type pageHarness struct {
	harnessAPI
	items   []*session.Session
	total   int
	counted int
	matches map[int64]harness.MessageMatch
}

func (p *pageHarness) Sessions(context.Context, harness.ListFilter) ([]*session.Session, error) {
	return p.items, nil
}

func (p *pageHarness) SearchSessions(context.Context, harness.ListFilter) ([]*session.Session, map[int64]harness.MessageMatch, error) {
	return p.items, p.matches, nil
}

func (p *pageHarness) CountSessions(context.Context, harness.ListFilter) (int, error) {
	p.counted++
	return p.total, nil
}

func TestListSessionsCountsOnlyWhenThePageIsFull(t *testing.T) {
	two := []*session.Session{{ID: 3}, {ID: 4}}
	for _, c := range []struct {
		query          string
		items          []*session.Session
		total, counted int
	}{
		{"limit=10", two, 2, 0},
		{"limit=10&offset=20", two, 22, 0},
		{"limit=2", two, 9, 1},
		{"limit=10&offset=5", nil, 9, 1},
		{"", nil, 0, 0},
	} {
		p := &pageHarness{items: c.items, total: 9}
		w := do(newHandler(t, Deps{Harness: p}), "GET", "/sessions?"+c.query, "")
		var out struct {
			Data struct {
				Total int `json:"total"`
			} `json:"data"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", c.query, w.Code, w.Body.String())
		}
		if out.Data.Total != c.total || p.counted != c.counted {
			t.Fatalf("%s: total=%d (应为 %d), 数了 %d 次 (应为 %d)", c.query, out.Data.Total, c.total, p.counted, c.counted)
		}
	}

	at := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	p := &pageHarness{items: two, matches: map[int64]harness.MessageMatch{4: {Seq: 7, Role: "assistant", Text: "部署前先备份", At: at}}}
	w := do(newHandler(t, Deps{Harness: p}), "GET", "/sessions?q=部署", "")
	var out struct {
		Data struct {
			Items []struct {
				ID    int64         `json:"id"`
				Match *sessionMatch `json:"match"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Data.Items) != 2 || out.Data.Items[0].Match != nil ||
		out.Data.Items[1].Match == nil || out.Data.Items[1].Match.Seq != 7 || out.Data.Items[1].Match.Snippet != "部署前先备份" {
		t.Fatalf("搜索带出命中消息的摘录: %s (%v)", w.Body.String(), err)
	}
}

// 跨工作空间的会话列表写出每段会话所在工作空间的名字, 每个工作空间只查一次.
func TestListSessionsNamesEachWorkspaceOnce(t *testing.T) {
	asked := map[int64]int{}
	lookup := func(_ context.Context, id int64) (automator.WorkspaceInfo, error) {
		asked[id]++
		return automator.WorkspaceInfo{Exists: true, Name: map[int64]string{7: "Acme", 8: "Rule Lab"}[id]}, nil
	}
	p := &pageHarness{items: []*session.Session{{ID: 1, WorkspaceID: 7}, {ID: 2, WorkspaceID: 8}, {ID: 3, WorkspaceID: 7}}}
	w := do(newHandler(t, Deps{Harness: p, LookupWorkspace: lookup}), "GET", "/sessions", "")
	var out struct {
		Data struct {
			Items []struct {
				WorkspaceName string `json:"workspace_name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Data.Items) != 3 {
		t.Fatalf("%d %s (%v)", w.Code, w.Body.String(), err)
	}
	if got := []string{out.Data.Items[0].WorkspaceName, out.Data.Items[1].WorkspaceName, out.Data.Items[2].WorkspaceName}; !slices.Equal(got, []string{"Acme", "Rule Lab", "Acme"}) {
		t.Fatalf("工作空间的名字: %v", got)
	}
	if asked[7] != 1 || asked[8] != 1 {
		t.Fatalf("每个工作空间只查一次: %v", asked)
	}
}

// unlisted 只列宿主工作空间清单之外的会话: 列表把宿主的全部工作空间交给过滤条件排除; 不带时不排.
type filterHarness struct {
	harnessAPI
	got harness.ListFilter
}

func (f *filterHarness) Sessions(_ context.Context, lf harness.ListFilter) ([]*session.Session, error) {
	f.got = lf
	return nil, nil
}

func TestListSessionsUnlistedExcludesTheHostsWorkspaces(t *testing.T) {
	ids := func(context.Context) ([]int64, error) { return []int64{7, 8}, nil }
	for _, c := range []struct {
		query string
		want  []int64
	}{
		{"/sessions?unlisted=true&top_level=true", []int64{7, 8}},
		{"/sessions?top_level=true", nil},
	} {
		h := &filterHarness{}
		if w := do(newHandler(t, Deps{Harness: h, WorkspaceIDs: ids}), "GET", c.query, ""); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.query, w.Code, w.Body.String())
		}
		if !slices.Equal(h.got.ExcludeWorkspaceIDs, c.want) {
			t.Fatalf("%s: excluded workspaces %v, want %v", c.query, h.got.ExcludeWorkspaceIDs, c.want)
		}
	}
}
