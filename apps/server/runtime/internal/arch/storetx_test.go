package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// store 只在事务里有意义的写法 (会话的阶段迁移, 状态重算, 入队标记, 后台 shell 的状态) 只在事务句柄 store.Tx 上, 由 InTx 交出:
// store 之外的包 (含测试) 不得自己拼一个 Tx 把连接池上的 Store 包进去, 否则这些写法又能在事务之外调用.
var txLiteral = regexp.MustCompile(`\bstore\.Tx\s*\{`)

func TestOnlyInTxHandsOutAStoreTransaction(t *testing.T) {
	root := filepath.Join("..", "..", "internal")
	storeDir := filepath.Join(root, "agent", "store")
	self := filepath.Join(root, "arch", "storetx_test.go")
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == storeDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || path == self {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		for i, line := range strings.Split(string(b), "\n") {
			if txLiteral.MatchString(line) {
				t.Errorf("%s:%d: 不得自己构造 store.Tx, 事务句柄只由 Store.InTx 交出", filepath.ToSlash(path), i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 200 {
		t.Fatalf("只扫到 %d 个文件: 扫描根或目录布局变了, 守卫没有生效", scanned)
	}
	for _, bad := range []string{`tx := &store.Tx{Store: st}`, `f(store.Tx{st})`} {
		if !txLiteral.MatchString(bad) {
			t.Errorf("守卫没认出 %q", bad)
		}
	}
	if txLiteral.MatchString(`func(tx *store.Tx) error {`) {
		t.Error("守卫误伤了回调的签名")
	}
}
