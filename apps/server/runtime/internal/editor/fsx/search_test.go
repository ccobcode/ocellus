package fsx

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tree 在一个临时目录里按 路径 -> 内容 建文件, 返回它的 Root.
func tree(t *testing.T, files map[string]string) *Root {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// searched 跑 Glob, Grep 与 Find, 各自返回找到的路径 (排好序): Glob 用 pattern, Grep 搜 "needle", Find 列全部 (只在 rel 为空时).
func searched(t *testing.T, root *Root, pattern, rel string, gitignore bool) (globbed, grepped, found []string) {
	t.Helper()
	files, _, err := root.Glob(bg, pattern, rel, gitignore)
	if err != nil {
		t.Fatalf("glob %q in %q: %v", pattern, rel, err)
	}
	for _, f := range files {
		globbed = append(globbed, f.Path)
	}
	hits, _, err := grepHits(root, bg, "needle", rel, "", gitignore)
	if err != nil {
		t.Fatalf("grep in %q: %v", rel, err)
	}
	for _, h := range hits {
		grepped = append(grepped, h.Path)
	}
	if rel == "" {
		items, err := root.Find(bg, "", 0, gitignore)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			found = append(found, it.Path)
		}
	}
	slices.Sort(globbed)
	slices.Sort(grepped)
	slices.Sort(found)
	return globbed, grepped, found
}

func sameList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Glob 与 Grep 的 glob 同 ripgrep 的 -g: 不含 / 按文件名在任何深度匹配, 含 / 按相对搜索起点的路径匹配; {a,b} 可用; 不合法的模式报错.
func TestGlobPatternsFollowDoublestarSemantics(t *testing.T) {
	root := tree(t, map[string]string{
		"README.md":       "needle",
		"src/a.ts":        "needle",
		"src/a.tsx":       "needle",
		"src/x/b.ts":      "needle",
		"src/x/README.md": "needle",
		"lib/c.ts":        "needle",
	})
	glob := func(pattern, rel string) []string {
		t.Helper()
		files, _, err := root.Glob(bg, pattern, rel, false)
		if err != nil {
			t.Fatalf("glob %q: %v", pattern, err)
		}
		var out []string
		for _, f := range files {
			out = append(out, f.Path)
		}
		slices.Sort(out)
		return out
	}
	sameList(t, "*.ts 按文件名在任何深度", glob("*.ts", ""), "lib/c.ts", "src/a.ts", "src/x/b.ts")
	sameList(t, "{a,b} 任选其一", glob("*.{ts,tsx}", ""), "lib/c.ts", "src/a.ts", "src/a.tsx", "src/x/b.ts")
	sameList(t, "src/**/*.ts 按路径, ** 含零层", glob("src/**/*.ts", ""), "src/a.ts", "src/x/b.ts")
	sameList(t, "src/*.ts 只命中下一层", glob("src/*.ts", ""), "src/a.ts")
	sameList(t, "开头的 / 从起点算", glob("/*.md", ""), "README.md")
	sameList(t, "不含 / 的 README.md 在任何深度", glob("README.md", ""), "README.md", "src/x/README.md")
	sameList(t, "含 / 的模式相对 path", glob("x/*.ts", "src"), "src/x/b.ts")
	for _, bad := range []string{"src/{a", "[", "*.ts\\"} {
		if _, _, err := root.Glob(bg, bad, "", false); err == nil || !strings.Contains(err.Error(), "glob") {
			t.Errorf("不合法的模式 %q 应报错: %v", bad, err)
		}
	}

	grep := func(glob string) []string {
		t.Helper()
		hits, _, err := grepHits(root, bg, "needle", "", glob, false)
		if err != nil {
			t.Fatalf("grep glob %q: %v", glob, err)
		}
		var out []string
		for _, h := range hits {
			out = append(out, h.Path)
		}
		slices.Sort(out)
		return out
	}
	sameList(t, "Grep 的 glob 含 / 时按路径", grep("src/**/*.ts"), "src/a.ts", "src/x/b.ts")
	sameList(t, "Grep 的 glob 用 {a,b}", grep("*.{md,tsx}"), "README.md", "src/a.tsx", "src/x/README.md")
	if _, _, err := grepHits(root, bg, "needle", "", "src/{a", false); err == nil || !strings.Contains(err.Error(), "glob") {
		t.Errorf("Grep 的 glob 不合法应报错: %v", err)
	}
}

// Glob, Grep 与 Find 跳过 VS Code 缺省排除的名字 (任何深度); 显式指到被排除的目录里时照常搜它, 再往下的仍跳过.
func TestSearchSkipsDefaultExcludesUnlessTheBaseIsInside(t *testing.T) {
	root := tree(t, map[string]string{
		"src/app.js":                           "needle",
		"node_modules/pkg/index.js":            "needle",
		"node_modules/pkg/node_modules/dep.js": "needle",
		"src/node_modules/x.js":                "needle",
		"bower_components/b.js":                "needle",
		".hg/h.js":                             "needle",
		".svn/s.js":                            "needle",
		"CVS/c.js":                             "needle",
		".git/g.js":                            "needle",
		".DS_Store":                            "needle",
		"Thumbs.db":                            "needle",
	})
	globbed, grepped, found := searched(t, root, "*", "", true) // 不在仓库里: 只有缺省的排除
	sameList(t, "Glob", globbed, "src/app.js")
	sameList(t, "Grep", grepped, "src/app.js")
	sameList(t, "Find", found, "src/app.js")
	globbed, grepped, _ = searched(t, root, "*.js", "node_modules/pkg", true)
	sameList(t, "Glob 显式指到 node_modules 里", globbed, "node_modules/pkg/index.js")
	sameList(t, "Grep 显式指到 node_modules 里", grepped, "node_modules/pkg/index.js")
}

// 在 git 仓库里, Glob, Grep 与 Find 跳过被忽略的文件 (取 git 自己的判断, 跟踪着的不算被忽略); 显式指到被忽略的目录里时照常搜它.
func TestSearchSkipsGitIgnoredPaths(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := tree(t, map[string]string{
		".gitignore":    "dist/\n*.log\nsrc/gen.js\n",
		"src/a.js":      "needle",
		"src/gen.js":    "needle",
		"dist/out.js":   "needle",
		"dist/sub/x.js": "needle",
		"app.log":       "needle",
		"tracked.log":   "needle",
	})
	if err := exec.Command("git", "-C", root.Dir, "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", root.Dir, "add", "-f", "tracked.log").Run(); err != nil {
		t.Fatal(err)
	}
	globbed, grepped, found := searched(t, root, "*", "", true)
	sameList(t, "Glob", globbed, ".gitignore", "src/a.js", "tracked.log")
	sameList(t, "Grep", grepped, "src/a.js", "tracked.log")
	sameList(t, "Find", found, ".gitignore", "src/a.js", "tracked.log")
	globbed, grepped, _ = searched(t, root, "*.js", "src", true)
	sameList(t, "Glob 从子目录起", globbed, "src/a.js")
	sameList(t, "Grep 从子目录起", grepped, "src/a.js")
	globbed, grepped, _ = searched(t, root, "*.js", "dist", true)
	sameList(t, "Glob 显式指到被忽略的 dist", globbed, "dist/out.js", "dist/sub/x.js")
	sameList(t, "Grep 显式指到被忽略的 dist", grepped, "dist/out.js", "dist/sub/x.js")
	globbed, grepped, _ = searched(t, root, "*.js", "dist/sub", true)
	sameList(t, "Glob 显式指到被忽略的目录更深处", globbed, "dist/sub/x.js")
	sameList(t, "Grep 显式指到被忽略的目录更深处", grepped, "dist/sub/x.js")
}

// Grep 不搜二进制文件 (开头一段里有 NUL); 单独指到二进制文件时说明没有搜.
func TestGrepSkipsBinaryFiles(t *testing.T) {
	root := tree(t, map[string]string{
		"text.txt": "needle\n",
		"bin.dat":  "needle\x00\x01\x02\n",
	})
	hits, _, err := grepHits(root, bg, "needle", "", "", false)
	if err != nil || len(hits) != 1 || hits[0].Path != "text.txt" {
		t.Fatalf("grep = %+v, %v", hits, err)
	}
	hits, notice, err := grepHits(root, bg, "needle", "bin.dat", "", false)
	if err != nil || len(hits) != 0 || !strings.Contains(notice, "binary") {
		t.Fatalf("单独的二进制文件: %+v, notice=%q, %v", hits, notice, err)
	}
}

// 一行很长 (超过 1MB) 也照常往后搜, 长行截断到 grepColumns 个字 (含截断标记).
func TestGrepReadsPastAVeryLongLine(t *testing.T) {
	long := "needle before\n" + strings.Repeat("a", 1<<20+10) + "needle\nneedle after\n"
	root := tree(t, map[string]string{"sub/long.txt": long, "ok.txt": "needle\n"})
	hits, notice, err := grepHits(root, bg, "needle", "", "", false)
	if err != nil || notice != "" {
		t.Fatal(notice, err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, fmt.Sprintf("%s:%d:%d", h.Path, h.Line, len([]rune(h.Text))))
	}
	sameList(t, "命中", got, "ok.txt:1:6", "sub/long.txt:1:13", fmt.Sprintf("sub/long.txt:2:%d", grepColumns), "sub/long.txt:3:12")
}

// grepCase 是 Grep 的一种选项与它在固定的一组文件上应有的结果.
type grepCase struct {
	name string
	o    GrepOptions
	want string // 每个文件一行: 路径, 命中行数, 再是收集到的行 (命中行写 行号:内容, 上下文行写 行号-内容)
}

// Grep 的选项: 只数行数与收集命中行, 上下文行, 不分大小写, 跨行匹配, 只给命中的部分, glob.
func TestGrepOptions(t *testing.T) {
	root := tree(t, map[string]string{
		"a.go":       "package a\n\nfunc Alpha() {\n\treturn\n}\n\nfunc beta() {}\n",
		"b.txt":      "one\nTwo\nthree\nfour\nfive\nsix\nseven two\n",
		"sub/c.go":   "package sub\n// FUNC upper\n",
		"crlf.txt":   "two\r\n",
		"binary.bin": "func\x00two",
	})
	for _, c := range []grepCase{
		{"files with matches", GrepOptions{Pattern: "func"}, "a.go 2"},
		{"lines", GrepOptions{Pattern: "func", Lines: true}, "a.go 2 3:func Alpha() { 7:func beta() {}"},
		{"ignore case", GrepOptions{Pattern: "func", IgnoreCase: true}, "a.go 2\nsub/c.go 1"},
		{"glob", GrepOptions{Pattern: "(?i)two", Globs: []string{"*.txt"}, Lines: true}, "b.txt 2 2:Two 7:seven two\ncrlf.txt 1 1:two"},
		{"several globs must all match", GrepOptions{Pattern: "package", Globs: []string{"*.go", "sub/**"}}, "sub/c.go 1"},
		{"context", GrepOptions{Pattern: "^four$", Lines: true, Before: 1, After: 2}, "b.txt 1 3-three 4:four 5-five 6-six"},
		{"overlapping context", GrepOptions{Pattern: "^(three|five)$", Lines: true, Before: 1, After: 1}, "b.txt 2 2-Two 3:three 4-four 5:five 6-six"},
		{"context at the edges", GrepOptions{Pattern: "one|seven", Lines: true, Before: 3, After: 3}, "b.txt 2 1:one 2-Two 3-three 4-four 5-five 6-six 7:seven two"},
		{"only matching", GrepOptions{Pattern: "t[a-z]+", Lines: true, OnlyMatching: true, Globs: []string{"b.txt"}}, "b.txt 2 3:three 7:two"},
		{"multiline", GrepOptions{Pattern: `Alpha\(\) \{\s+return`, Multiline: true, Lines: true}, "a.go 2 3:func Alpha() { 4:\treturn"},
		{"multiline dot matches newline", GrepOptions{Pattern: `beta.*\}$`, Multiline: true}, "a.go 1"},
		{"multiline anchors match lines", GrepOptions{Pattern: `^five\nsix$`, Multiline: true, Lines: true, OnlyMatching: true}, "b.txt 2 5:five 6:six"},
		{"without multiline a pattern stays on one line", GrepOptions{Pattern: `five\nsix`}, ""},
		{"no match", GrepOptions{Pattern: "nothing"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			files, notice, err := root.Grep(bg, c.o)
			if err != nil || notice != "" {
				t.Fatal(notice, err)
			}
			var got []string
			for _, f := range files {
				row := fmt.Sprintf("%s %d", f.Path, f.Matches)
				for _, l := range f.Lines {
					sep := "-"
					if l.Match {
						sep = ":"
					}
					row += fmt.Sprintf(" %d%s%s", l.Line, sep, l.Text)
				}
				got = append(got, row)
			}
			if strings.Join(got, "\n") != c.want {
				t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), c.want)
			}
		})
	}
}
