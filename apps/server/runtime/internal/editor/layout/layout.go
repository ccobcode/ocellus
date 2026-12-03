// Package layout 定义工作空间数据目录 (workspaces/<id>/) 的子目录约定; 沙箱内同时挂载至宿主机同路径与 /root/.ocellus.
package layout

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const RootDir = "workspaces"

// 工作空间数据目录相对子路径 (使用 / 分隔).
const (
	Files        = "files"           // 默认托管工作目录
	Memory       = "memory"          // 工作空间记忆, 索引为 MemoryIndex
	Skills       = "skills"          // 工作空间 Skill (含工作团队预置)
	MCP          = "mcp"             // MCP 工具结果文件
	Shells       = "shells"          // 后台命令输出
	Fetch        = "fetch"           // 网页抓取结果
	Uploads      = "uploads"         // 会话附件
	Media        = "media"           // 图片与 PDF 内容哈希冻结快照
	Checkpoints  = "checkpoints.git" // 影子 git 检查点仓库 (沙箱内只读)
	SkillsSeeded = "skills-seeded"   // 工作团队 Skill 预置标记
)

// ContainerDir 为工作空间数据目录在沙箱容器内的固定挂载点.
const ContainerDir = "/root/.ocellus"

// MemoryIndex 为记忆目录索引文件名, 初始化时预置空文件便于首轮定位.
const MemoryIndex = "MEMORY.md"

//go:embed workspace.gitignore
var workspaceGitignore string

// EnsureLayout 初始化工作空间数据目录并返回是否首次创建; managed 为真时一并创建 files/ 与 .gitignore, 已有文件保持原样.
func EnsureLayout(dir string, managed bool) (bool, error) {
	_, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	fresh := err != nil
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	names := []string{Memory, Skills, MCP, Shells, Fetch, Uploads, Media}
	if managed {
		names = append(names, Files)
	}
	for _, name := range names {
		if err := root.MkdirAll(filepath.FromSlash(name), 0o755); err != nil {
			return false, fmt.Errorf("initialize the workspace directory %s: %w", name, err)
		}
	}
	if err := SeedFile(root, filepath.Join(Memory, MemoryIndex), ""); err != nil {
		return false, err
	}
	if managed {
		if err := SeedFile(root, filepath.Join(Files, ".gitignore"), workspaceGitignore); err != nil {
			return false, err
		}
	}
	return fresh, nil
}

// SeedFile 在文件缺失时以 O_EXCL 原子创建初始文件.
func SeedFile(root *os.Root, name, content string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
