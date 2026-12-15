package workspace

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

const instructionBudget = 32 << 10

// 从最近的 Git 根到工作目录, 每层读取 AGENTS.md; 无 Git 根或 bounded 时只读工作目录.
func instructionDirs(dir string, bounded bool) []string {
	dir = filepath.Clean(dir)
	if bounded {
		return []string{dir}
	}
	root := dir
	for current := dir; ; current = filepath.Dir(current) {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			root = current
			break
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	var dirs []string
	for current := dir; ; current = filepath.Dir(current) {
		dirs = append(dirs, current)
		if current == root {
			break
		}
	}
	slices.Reverse(dirs)
	return dirs
}

// projectInstructions 逐层读取 AGENTS.md (经 fsx.DirFS 隔离符号链接与特殊文件), 总量受 instructionBudget 限制;
// bounded 时不越过各路径本身向上查找.
func projectInstructions(paths []string, bounded bool) string {
	remaining := instructionBudget
	seen := map[string]bool{}
	var out strings.Builder
	for _, root := range paths {
		for _, dir := range instructionDirs(root, bounded) {
			filename := filepath.Join(dir, "AGENTS.md")
			if seen[filename] {
				continue
			}
			f, err := fsx.DirFS(dir).Open("AGENTS.md")
			if err != nil {
				continue
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				_ = f.Close()
				continue
			}
			data, err := io.ReadAll(io.LimitReader(f, int64(remaining+1)))
			_ = f.Close()
			if err != nil {
				slog.Warn("read project instructions", "file", filename, "err", err)
				continue
			}
			if strings.TrimSpace(string(data)) == "" {
				continue
			}
			seen[filename] = true
			clipped := len(data) > remaining
			if clipped {
				data = data[:remaining]
				for !utf8.Valid(data) {
					data = data[:len(data)-1]
				}
			}
			if out.Len() == 0 {
				out.WriteString("Project instruction files apply to their directory and descendants. More specific directories override their ancestors. Before editing deeper directories, check for scoped AGENTS.md files there.\n")
			}
			fmt.Fprintf(&out, "\n## %s (scope: %s)\n%s\n", filename, dir, data)
			remaining -= len(data)
			if clipped {
				out.WriteString("\n[Project instructions exceed 32 KiB; read the source files for the remaining instructions.]\n")
				return out.String()
			}
		}
	}
	return strings.TrimSpace(out.String())
}
