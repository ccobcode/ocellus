package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// reservedSchemas 为宿主保留的 schema, 禁止插件声明使用.
var reservedSchemas = []string{"public", sqldb.RuntimeSchema, "information_schema"}

func schemaOf(id string) string { return strings.ReplaceAll(id, "-", "_") }

// migrateDatabase 执行插件独立 schema 的迁移并返回固定 search_path 的连接串.
func migrateDatabase(ctx context.Context, cfg Config, dir string, launch *Launch) (string, error) {
	if launch == nil || launch.DatabaseURL == "" {
		return "", fmt.Errorf("plugin %s declares migrations, but the host has no database", cfg.ID)
	}
	schema := schemaOf(cfg.ID)
	if slices.Contains(reservedSchemas, schema) {
		return "", fmt.Errorf("plugin %s declares migrations, but its schema %s is reserved by the host", cfg.ID, schema)
	}
	migrations := filepath.Join(dir, cfg.Migrations)
	if rel, err := filepath.Rel(dir, migrations); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("plugin %s: migrations %q is outside the plugin directory", cfg.ID, cfg.Migrations)
	}
	db, err := sqldb.Open(ctx, launch.DatabaseURL, schema)
	if err != nil {
		return "", fmt.Errorf("plugin %s: %w", cfg.ID, err)
	}
	defer db.Close()
	if err := sqldb.Migrate(ctx, db, os.DirFS(migrations), "goose_db_version"); err != nil {
		return "", fmt.Errorf("plugin %s: %w", cfg.ID, err)
	}
	return sqldb.WithSchema(launch.DatabaseURL, schema)
}
