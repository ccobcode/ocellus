package agent

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
)

// ensureHome 幂等初始化运行时基础目录与空全局记忆索引, 保留已有文件; 回收站目录按需创建.
func ensureHome(c *config.Config) error {
	memoryDir := filepath.Join(c.Home, memory.Dir)
	for _, dir := range []string{c.SkillsDir(), memoryDir, c.MCPDir(), filepath.Join(c.Home, layout.RootDir)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("initialize the runtime directory %s: %w", dir, err)
		}
	}
	root, err := os.OpenRoot(memoryDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return layout.SeedFile(root, memory.Index, "")
}
