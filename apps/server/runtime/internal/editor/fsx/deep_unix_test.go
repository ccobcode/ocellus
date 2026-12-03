//go:build unix

package fsx

import (
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// mkDeepFast 在 dir 下建 levels 层嵌套目录: 全程 mkdirat + openat 相对上一层的句柄, 每层成本固定 (用 os.Root 逐层打开, 建 2000 层要十几秒).
func mkDeepFast(t *testing.T, dir string, levels int) {
	t.Helper()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < levels; i++ {
		if err := unix.Mkdirat(fd, "d", 0o755); err != nil {
			unix.Close(fd)
			t.Fatalf("第 %d 层: %v", i, err)
		}
		next, err := unix.Openat(fd, "d", unix.O_RDONLY|unix.O_DIRECTORY, 0)
		unix.Close(fd)
		if err != nil {
			t.Fatal(err)
		}
		fd = next
	}
	leaf, err := unix.Openat(fd, "bottom.txt", unix.O_WRONLY|unix.O_CREAT, 0o644)
	if err == nil {
		_, _ = unix.Write(leaf, []byte("needle\n"))
		unix.Close(leaf)
	}
	unix.Close(fd)
}

// 2000 层深的空目录: 每次打开都从根逐级解析的话是平方级, 500 层 Grep 就要 5 秒, 1000 层 39 秒, 2000 层要几分钟 ——
// 逐层持有句柄往下打开, 并且在层数上限处截断 (结果里说明), 30 秒内返回.
func TestA2000LevelTreeReturnsQuicklyAndSaysItWasTruncated(t *testing.T) {
	if testing.Short() {
		t.Skip("建 2000 层目录本身要十几秒 (macOS 文件系统的开销, 与遍历无关), -short 跳过")
	}
	root := newRoot(t)
	mkDeepFast(t, root.Dir, 2000)
	within(t, walkLimit, "Grep 2000 层深的目录", func() {
		hits, notice, err := grepHits(root, bg, "needle", "", "", false)
		if err != nil || len(hits) != 0 || !strings.Contains(notice, "nest deeper than") {
			t.Errorf("grep = %+v, %q, %v", hits, notice, err)
		}
	})
	within(t, walkLimit, "Glob 2000 层深的目录", func() {
		_, notice, err := root.Glob(bg, "*.txt", "", false)
		if err != nil || !strings.Contains(notice, "nest deeper than") {
			t.Errorf("glob notice = %q, %v", notice, err)
		}
	})
	within(t, walkLimit, "全量 Glob 2000 层深的目录", func() {
		_, notice, err := root.Glob(bg, "*", "", false)
		if err != nil || !strings.Contains(notice, "nest deeper than") {
			t.Errorf("glob notice = %q, %v", notice, err)
		}
	})
	// 上限放开到比树还深: 线性成本, 2000 层也在 30 秒内走完 (要防的是平方级退化), 底下的文件搜得到 (没有平方增长).
	setLimits(t, MaxScanDirs, 2500)
	within(t, walkLimit, "放开上限后 Grep 2000 层深的目录", func() {
		hits, notice, err := grepHits(root, bg, "needle", "", "", false)
		if err != nil || notice != "" || len(hits) != 1 {
			t.Errorf("grep = %+v, %q, %v", hits, notice, err)
		}
	})
}
