// Package config 定义 Agent 模块的部署配置（Config），运行设置（Settings）与个人偏好（Preferences）。
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
)

type Config struct {
	// SecretKey 为落库凭据的 32 字节对称加密主密钥。
	SecretKey []byte

	// Home 为运行时根目录；目录本身与实例锁归 runtime/internal/home，Agent 各类子目录由 agent.ensureHome 初始化。
	Home string
	// WorkspaceNetwork 控制 docker 沙箱是否联网。
	WorkspaceNetwork bool
}

func (c *Config) SkillsDir() string { return filepath.Join(c.Home, "skills") }

func (c *Config) MCPDir() string { return filepath.Join(c.Home, "mcp") }

// TrashDir 为已删除工作空间目录的回收站根目录（不自动清理）。
func (c *Config) TrashDir() string { return filepath.Join(c.Home, "trash") }

// MasterKey 返回落库凭据的 32 字节主密钥；secretKey 留空时由 authSecret 经 SHA-256 派生。
func MasterKey(authSecret, secretKey string) ([]byte, error) {
	if strings.TrimSpace(authSecret) == "" {
		return nil, fmt.Errorf("OCELLUS_AUTH_SECRET is required")
	}
	if raw := strings.TrimSpace(secretKey); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("AGENT_SECRET_KEY must decode to 32 bytes: %v", err)
		}
		return key, nil
	}
	h := sha256.Sum256([]byte("ocellus:agent:key:" + authSecret))
	return h[:], nil
}

// Load 从宿主部署参数构造 Config。
func Load(authSecret, secretKey, home string, workspaceNetwork bool) (*Config, error) {
	key, err := MasterKey(authSecret, secretKey)
	if err != nil {
		return nil, err
	}
	c := &Config{
		SecretKey:        key,
		Home:             home,
		WorkspaceNetwork: workspaceNetwork,
	}
	return c, nil
}
