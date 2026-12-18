package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 控制台的其余接口: 单会话换模型, 会话透视与用量, 用量汇总.

type consoleHarness struct {
	harnessAPI
	aggs   []harness.UsageAggregate
	query  harness.UsageQuery
	titles map[int64]string
	setErr error
	model  *string
	// 改标题与归档
	renamed  *string
	archived *bool
	internal *bool
	topErr   error
	// 读历史
	histCall string
	history  []session.Message
	purged   []int64
}

func (c *consoleHarness) Delete(_ context.Context, id int64) error {
	c.purged = append(c.purged, id)
	return nil
}

func (c *consoleHarness) UsageAggregates(_ context.Context, q harness.UsageQuery) ([]harness.UsageAggregate, error) {
	c.query = q
	return c.aggs, nil
}

func (c *consoleHarness) SessionsByID(_ context.Context, ids []int64) (map[int64]*session.Session, error) {
	out := map[int64]*session.Session{}
	for _, id := range ids {
		if t, ok := c.titles[id]; ok {
			out[id] = &session.Session{ID: id, Title: t}
		}
	}
	return out, nil
}

func (c *consoleHarness) SetModel(_ context.Context, id int64, model string) error {
	c.model = &model
	return c.setErr
}

func (c *consoleHarness) Rename(_ context.Context, id int64, title string) error {
	if strings.TrimSpace(title) == "" {
		return harness.ErrEmptyTitle
	}
	c.renamed = &title
	return c.topErr
}

func (c *consoleHarness) SetArchived(_ context.Context, id int64, archived bool) error {
	c.archived = &archived
	return c.topErr
}

func (c *consoleHarness) SetInternal(_ context.Context, id int64, internal bool) error {
	c.internal = &internal
	return c.topErr
}

func (c *consoleHarness) History(_ context.Context, id int64, after, limit int) ([]session.Message, error) {
	c.histCall = fmt.Sprintf("after=%d limit=%d", after, limit)
	return c.history, nil
}

func (c *consoleHarness) HistoryBefore(_ context.Context, id int64, before, limit int) ([]session.Message, error) {
	c.histCall = fmt.Sprintf("before=%d limit=%d", before, limit)
	return c.history, nil
}

func (c *consoleHarness) HistoryRounds(_ context.Context, id int64, before, rounds, bytes int) ([]session.Message, error) {
	c.histCall = fmt.Sprintf("before=%d rounds=%d bytes=%d", before, rounds, bytes)
	return c.history, nil
}

func (c *consoleHarness) HistoryRoundsAfter(_ context.Context, id int64, after, rounds, bytes int) ([]session.Message, error) {
	c.histCall = fmt.Sprintf("after=%d rounds=%d bytes=%d", after, rounds, bytes)
	return c.history, nil
}

func (c *consoleHarness) Session(_ context.Context, id int64) (*session.Session, error) {
	if c.model == nil {
		return &session.Session{ID: id}, nil
	}
	return &session.Session{ID: id, Model: *c.model}, nil
}

func (c *consoleHarness) SessionMeta(_ context.Context, id int64) (*harness.SessionMeta, error) {
	if id == 404 {
		return nil, harness.ErrNotFound
	}
	return &harness.SessionMeta{SessionID: id, Tools: []harness.ToolSpec{}}, nil
}

func (c *consoleHarness) SessionUsage(_ context.Context, id int64) (*harness.SessionUsage, error) {
	if id == 404 {
		return nil, harness.ErrNotFound
	}
	return &harness.SessionUsage{InputTokens: 7, ContextTokens: 3, Model: "m"}, nil
}

func (c *consoleHarness) handler(t *testing.T) *Handler {
	return newHandler(t, Deps{Harness: c, LookupWorkspace: workspaces(1), Developer: true})
}

func TestPatchSessionChangesTheModel(t *testing.T) {
	c := &consoleHarness{}
	h := c.handler(t)
	if w := do(h, "PATCH", "/sessions/3", `{}`); w.Code != http.StatusBadRequest || c.model != nil {
		t.Fatalf("model 必须给: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PATCH", "/sessions/x", `{"model":"m"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("会话 id 不合法: %d", w.Code)
	}
	if w := do(h, "PATCH", "/sessions/3", `{`); w.Code != http.StatusBadRequest {
		t.Fatalf("请求体不合法: %d", w.Code)
	}
	w := do(h, "PATCH", "/sessions/3", `{"model":"claude-x"}`)
	if w.Code != http.StatusOK || c.model == nil || *c.model != "claude-x" || data[session.Session](t, w).Model != "claude-x" {
		t.Fatalf("换模型: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PATCH", "/sessions/3", `{"model":""}`); w.Code != http.StatusOK || *c.model != "" {
		t.Fatalf("空串恢复默认: %d %q", w.Code, *c.model)
	}
	for err, status := range map[error]int{
		fmt.Errorf("%w: %q", harness.ErrNoSuchModel, "nope"): http.StatusBadRequest,
		harness.ErrNotFound: http.StatusNotFound,
		harness.ErrClosed:   http.StatusServiceUnavailable,
	} {
		c.setErr = err
		if w := do(h, "PATCH", "/sessions/3", `{"model":"nope"}`); w.Code != status {
			t.Errorf("%v: status = %d, 想要 %d", err, w.Code, status)
		}
	}
}

// PATCH 给了哪个字段就改哪个: title (顶层会话, 去空白由 Harness 做, 空的 400), archived (顶层会话); 子会话 400, 会话不存在 404; 都没给 400.
func TestPatchSessionRenamesAndArchives(t *testing.T) {
	c := &consoleHarness{}
	h := c.handler(t)
	w := do(h, "PATCH", "/sessions/3", `{"title":"新标题"}`)
	if w.Code != http.StatusOK || c.renamed == nil || *c.renamed != "新标题" || c.archived != nil || c.model != nil {
		t.Fatalf("只改标题: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PATCH", "/sessions/3", `{"title":"   "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空标题: %d", w.Code)
	}
	for _, want := range []bool{true, false} {
		c.archived = nil
		w := do(h, "PATCH", "/sessions/3", fmt.Sprintf(`{"archived":%v}`, want))
		if w.Code != http.StatusOK || c.archived == nil || *c.archived != want || c.model != nil {
			t.Fatalf("archived=%v: %d %s", want, w.Code, w.Body.String())
		}
	}
	if w := do(h, "PATCH", "/sessions/3", `{"internal":true}`); w.Code != http.StatusOK || c.internal == nil || !*c.internal {
		t.Fatalf("设为内部会话: %d %s", w.Code, w.Body.String())
	}
	c.renamed, c.archived = nil, nil
	if w := do(h, "PATCH", "/sessions/3", `{"title":"t","archived":true}`); w.Code != http.StatusOK || c.renamed == nil || c.archived == nil || !*c.archived {
		t.Fatalf("一起改: %d", w.Code)
	}
	for err, status := range map[error]int{
		harness.ErrNotTopLevel: http.StatusBadRequest,
		harness.ErrNotFound:    http.StatusNotFound,
		harness.ErrClosed:      http.StatusServiceUnavailable,
	} {
		c.topErr = err
		for _, body := range []string{`{"title":"t"}`, `{"archived":true}`} {
			if w := do(h, "PATCH", "/sessions/3", body); w.Code != status {
				t.Errorf("%v %s: status = %d, 想要 %d", err, body, w.Code, status)
			}
		}
	}
	for _, body := range []string{`{}`, `{"unknown":1}`, `{"title":null}`} {
		if w := do(h, "PATCH", "/sessions/3", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", body, w.Code)
		}
	}
}

// 团队会话不进回收站 (Automator 见不到它已删), 只能彻底删除, 由 Automator 接替.
func TestATeamSessionIsDeletedForGoodNotTrashed(t *testing.T) {
	c := &consoleHarness{}
	h := newHandler(t, Deps{Harness: c, Engine: ownedAutomators{}, LookupWorkspace: workspaces(1), Developer: true})
	if w := do(h, "DELETE", "/sessions/7", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"key":"session.ownedBy.trash"`) {
		t.Fatalf("trashing a team session must return 409: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "DELETE", "/sessions/7?purge=true", ""); w.Code != http.StatusOK || fmt.Sprint(c.purged) != "[7]" {
		t.Fatalf("deleting a team session for good must go through: %d %s, purged %v", w.Code, w.Body.String(), c.purged)
	}
}

func TestPatchSessionRefusesArchivingTeamSessions(t *testing.T) {
	c := &consoleHarness{}
	h := newHandler(t, Deps{Harness: c, Engine: ownedAutomators{}, LookupWorkspace: workspaces(1), Developer: true})
	w := do(h, "PATCH", "/sessions/7", `{"title":"changed","archived":true}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"key":"session.ownedBy.archive"`) {
		t.Fatalf("archiving a team session must return 409: %d %s", w.Code, w.Body.String())
	}
	if c.renamed != nil || c.archived != nil {
		t.Fatalf("refused archive patch must mutate nothing: renamed=%v archived=%v", c.renamed, c.archived)
	}
	if w := do(h, "PATCH", "/sessions/7", `{"title":"changed"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"key":"session.ownedBy.rename"`) {
		t.Fatalf("renaming a team session must return 409: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PATCH", "/sessions/7", `{"archived":false}`); w.Code != http.StatusOK || c.archived == nil || *c.archived {
		t.Fatalf("unarchiving a team session remains allowed: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PATCH", "/sessions/7", `{"model":"claude-x"}`); w.Code != http.StatusOK || c.model == nil || *c.model != "claude-x" {
		t.Fatalf("non-archive patches on a team session remain allowed: %d %s", w.Code, w.Body.String())
	}
}

// 读历史: 没给 after 取最近 limit 条 (长会话打开时要看到最新的), before 往前翻页; 给了 rounds 按轮取 (字节缺省 256KB), 只与
// before 同用; 给了 after 从它之后往后读; after 与 before 一起给 400. 回答是一页: 消息, 会话的工作空间与引用.
func TestMessagesDefaultToTheNewestPageAndPageBackwards(t *testing.T) {
	c := &consoleHarness{}
	h := c.handler(t)
	for target, want := range map[string]string{
		"/sessions/3/messages":                              "before=-1 limit=0",
		"/sessions/3/messages?limit=50":                     "before=-1 limit=50",
		"/sessions/3/messages?before=120&limit=50":          "before=120 limit=50",
		"/sessions/3/messages?before=0":                     "before=0 limit=0",
		"/sessions/3/messages?before=":                      "before=-1 limit=0",
		"/sessions/3/messages?after=7":                      "after=7 limit=0",
		"/sessions/3/messages?after=7&limit=20":             "after=7 limit=20",
		"/sessions/3/messages?after=":                       "after=-1 limit=0",
		"/sessions/3/messages?rounds=3":                     "before=-1 rounds=3 bytes=262144",
		"/sessions/3/messages?before=9&rounds=2&bytes=4096": "before=9 rounds=2 bytes=4096",
		"/sessions/3/messages?after=7&rounds=3":             "after=7 rounds=3 bytes=262144",
		"/sessions/3/messages?after=-1&rounds=2&bytes=4096": "after=-1 rounds=2 bytes=4096",
	} {
		w := do(h, "GET", target, "")
		if w.Code != http.StatusOK || c.histCall != want {
			t.Errorf("%s: status = %d, 调用 %q, 想要 %q", target, w.Code, c.histCall, want)
		}
		if !strings.Contains(w.Body.String(), `"data":{"messages":[],"workspace_id":0,"refs":{}}`) {
			t.Errorf("%s: 没有消息是 []: %s", target, w.Body.String())
		}
	}
	for _, bad := range []string{"?before=-1", "?before=x", "?before=1.5", "?after=x", "?after=3&before=9",
		"?rounds=0", "?rounds=51", "?rounds=3&limit=5", "?rounds=3&after=1&limit=5", "?rounds=3&after=1&before=5", "?rounds=3&bytes=10", "?rounds=3&bytes=99999999"} {
		c.histCall = ""
		if w := do(h, "GET", "/sessions/3/messages"+bad, ""); w.Code != http.StatusBadRequest || c.histCall != "" {
			t.Errorf("%s: status = %d, 调用 %q", bad, w.Code, c.histCall)
		}
	}
	c.history = []session.Message{{SessionID: 3, Seq: 8}, {SessionID: 3, Seq: 9}}
	out := data[struct {
		Messages []struct {
			Seq int `json:"seq"`
		} `json:"messages"`
	}](t, do(h, "GET", "/sessions/3/messages?before=10", "")).Messages
	if len(out) != 2 || out[0].Seq != 8 || out[1].Seq != 9 {
		t.Fatalf("消息原样返回 (升序): %+v", out)
	}
}

func TestSessionMetaAndUsageEndpoints(t *testing.T) {
	h := (&consoleHarness{}).handler(t)
	w := do(h, "GET", "/sessions/3/meta", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"session_id":3`) || !strings.Contains(w.Body.String(), `"tools":[]`) {
		t.Fatalf("meta: %d %s", w.Code, w.Body.String())
	}
	w = do(h, "GET", "/sessions/3/usage", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"input_tokens":7`) || !strings.Contains(w.Body.String(), `"context_tokens":3`) || !strings.Contains(w.Body.String(), `"model":"m"`) {
		t.Fatalf("usage: %d %s", w.Code, w.Body.String())
	}
	for _, p := range []string{"/sessions/404/meta", "/sessions/404/usage"} {
		if w := do(h, "GET", p, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d", p, w.Code)
		}
	}
	for _, p := range []string{"/sessions/x/meta", "/sessions/0/usage"} {
		if w := do(h, "GET", p, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", p, w.Code)
		}
	}
}

func TestUsageEndpointPassesTheQueryAndFillsTitles(t *testing.T) {
	c := &consoleHarness{
		aggs:   []harness.UsageAggregate{{Bucket: "2026-10-01 10:00", Model: "m", Kind: "turn", Role: "agent", WorkspaceID: 1, SessionID: 10, Input: 5, Requests: 1}, {Bucket: "2026-10-01 11:00", Model: "m", Kind: "turn", Role: "agent", WorkspaceID: 1, SessionID: 11, Input: 3, Requests: 1}},
		titles: map[int64]string{10: "有标题"},
	}
	h := c.handler(t)
	before := time.Now()
	w := do(h, "GET", "/usage?days=7&tz=Asia/Shanghai&bucket=hour&workspace_id=1&session_id=10&role=plug:worker", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	q := c.query
	if q.WorkspaceID != 1 || q.SessionID != 10 || q.Role != "plug:worker" || q.Bucket != "hour" || q.TimeZone != "Asia/Shanghai" ||
		q.From.Before(before.Add(-7*24*time.Hour-time.Minute)) || q.From.After(time.Now().Add(-7*24*time.Hour+time.Minute)) {
		t.Fatalf("查询参数: %+v", q)
	}
	rep := data[struct {
		From      *time.Time `json:"from"`
		To        time.Time  `json:"to"`
		BySession []struct {
			SessionID int64  `json:"session_id"`
			Title     string `json:"title"`
		} `json:"by_session"`
		Total map[string]any `json:"total"`
	}](t, w)
	if rep.From == nil || rep.To.IsZero() || len(rep.BySession) != 2 || rep.BySession[0].Title != "有标题" || rep.BySession[1].Title != "" {
		t.Fatalf("响应: %s", w.Body.String())
	}
	for _, k := range []string{"input_tokens", "cached_input_tokens", "cache_creation_input_tokens", "output_tokens", "reasoning_output_tokens", "requests"} {
		if _, ok := rep.Total[k]; !ok {
			t.Errorf("total 缺 %s", k)
		}
	}
	// 缺省: 全部时间 (from 是 null), 按天, UTC.
	w = do(h, "GET", "/usage", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"from":null`) || c.query.Bucket != "" || c.query.TimeZone != "UTC" || !c.query.From.Equal(time.Unix(0, 0)) {
		t.Fatalf("缺省参数: %d %s %+v", w.Code, w.Body.String(), c.query)
	}
	for _, bad := range []string{"days=x", "days=-1", "workspace_id=-2", "workspace_id=a", "session_id=a", "bucket=day", "tz=Nowhere/Land"} {
		if w := do(h, "GET", "/usage?"+bad, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", bad, w.Code)
		}
	}
}
