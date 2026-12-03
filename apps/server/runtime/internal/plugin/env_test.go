package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// secrets 是宿主环境里常见的密钥类变量 (部署配置与用户 shell 里的): 都不得进到边车.
var secrets = map[string]string{
	"POSTGRES_PASSWORD":     "pg-secret",
	"OCELLUS_AUTH_SECRET":   "auth-secret",
	"OCELLUS_SECRET_KEY":    "secret-key",
	"DATABASE_URL":          "postgres://app:pg-secret@db/app",
	"OPENAI_API_KEY":        "sk-test",
	"ANTHROPIC_API_KEY":     "sk-ant-test",
	"AWS_SECRET_ACCESS_KEY": "aws-secret",
	"OCELLUS_HOME":          "/host/runtime", // 宿主自己的配置, 不是给插件的
}

// 真起一个边车: 它看到的 process.env 里没有宿主的密钥, 有宿主给它的 OCELLUS_PLUGIN_*; 声明了迁移的插件拿到迁好的 schema 的连接串.
func TestASidecarProcessSeesNoHostSecrets(t *testing.T) {
	dsn := storetest.URL(t)
	for k, v := range secrets {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"envy","entry":"index.js","protocol":8,"migrations":"migrations"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "migrations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "migrations", "00001_init.sql"), []byte("-- +goose Up\nCREATE TABLE notes (id BIGINT PRIMARY KEY);\n\n-- +goose Down\nDROP TABLE notes;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqldb.DropSchema(context.Background(), dsn, "envy") })
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input: process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, {});
  else if (r.method === 'env') reply(r.id, process.env);
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	dataRoot := t.TempDir()
	p, err := Load(context.Background(), dir, &Launch{
		Env:         map[string]string{"OCELLUS_PLUGIN_DATA_ROOT": dataRoot},
		DatabaseURL: dsn,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var seen map[string]string
	if err := p.proc.call(context.Background(), "env", nil, nil, &seen); err != nil {
		t.Fatal(err)
	}
	for k := range secrets {
		if _, leaked := seen[k]; leaked {
			t.Errorf("边车看到了宿主的 %s", k)
		}
	}
	url, err := sqldb.WithSchema(dsn, "envy")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"OCELLUS_PLUGIN_ID": "envy", "OCELLUS_PLUGIN_ROOT": p.dir, "OCELLUS_PLUGIN_DATA_ROOT": dataRoot,
		"OCELLUS_PLUGIN_DATA_DIR": filepath.Join(dataRoot, "envy"), "OCELLUS_PLUGIN_DATABASE_URL": url,
	}
	for k, v := range want {
		if seen[k] != v {
			t.Errorf("%s = %q, 想要 %q", k, seen[k], v)
		}
	}
	if seen["PATH"] == "" {
		t.Error("边车要有 PATH")
	}
}
