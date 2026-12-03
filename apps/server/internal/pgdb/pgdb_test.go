package pgdb

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 库里有与登录用户同名的 schema (默认 search_path 里的 "$user") 时, Ocellus 的连接仍然只看 public.
func TestOpenPinsTheSearchPathToPublic(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	if err := c.QueryRow(ctx, `SELECT current_user`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{user}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	_ = c.Close(ctx)

	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil || schema != "public" {
		t.Fatalf("current_schema() = %q (%v), want public", schema, err)
	}
}

func TestOrderSortsByAKnownColumnOrFallsBackToID(t *testing.T) {
	keys := map[string]string{"updated_at": "c.updated_at"}
	for sort, want := range map[string]string{
		"":            "c.id DESC",
		"updated_at":  "c.updated_at ASC NULLS LAST, c.id DESC",
		"-updated_at": "c.updated_at DESC NULLS LAST, c.id DESC",
		"password":    "c.id DESC",
		"-":           "c.id DESC",
	} {
		if got := Order(sort, keys, "c.id"); got != want {
			t.Errorf("Order(%q) = %q, want %q", sort, got, want)
		}
	}
}
