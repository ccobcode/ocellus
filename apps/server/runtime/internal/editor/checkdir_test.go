package editor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 选作工作目录的路径不能和运行时目录重叠: 运行时目录本身, 包含它的 (主目录这类), 落在它里面的都拒绝, 别处的照常.
func TestAChosenDirectoryMustNotOverlapTheRuntimeDirectory(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime := filepath.Join(home, ".ocellus")
	project := filepath.Join(home, "project")
	inside := filepath.Join(runtime, "workspaces", "3", "files")
	for _, dir := range []string{inside, project} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := &Module{Workspaces: &workspace.Provider{Root: filepath.Join(runtime, "workspaces")}}
	for _, dir := range []string{runtime, home, inside} {
		if _, err := m.CheckDir(dir); !errors.Is(err, workspace.ErrInvalidDirectory) {
			t.Errorf("%s overlaps the runtime directory, want refused: %v", dir, err)
		}
	}
	if got, err := m.CheckDir(project); err != nil || got != project {
		t.Fatalf("an unrelated directory is fine: %q %v", got, err)
	}
}
