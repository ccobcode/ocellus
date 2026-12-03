package home

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// 第一次建出随机的密钥 (只有本人可读写), 之后每次读到同一份, 不论配置里给了什么.
func TestLoadSecretsCreatesOnceAndKeepsThem(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home") // 运行时目录还没建
	first, err := LoadSecrets(dir, Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(first.AuthSecret) || first.AgentSecretKey != "" {
		t.Fatalf("随机生成的密钥 = %+v", first)
	}
	info, err := os.Stat(filepath.Join(dir, "secret.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("secret.json 的权限 = %o, want 600", perm)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".secret-*")); len(left) != 0 {
		t.Errorf("临时文件没删掉: %v", left)
	}

	again, err := LoadSecrets(dir, Secrets{AuthSecret: "from-config", AgentSecretKey: "from-config"})
	if err != nil || again != first {
		t.Fatalf("第二次读到 %+v %v, want %+v", again, err, first)
	}
}

// 还没有 secret.json 时, 种子里给了的密钥照用并存下.
func TestLoadSecretsStartsFromTheSeed(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadSecrets(dir, Secrets{AuthSecret: "env-secret", AgentSecretKey: "env-agent-key"})
	if err != nil {
		t.Fatal(err)
	}
	if s.AuthSecret != "env-secret" || s.AgentSecretKey != "env-agent-key" {
		t.Fatalf("secrets = %+v", s)
	}
	b, err := os.ReadFile(filepath.Join(dir, "secret.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored Secrets
	if err := json.Unmarshal(b, &stored); err != nil || stored != s {
		t.Fatalf("存下的 = %+v %v, want %+v", stored, err, s)
	}
}

// 内容不全或不是 JSON 时拒绝, 不另生成一份盖掉它.
func TestLoadSecretsRejectsABrokenFile(t *testing.T) {
	for _, content := range []string{`{}`, `{"auth_secret": " "}`, `not json`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "secret.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSecrets(dir, Secrets{}); err == nil {
			t.Errorf("%s: 应当报错", content)
		}
		if b, _ := os.ReadFile(path); string(b) != content {
			t.Errorf("%s: 文件被改成了 %s", content, b)
		}
	}
}

// 同一个运行时目录同时只有一个进程: 锁被占着时等, 等的时候可以取消; 对方放锁之后拿得到.
func TestLockKeepsOneProcessPerHome(t *testing.T) {
	dir := t.TempDir()
	first, err := Lock(context.Background(), dir, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Lock(ctx, dir, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("锁被占着时应等到取消: %v", err)
	}
	first()
	second, err := Lock(context.Background(), dir, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("放锁之后应拿得到: %v", err)
	}
	second()
}
