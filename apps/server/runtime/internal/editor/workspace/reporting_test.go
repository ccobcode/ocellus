package workspace

import (
	"context"
	"slices"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 经工作空间的文件操作写, 新建, 移动, 删除成功之后报这个工作空间的文件变了; 读与失败的写不报.
func TestFileWritesReportTheWorkspace(t *testing.T) {
	p, _ := providerWithWorkspaceDir(t, sandbox.ModeLocal, "")
	var got []int64
	p.Changed = func(id int64) { got = append(got, id) }
	fs, err := p.Files(context.Background(), 7, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fs.ReadAll("note.txt"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("reading reported a change: %v", got)
	}
	for _, step := range []func() error{
		func() error { return fs.Write("a.txt", "hi") },
		func() error { return fs.Mkdir("d") },
		func() error { return fs.Move("a.txt", "d/a.txt") },
		func() error { return fs.Delete("d/a.txt") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(got, []int64{7, 7, 7, 7}) {
		t.Fatalf("each write reports workspace 7: %v", got)
	}
	got = nil
	if err := fs.Move("missing.txt", "x.txt"); err == nil {
		t.Fatal("moving a missing file should fail")
	}
	if len(got) != 0 {
		t.Fatalf("a failed write reported a change: %v", got)
	}
	// 文件工具与控制台经 Reach/ReachLink 取落点再写落点的 Root, 同样要报
	at, err := fs.Reach("b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Root.Write(at.Rel, "via reach"); err != nil {
		t.Fatal(err)
	}
	link, err := fs.ReachLink("b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := link.Root.Delete(link.Rel); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int64{7, 7}) {
		t.Fatalf("writes through a reached spot report workspace 7: %v", got)
	}
}
