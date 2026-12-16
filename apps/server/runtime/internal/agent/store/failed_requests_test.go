package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 失败的模型请求: 原文按字节存取 (半个字换成替换字符), 列表不带原文并按范围过滤, 过了保留期的写入时删掉, 随会话删除.
func TestFailedRequestsRoundTripFilterExpireAndGoWithTheSession(t *testing.T) {
	st := testStore(t)
	db := st.db
	ctx := context.Background()
	const workspace = 7007
	_, _ = db.Exec(`DELETE FROM agent_failed_requests WHERE workspace_id = $1`, workspace)
	mk := func(role string) *session.Session {
		s := &session.Session{WorkspaceID: workspace, Role: role}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := mk("planner"), mk("worker")
	full := FailedRequest{
		SessionID: a.ID, RootSessionID: a.ID, WorkspaceID: workspace, Role: "planner", Seq: 7, Kind: "turn", Format: "anthropic", ProviderID: 5, Model: "m",
		URL: "https://api.example.com/v1/messages", HTTPStatus: 400, RequestID: "req_1", Cause: "invalid_request", Error: "bad\x00 request",
		Attempts:       json.RawMessage(`[{"at":"2026-11-03T00:00:00Z","ms":12,"status":400,"error":"bad\u0000"}]`),
		RequestHeaders: map[string]string{"Anthropic-Version": "2023-06-01"}, RequestBody: `{"messages":[1,2]}`, MessagesOmitted: 3,
		ResponseHeaders: map[string]string{"Request-Id": "req_1"}, ResponseBody: "tail \xe4\xb8", ResponseSize: 99,
	}
	if err := st.RecordFailedRequest(ctx, full); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFailedRequest(ctx, FailedRequest{SessionID: b.ID, RootSessionID: a.ID, WorkspaceID: workspace, Role: "worker", Seq: 3,
		Kind: "compaction", Format: "openai", Model: "m2", Cause: "server", Error: "503"}); err != nil {
		t.Fatal(err)
	}

	list, err := st.FailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].SessionID != b.ID || list[1].SessionID != a.ID {
		t.Fatalf("新的在前: %+v", list)
	}
	got := list[1]
	if got.ProviderID != 5 || list[0].ProviderID != 0 {
		t.Fatalf("供应商 id 随行记下, 没给的是 0: %d, %d", got.ProviderID, list[0].ProviderID)
	}
	if got.RequestBody != "" || got.RequestHeaders != nil || got.RequestSize != len(full.RequestBody) || got.Seq != 7 || strings.ContainsRune(got.Error, 0) {
		t.Fatalf("列表不带原文, 带请求体大小; 错误文本清洗过: %+v", got)
	}
	if list[0].Kind != "compaction" || string(list[0].Attempts) != "[]" {
		t.Fatalf("种类与空的尝试: %+v", list[0])
	}
	if only, _ := st.FailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace, Role: "worker"}); len(only) != 1 || only[0].SessionID != b.ID {
		t.Fatalf("按 Role 过滤: %+v", only)
	}
	if only, _ := st.FailedRequests(ctx, FailedRequestQuery{SessionID: a.ID}); len(only) != 1 || only[0].SessionID != a.ID {
		t.Fatalf("按会话过滤: %+v", only)
	}
	// 分页: 一页一条, 第二页是更早的那条; 总数不受分页影响, 跟着过滤条件走
	if page, _ := st.FailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace, Limit: 1, Offset: 1}); len(page) != 1 || page[0].SessionID != a.ID {
		t.Fatalf("第二页是更早的一条: %+v", page)
	}
	if n, err := st.CountFailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace, Limit: 1, Offset: 1}); err != nil || n != 2 {
		t.Fatalf("总数不受分页影响: %d %v", n, err)
	}
	if n, _ := st.CountFailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace, Role: "worker"}); n != 1 {
		t.Fatalf("总数跟着过滤条件: %d", n)
	}

	one, err := st.FailedRequest(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if one.ProviderID != 5 || one.RequestBody != full.RequestBody || one.RequestHeaders["Anthropic-Version"] != "2023-06-01" || one.ResponseHeaders["Request-Id"] != "req_1" ||
		one.MessagesOmitted != 3 || one.ResponseSize != 99 || !strings.HasPrefix(one.ResponseBody, "tail ") || !strings.HasSuffix(one.ResponseBody, "\ufffd") {
		t.Fatalf("取一条带原文, 半个字换成替换字符: %+v", one)
	}
	if _, err := st.FailedRequest(ctx, -1); err != ErrNotFound {
		t.Fatalf("不存在: %v", err)
	}

	// 过了保留期的: 下一次写入时删掉
	if _, err := db.Exec(`UPDATE agent_failed_requests SET created_at = now() - interval '31 days' WHERE id = $1`, got.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFailedRequest(ctx, FailedRequest{SessionID: b.ID, RootSessionID: a.ID, WorkspaceID: workspace, Role: "worker", Error: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FailedRequest(ctx, got.ID); err != ErrNotFound {
		t.Fatalf("过期的删掉: %v", err)
	}
	// 一周前起的范围不含更早的
	if _, err := db.Exec(`UPDATE agent_failed_requests SET created_at = now() - interval '8 days' WHERE session_id = $1 AND seq = 3`, b.ID); err != nil {
		t.Fatal(err)
	}
	if week, _ := st.FailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace, From: time.Now().Add(-7 * 24 * time.Hour)}); len(week) != 1 {
		t.Fatalf("按时间过滤: %+v", week)
	}

	// 随会话删除
	if _, err := db.Exec(`DELETE FROM agent_sessions WHERE id = $1`, b.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.FailedRequests(ctx, FailedRequestQuery{WorkspaceID: workspace}); len(left) != 0 {
		t.Fatalf("随会话删除: %+v", left)
	}
}

// 失败的归类有模型输出失控的三种: 写得进去.
func TestFailedRequestsTakeTheRunawayCauses(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 7008, Role: "worker"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, cause := range []string{"output_limit", "tool_input_limit", "repetition"} {
		err := st.RecordFailedRequest(ctx, FailedRequest{SessionID: s.ID, RootSessionID: s.ID, WorkspaceID: 7008, Role: "worker", Cause: cause, Error: "x"})
		if err != nil {
			t.Fatalf("%s 写得进去: %v", cause, err)
		}
	}
}

// 适配器归类产出的每一种失败归因 (loop.FailureCauses) 都写得进去, 含请求超出上下文窗口的 context_window.
func TestFailedRequestsTakeEveryClassifiedCause(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 7009, Role: "worker"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(loop.FailureCauses, "context_window") {
		t.Fatalf("归因里要有 context_window: %v", loop.FailureCauses)
	}
	for i, cause := range loop.FailureCauses {
		err := st.RecordFailedRequest(ctx, FailedRequest{SessionID: s.ID, RootSessionID: s.ID, WorkspaceID: 7009, Role: "worker", Seq: i + 1, Cause: cause, Error: "x"})
		if err != nil {
			t.Fatalf("%s 写得进去: %v", cause, err)
		}
	}
}
