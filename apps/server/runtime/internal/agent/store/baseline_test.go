package store

import (
	"context"
	"strings"
	"testing"
)

// 数据库版本高于代码时拒绝打开, 不修改版本记录或业务数据.
func TestMigrationsRefuseANewerDatabase(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if _, err := Open(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agent_goose_version (version_id, is_applied) VALUES (99, true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, db); err == nil || !strings.Contains(err.Error(), "newer than the latest migration") {
		t.Fatalf("应拒绝打开比代码新的库: %v", err)
	}
	var version int
	if err := db.QueryRow(`SELECT max(version_id) FROM agent_goose_version`).Scan(&version); err != nil || version != 99 {
		t.Fatalf("拒绝时不改变版本: %d (%v)", version, err)
	}
}
