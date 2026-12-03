package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/changes"
)

// 兄弟持久化包经 ExecContext 与 QueryRowContext 改了登记过的表里的行, 提交之后观察者收到对应的事实 (同一个对象合成一条);
// 回滚的事务不报; 连接池上的写当场报; 一行也没改的写 (含 RETURNING 没返回行的), 只读的语句与没登记的表都不报.
func TestRowsChangedInReportedTablesBecomeFactsOnCommit(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	ReportTables(map[string]changes.Fact{"agent_settings": {Topic: "test", What: []string{"settings"}}})
	t.Cleanup(func() { tableFacts.Delete("agent_settings") })
	var got [][]changes.Fact
	st.Observe(func(c Commit) { got = append(got, c.Facts) })
	const touch = `INSERT INTO agent_settings (id, value) VALUES (1, '{}') ON CONFLICT (id) DO UPDATE SET updated_at = now()`

	err := st.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.ExecContext(ctx, touch); err != nil {
			return err
		}
		var id int
		if err := tx.QueryRowContext(ctx, touch+` RETURNING id`).Scan(&id); err != nil {
			return err
		}
		var n int
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_settings`).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0]) != 1 || got[0][0].Topic != "test" || got[0][0].What[0] != "settings" {
		t.Fatalf("one merged fact after commit: %+v", got)
	}

	got = nil
	boom := errors.New("boom")
	_ = st.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.ExecContext(ctx, touch); err != nil {
			return err
		}
		return boom
	})
	if len(got) != 0 {
		t.Fatalf("a rolled back transaction reported facts: %+v", got)
	}

	if _, err := st.ExecContext(ctx, touch); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("a pool write reports at once: %+v", got)
	}

	got = nil
	if _, err := st.ExecContext(ctx, `UPDATE agent_settings SET updated_at = now() WHERE false`); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := st.QueryRowContext(ctx, `UPDATE agent_settings SET updated_at = now() WHERE false RETURNING id`).Scan(&id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a RETURNING write that changed nothing returns no row: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("writes that changed no rows reported facts: %+v", got)
	}

	if _, err := st.ExecContext(ctx, `INSERT INTO agent_preferences (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET updated_at = now()`); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("an unregistered table reported facts: %+v", got)
	}
}
