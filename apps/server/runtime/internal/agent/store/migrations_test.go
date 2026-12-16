package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// agentTables 是基线建出的全部 Agent 表 (版本表除外).
var agentTables = []string{
	"agent_bug_reports", "agent_checkpoints",
	"agent_events", "agent_failed_requests", "agent_inputs",
	"agent_mcp_servers", "agent_messages", "agent_preferences", "agent_providers", "agent_rounds", "agent_schedules",
	"agent_sessions", "agent_settings", "agent_shells", "agent_steps",
	"agent_team_sends", "agent_team_sessions", "agent_teams", "agent_timers", "agent_tool_calls", "agent_usage",
	"agent_user_questions", "agent_workspaces",
}

// 迁移建出全部 Agent 表; 完整回滚后一张不剩, 可以重新建库.
func TestBaselineCreatesTheAgentTables(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if _, err := Open(ctx, db); err != nil {
		t.Fatal(err)
	}
	tables := func() []string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT table_name::text FROM information_schema.tables
WHERE table_schema = current_schema() AND table_name LIKE 'agent\_%' AND table_name <> 'agent_goose_version' ORDER BY table_name`)
		got, err := Collect([]string{}, rows, err, ScanValue[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := slices.Sorted(slices.Values(agentTables))
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("tables after migrating up:\n got %v\nwant %v", got, want)
	}
	sub, err := fsSub()
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub, goose.WithTableName(versionTable))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if got := tables(); len(got) != 0 {
		t.Fatalf("tables left after rolling back: %v", got)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("tables after rebuilding:\n got %v\nwant %v", got, want)
	}
}

// 升到 00008 (模型优先级) 时, 库里已有 models 为 JSON null 的供应商 (旧版缺省 models 时这样存) 照常迁移: 默认模型进优先级首项, is_default 删掉.
func TestModelPriorityMigrationAcceptsProvidersSavedWithNullModels(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	sub, err := fsSub()
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub, goose.WithTableName(versionTable))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 7); err != nil {
		t.Fatal(err)
	}
	var nullID, mainID int64
	if err := db.QueryRow(`INSERT INTO agent_providers (name, kind, models) VALUES ('empty', 'openai', 'null') RETURNING id`).Scan(&nullID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO agent_providers (name, kind, models) VALUES ('main', 'openai', '[{"id":"m1","name":"M","is_default":true}]') RETURNING id`).Scan(&mainID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agent_settings (id, value) VALUES (1, '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("升级: %v", err)
	}
	var first string
	if err := db.QueryRow(`SELECT value -> 'model_priority' ->> 0 FROM agent_settings`).Scan(&first); err != nil || first != ModelRef(mainID, "m1") {
		t.Fatalf("优先级首项: %q (%v)", first, err)
	}
	var empty, main string
	if err := db.QueryRow(`SELECT models::text FROM agent_providers WHERE id = $1`, nullID).Scan(&empty); err != nil || empty != "[]" {
		t.Fatalf("没有模型的供应商规整为空数组: %q (%v)", empty, err)
	}
	if err := db.QueryRow(`SELECT models::text FROM agent_providers WHERE id = $1`, mainID).Scan(&main); err != nil || strings.Contains(main, "is_default") {
		t.Fatalf("is_default 删掉: %q (%v)", main, err)
	}
}
