// Package home 管理运行时目录, 实例锁与持久化密钥 (secret.json).
package home

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Secrets 保存签名密钥与供应商 API Key 加密主密钥, 存于运行时目录 secret.json (0600).
type Secrets struct {
	AuthSecret string `json:"auth_secret"`
	// AgentSecretKey 为显式配置的加密主密钥 (AGENT_SECRET_KEY), 为空时由 AuthSecret 派生.
	AgentSecretKey string `json:"agent_secret_key,omitempty"`
}

const secretFile = "secret.json"

// LoadSecrets 读取 dir/secret.json; 不存在时以 seed 创建 (AuthSecret 缺省随机生成).
// 内容不完整时直接报错, 防止轮换密钥导致已加密凭据无法解密.
func LoadSecrets(dir string, seed Secrets) (Secrets, error) {
	path := filepath.Join(dir, secretFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return createSecrets(dir, seed)
	}
	if err != nil {
		return Secrets{}, err
	}
	var s Secrets
	if err := json.Unmarshal(b, &s); err != nil || strings.TrimSpace(s.AuthSecret) == "" {
		return Secrets{}, fmt.Errorf("%s is incomplete; it needs auth_secret", path)
	}
	return s, nil
}

// createSecrets 先写完整临时文件再以硬链接原子落位 secret.json, 并发竞争时回退读取先落位的文件.
func createSecrets(dir string, s Secrets) (Secrets, error) {
	if strings.TrimSpace(s.AuthSecret) == "" {
		s.AuthSecret = randomHex(32)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Secrets{}, fmt.Errorf("create the runtime directory %s: %w", dir, err)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return Secrets{}, err
	}
	tmp, err := os.CreateTemp(dir, ".secret-*.json") // 0600
	if err != nil {
		return Secrets{}, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(b, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Secrets{}, err
	}
	if err := os.Link(tmp.Name(), filepath.Join(dir, secretFile)); errors.Is(err, fs.ErrExist) {
		return LoadSecrets(dir, s)
	} else if err != nil {
		return Secrets{}, err
	}
	return s, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
