package home

import (
	"os"
	"path/filepath"
	"testing"
)

// 运行时目录建出来; 再来一次不动已有的.
func TestEnsureCreatesTheRuntimeDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "keep" {
		t.Fatalf("existing data changed: %q %v", data, err)
	}
}
