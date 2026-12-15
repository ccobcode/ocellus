package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// errorKeyLiterals 是后端写错误键的几种写法: 错误表与错误类型的 Key 字段, keyed* 构造函数, httpx.Fail 的键参数, ErrorKey 方法直接
// 返回的字面量.
var errorKeyLiterals = []*regexp.Regexp{
	regexp.MustCompile(`\bKey:\s*"([a-z][A-Za-z0-9]*(?:\.[A-Za-z0-9]+)+)"`),
	regexp.MustCompile(`\bkeyed[A-Za-z]*\(\s*"([a-z][A-Za-z0-9]*(?:\.[A-Za-z0-9]+)+)"`),
	regexp.MustCompile(`httpx\.Fail\(\s*w\s*,[^,]+,\s*"([a-z][A-Za-z0-9]*(?:\.[A-Za-z0-9]+)+)"`),
	regexp.MustCompile(`ErrorKey\(\) \(string, map\[string\]any\) \{\s*return "([a-z][A-Za-z0-9]*(?:\.[A-Za-z0-9]+)+)"`),
}

// nodeOnlyKeys 是只回答给节点程序的错误键 (节点读状态与键, 不查词表).
var nodeOnlyKeys = map[string]bool{
	"node.upgradeRequired": true,
}

// 后端 (Ocellus 领域与运行时) 交给控制台的每个错误键在英文与中文词表里都有 errors.<键> 一条: 少一条, 控制台就只能显示英文原文.
// 运行时会话流的反馈键 (feed.*) 直接作词表键.
func TestServerErrorKeysAreInBothDictionaries(t *testing.T) {
	root := filepath.Join("..", "..")
	keys := map[string]string{}
	for _, top := range []string{"internal", "cmd", "runtime"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			for _, re := range errorKeyLiterals {
				for _, m := range re.FindAllSubmatch(b, -1) {
					keys[string(m[1])] = filepath.ToSlash(rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) < 50 {
		t.Fatalf("only found %d error keys; check the scan root and the literal patterns", len(keys))
	}
	for _, lang := range []string{"en.ts", "zh-CN.ts"} {
		dict := dictionaryKeys(t, lang)
		var missing []string
		for k, file := range keys {
			entry := "errors." + k
			if strings.HasPrefix(k, "feed.") {
				entry = k
			}
			if !dict[entry] && !nodeOnlyKeys[k] {
				missing = append(missing, k+" ("+file+")")
			}
		}
		sort.Strings(missing)
		for _, m := range missing {
			t.Errorf("error key %s has no errors.* entry in any %s dictionary", m, lang)
		}
	}
}

var dictionaryKey = regexp.MustCompile(`(?m)^\s*"([^"]+)":`)

// dictionaryKeys 是控制台全部词表 (apps/web/src 下每个名为 name 的文件) 里的键.
func dictionaryKeys(t *testing.T, name string) map[string]bool {
	t.Helper()
	src := filepath.Join("..", "..", "..", "web", "src")
	out := map[string]bool{}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != name {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range dictionaryKey.FindAllSubmatch(b, -1) {
			out[string(m[1])] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 500 {
		t.Fatalf("only read %d %s dictionary keys under %s", len(out), name, src)
	}
	return out
}
