package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 会话搜索 (ListFilter.Query): 标题或消息里的文字部分含有检索词的会话, 不区分大小写, 只在给的工作空间里, % 与 _ 照字面;
// 工具调用与结果里的字不算, 回收站里的不列. SearchSessions 列出的会话与 Sessions 逐条相同, 另给每段会话最近一条命中的消息, 只有标题命中的不在里面.
func TestSessionSearch(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	mk := func(ws int64, title string) int64 {
		t.Helper()
		s := &session.Session{WorkspaceID: ws, Role: "agent", Status: session.Stopped, Title: title}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	say := func(id int64, seq int, role string, parts any) {
		t.Helper()
		raw, _ := json.Marshal(parts)
		if err := st.AppendMessage(ctx, &session.Message{SessionID: id, Seq: seq, Role: role, Parts: raw}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }

	titled := mk(1, "部署说明")
	spoken := mk(1, "别的")
	say(spoken, 1, "user", text("先看一下"))
	say(spoken, 2, "assistant", text("密钥以 Agent_Key 开头"))
	say(spoken, 3, "assistant", text("第二处 ocellus_key 在这里"))
	tooled := mk(1, "工具")
	say(tooled, 1, "assistant", []map[string]any{{"type": "tool_call", "name": "Read", "input": map[string]any{"path": "ocellus_key"}}})
	percent := mk(1, "百分比")
	say(percent, 1, "user", text("完成了 100x"))
	elsewhere := mk(2, "别处")
	say(elsewhere, 1, "user", text("ocellus_key"))
	trashed := mk(1, "回收站")
	say(trashed, 1, "user", text("ocellus_key"))
	if _, err := st.db.ExecContext(ctx, `UPDATE agent_sessions SET deleted_at=now() WHERE id=$1`, trashed); err != nil {
		t.Fatal(err)
	}

	find := func(q string) []int64 {
		t.Helper()
		list, err := st.Sessions(ctx, ListFilter{WorkspaceID: 1, Query: q})
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, s := range list {
			out = append(out, s.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := find("OCELLUS_KEY"); !slices.Equal(got, []int64{spoken}) {
		t.Fatalf("文字命中, 不区分大小写, 只在这个工作空间, 不含工具调用与回收站: %v, 要 %v", got, []int64{spoken})
	}
	if got := find("部署"); !slices.Equal(got, []int64{titled}) {
		t.Fatalf("标题命中: %v", got)
	}
	if got := find("100%"); len(got) != 0 {
		t.Fatalf("%% 照字面, 不当通配: %v", got)
	}
	if n, err := st.CountSessions(ctx, ListFilter{WorkspaceID: 1, Query: "ocellus_key"}); err != nil || n != 1 {
		t.Fatalf("总数同列表: %d %v", n, err)
	}

	ids := func(list []*session.Session) []int64 {
		var out []int64
		for _, s := range list {
			out = append(out, s.ID)
		}
		return out
	}
	for _, q := range []string{"ocellus_key", "部署", "先看", "100%", "别"} {
		f := ListFilter{WorkspaceID: 1, Query: q}
		plain, err := st.Sessions(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		searched, _, err := st.SearchSessions(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(searched), ids(plain)) {
			t.Fatalf("%q: SearchSessions 与 Sessions 逐条相同: %v, %v", q, ids(searched), ids(plain))
		}
	}

	_, matches, err := st.SearchSessions(ctx, ListFilter{WorkspaceID: 1, Query: "ocellus_key"})
	if err != nil {
		t.Fatal(err)
	}
	if m := matches[spoken]; len(matches) != 1 || m.Seq != 3 || m.Role != "assistant" || m.Text != "第二处 ocellus_key 在这里" {
		t.Fatalf("取最近一条命中的消息: %+v", matches)
	}
	list, matches, err := st.SearchSessions(ctx, ListFilter{WorkspaceID: 1, Query: "部署"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(list), []int64{titled}) || len(matches) != 0 {
		t.Fatalf("只有标题命中的列出, 不带消息: %v %v", ids(list), matches)
	}
}

// 会话里的搜索 (SearchMessages): 只在这一段会话里, 文字部分含有检索词的消息, 不分大小写, 新的在前, 一条消息只出现一次;
// 工具调用里的字不算, limit 截断.
func TestSearchMessagesInOneSession(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent", Status: session.Stopped, Title: "会话"}
	other := &session.Session{WorkspaceID: 1, Role: "agent", Status: session.Stopped, Title: "别的"}
	for _, x := range []*session.Session{s, other} {
		if err := st.CreateSession(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	say := func(id int64, seq int, role string, parts any) {
		t.Helper()
		raw, _ := json.Marshal(parts)
		if err := st.AppendMessage(ctx, &session.Message{SessionID: id, Seq: seq, Role: role, Parts: raw}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(xs ...string) []map[string]any {
		out := []map[string]any{}
		for _, x := range xs {
			out = append(out, map[string]any{"type": "text", "text": x})
		}
		return out
	}
	say(s.ID, 1, "user", text("报价按含税价比较"))
	say(s.ID, 2, "assistant", text("含税价: 卓衡 ¥3.2", "另一段也写含税价"))
	say(s.ID, 3, "assistant", []map[string]any{{"type": "tool_call", "name": "Read", "input": map[string]any{"path": "含税价.csv"}}})
	say(s.ID, 4, "user", text("运费另列"))
	say(other.ID, 1, "user", text("含税价"))

	got, err := st.SearchMessages(ctx, s.ID, "含税价", 10)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int
	for _, m := range got {
		seqs = append(seqs, m.Seq)
	}
	if !slices.Equal(seqs, []int{2, 1}) || got[0].Role != "assistant" || got[0].Text != "含税价: 卓衡 ¥3.2" {
		t.Fatalf("命中 %+v", got)
	}
	if got, _ := st.SearchMessages(ctx, s.ID, "含税价", 1); len(got) != 1 || got[0].Seq != 2 {
		t.Fatalf("limit 1: %+v", got)
	}
}

// 会话搜索走 search_text 的 trigram 索引, 不逐条解析消息; 条件换了写法用不上索引时在这里失败.
func TestSessionSearchUsesTheTextIndex(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	where, args := ListFilter{Query: "ocellus_key"}.where()
	conn, err := st.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.QueryContext(ctx, `EXPLAIN SELECT id FROM agent_sessions WHERE `+where, args...)
	plan, err := Collect(nil, rows, err, ScanValue[string])
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan, "\n"); !strings.Contains(got, "agent_messages_search_idx") || strings.Contains(got, "Seq Scan on agent_messages") {
		t.Fatalf("the search does not use agent_messages_search_idx:\n%s", got)
	}
}

// 升到 00011 时库里已有文字转不出来的消息 (清洗之前写入的 U+0000): 迁移照常完成, 这条消息搜不到, 别的照常.
func TestSearchTextMigrationToleratesUndecodableMessages(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	sub, err := fsSub()
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub, goose.WithTableName(versionTable))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow(`INSERT INTO agent_sessions (workspace_id, role, title) VALUES (1, 'agent', 'old') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for seq, parts := range []string{`[{"type":"text","text":"needle\u0000"}]`, `[{"type":"text","text":"a needle"},{"type":"tool_call","text":"skip"},{"type":"text","text":"tail"}]`, `{"type":"text"}`} {
		if _, err := db.Exec(`INSERT INTO agent_messages (session_id, seq, role, parts) VALUES ($1, $2, 'user', $3)`, id, seq, parts); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(ctx, db)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	rows, err := db.Query(`SELECT COALESCE(search_text, '-') FROM agent_messages ORDER BY seq`)
	if got, err := Collect(nil, rows, err, ScanValue[string]); err != nil || !slices.Equal(got, []string{"-", "a needle\x1ftail", "-"}) {
		t.Fatalf("search_text = %q (%v)", got, err)
	}
	if got, err := st.SearchMessages(ctx, id, "needle", 10); err != nil || len(got) != 1 || got[0].Seq != 1 {
		t.Fatalf("SearchMessages = %+v (%v)", got, err)
	}
}

func TestMessageTurnsUseHumanInputOnly(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent", Status: session.Stopped}
	other := &session.Session{WorkspaceID: 1, Role: "agent", Status: session.Stopped}
	for _, item := range []*session.Session{s, other} {
		if err := st.CreateSession(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id int64, seq int, role, kind, meta, parts string) {
		t.Helper()
		if err := st.AppendMessage(ctx, &session.Message{SessionID: id, Seq: seq, Role: role, Kind: kind, Meta: json.RawMessage(meta), Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
	}
	user := `{"input":"user"}`
	add(s.ID, 0, "user", "input", user, `[{"type":"text","text":"Attachment contents"},{"type":"text","text":"First words"}]`)
	add(s.ID, 1, "assistant", "", "", `[{"type":"text","text":"Reply"}]`)
	add(s.ID, 2, "user", "input", `{"input":"automator"}`, `[{"type":"text","text":"Automation"}]`)
	add(s.ID, 3, "user", "input", `{"input":"schedule"}`, `[{"type":"text","text":"due"},{"type":"text","text":"Scheduled"}]`)
	add(s.ID, 4, "user", "synthetic", `{"input":"peer"}`, `[{"type":"text","text":"Instruction"}]`)
	add(s.ID, 5, "user", "input", user, `[{"type":"text","text":"Another turn"}]`)
	add(s.ID, 6, "user", "input", user, `[{"type":"image","path":"image.png"}]`)
	add(s.ID, 7, "system", "input", user, `[{"type":"text","text":"An instruction"}]`)
	add(s.ID, 8, "user", "input", user, `[{"type":"text","text":"skill body","origin":{"source":"skills","state":{"name":"deploy","args":"prod"}}},{"type":"text","text":"<command-name>/deploy</command-name>"}]`)
	add(other.ID, 0, "user", "input", user, `[{"type":"text","text":"Other session"}]`)
	got, err := st.MessageTurns(ctx, s.ID)
	want := []MessageTurn{{Seq: 0, Text: "First words"}, {Seq: 5, Text: "Another turn"}, {Seq: 6, Text: ""}, {Seq: 8, Text: "/deploy prod"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, %v; want %+v", got, err, want)
	}
}
