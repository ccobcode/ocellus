package fstools

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// editRoot 建一个只有 files 这几个文件的工作空间.
func editRoot(t *testing.T, files map[string]string) *fsx.Root {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &fsx.Root{Dir: dir}
}

func fileBody(t *testing.T, root *fsx.Root, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func changeOf(t *testing.T, res tool.Result) change {
	t.Helper()
	var c change
	if err := json.Unmarshal(res.Display, &c); err != nil {
		t.Fatalf("Display 解不开: %s, %v", res.Display, err)
	}
	return c
}

func mustFail(t *testing.T, res tool.Result, want string) {
	t.Helper()
	if !res.IsError || !strings.Contains(res.Output, want) || res.Display != nil {
		t.Fatalf("应当报错 (含 %q), 也不带改动: %+v", want, res)
	}
}

// Edit 以文件当前内容为准, 返回回执与逐行改动.
func TestEditMatchesCurrentContent(t *testing.T) {
	root := editRoot(t, map[string]string{"a.go": "package a\n\nfunc A() {}\n"})
	ctx := context.Background()
	call(t, ctx, "Read", `{"file_path":"a.go"}`, root)
	edit := `{"file_path":"a.go","old_string":"func A() {}","new_string":"func A() int { return 1 }"}`
	res := call(t, ctx, "Edit", edit, root)
	if res.IsError || res.Output != "The file a.go has been updated successfully." {
		t.Fatalf("回执: %+v", res)
	}
	want := change{Path: "a.go", Added: 1, Removed: 1, Hunks: []hunk{{
		OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3,
		Lines: []string{" package a", " ", "-func A() {}", "+func A() int { return 1 }"},
	}}}
	if got := changeOf(t, res); !reflect.DeepEqual(got, want) {
		t.Fatalf("改动 = %+v, 要 %+v", got, want)
	}

	// 其他进程已改了这一行: 先要重新读, 读过之后旧上下文不匹配, 当前的原文可以直接改.
	if err := os.WriteFile(filepath.Join(root.Dir, "a.go"), []byte("package a\n\nfunc A() int { return 9 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.go","old_string":"return 1","new_string":"return 3"}`, root), "File has been modified since read")
	call(t, ctx, "Read", `{"file_path":"a.go"}`, root)
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.go","old_string":"return 1","new_string":"return 3"}`, root), "String to replace not found in file.\nString: return 1")
	if res := call(t, ctx, "Edit", `{"file_path":"a.go","old_string":"return 9","new_string":"return 3"}`, root); res.IsError {
		t.Fatalf("当前原文匹配时可直接修改: %+v", res)
	}
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"none.go","old_string":"a","new_string":"b"}`, root), "does not exist")
}

// Edit 的规则同 Claude Code: 原文要唯一 (或者 replace_all), 不能为空, 不能和新文本一样, 找不到就报错.
func TestEditRules(t *testing.T) {
	root := editRoot(t, map[string]string{"a.txt": "x = 1\ny = 1\n"})
	ctx := context.Background()
	call(t, ctx, "Read", `{"file_path":"a.txt"}`, root)
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"1","new_string":"2"}`, root), "Found 2 matches of the string to replace, but replace_all is false.")
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"","new_string":"2"}`, root), "old_string is empty")
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"x","new_string":"x"}`, root), "No changes to make: old_string and new_string are exactly the same.")
	mustFail(t, call(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"z","new_string":"q"}`, root), "String to replace not found in file.")
	res := call(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"1","new_string":"2","replace_all":true}`, root)
	if res.IsError || res.Output != "The file a.txt has been updated. All occurrences were successfully replaced." || fileBody(t, root, "a.txt") != "x = 2\ny = 2\n" {
		t.Fatalf("replace_all: %+v", res)
	}
}

// Write 新建时记行数, 覆盖时记逐行改动.
func TestWriteCreatesOrRewrites(t *testing.T) {
	root := editRoot(t, map[string]string{"old.txt": "one\ntwo\n"})
	ctx := context.Background()
	res := call(t, ctx, "Write", `{"file_path":"sub/new.txt","content":"a\nb\nc"}`, root)
	if res.IsError || res.Output != "File created successfully at: sub/new.txt" || !reflect.DeepEqual(changeOf(t, res), change{Path: "sub/new.txt", Created: true, Added: 3}) {
		t.Fatalf("新建: %+v", res)
	}
	if res := call(t, ctx, "Edit", `{"file_path":"sub/new.txt","old_string":"b","new_string":"B"}`, root); res.IsError {
		t.Fatalf("自己新建的可以直接改: %+v", res)
	}
	call(t, ctx, "Read", `{"file_path":"old.txt"}`, root)
	res = call(t, ctx, "Write", `{"file_path":"old.txt","content":"one\n2\n"}`, root)
	if res.IsError || res.Output != "The file old.txt has been updated successfully." || fileBody(t, root, "old.txt") != "one\n2\n" {
		t.Fatalf("重写: %+v", res)
	}
	if c := changeOf(t, res); c.Created || len(c.Hunks) != 1 || !reflect.DeepEqual(c.Hunks[0].Lines, []string{" one", "-two", "+2"}) {
		t.Fatalf("重写的改动: %+v", c)
	}
}

// 覆盖二进制文件时不生成逐行改动.
func TestWriteOverAnImage(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	root := editRoot(t, map[string]string{"a.png": png})
	ctx := context.Background()
	call(t, ctx, "Read", `{"file_path":"a.png"}`, root)
	if res := call(t, ctx, "Write", `{"file_path":"a.png","content":"x"}`, root); res.IsError || len(changeOf(t, res).Hunks) != 0 {
		t.Fatalf("二进制的旧内容不逐行比: %+v", res)
	}
}

// diffOf 的改动按行号照做一遍就把 a 变成 b, 而且步数最少 (删加的行数 = 两边行数之和减去两倍的最长公共子序列).
func TestDiffIsMinimal(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	pick := func() []string {
		out := make([]string, rng.Intn(12))
		for i := range out {
			out[i] = string(rune('a' + rng.Intn(4)))
		}
		return out
	}
	text := func(lines []string) []byte {
		if len(lines) == 0 {
			return nil
		}
		return []byte(strings.Join(lines, "\n") + "\n")
	}
	for range 3000 {
		a, b := pick(), pick()
		c := diffOf("f", text(a), text(b), false)
		var got []string
		ai := 0
		for _, h := range c.Hunks {
			if h.OldStart-1 < ai {
				t.Fatalf("%v → %v: 段的起点倒退了 %+v", a, b, c.Hunks)
			}
			got, ai = append(got, a[ai:h.OldStart-1]...), h.OldStart-1
			if h.NewStart-1 != len(got) {
				t.Fatalf("%v → %v: 新文件的起始行号不对 %+v", a, b, h)
			}
			for _, line := range h.Lines {
				switch line[0] {
				case ' ':
					if a[ai] != line[1:] {
						t.Fatalf("%v → %v: 对上的行不对 %+v", a, b, h)
					}
					got, ai = append(got, a[ai]), ai+1
				case '-':
					if a[ai] != line[1:] {
						t.Fatalf("%v → %v: 删的行不对 %+v", a, b, h)
					}
					ai++
				case '+':
					got = append(got, line[1:])
				}
			}
		}
		got = append(got, a[ai:]...)
		if !reflect.DeepEqual(append([]string{}, got...), append([]string{}, b...)) {
			t.Fatalf("%v → %v: 照做的结果不是 b: %+v", a, b, c.Hunks)
		}
		if want := len(a) + len(b) - 2*lcs(a, b); c.Added+c.Removed != want {
			t.Fatalf("%v → %v: +%d -%d, 最少 %d 步", a, b, c.Added, c.Removed, want)
		}
	}
}

func lcs(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	return dp[0][0]
}

// 改动分段: 挨得近的 (中间没变的不超过 6 行) 并成一段, 远的分开; 每段前后各带 3 行, 行号从 1 起.
func TestHunksKeepThreeLinesOfContext(t *testing.T) {
	var old []string
	for i := 1; i <= 30; i++ {
		old = append(old, "l"+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	next := append([]string{}, old...)
	next[4] = "X"  // 第 5 行
	next[10] = "Y" // 第 11 行: 和第 5 行之间 5 行没变, 并成一段
	next[25] = "Z" // 第 26 行: 另起一段
	c := diffOf("f", []byte(strings.Join(old, "\n")+"\n"), []byte(strings.Join(next, "\n")+"\n"), false)
	if c.Added != 3 || c.Removed != 3 || len(c.Hunks) != 2 {
		t.Fatalf("改动: %+v", c)
	}
	h := c.Hunks[0]
	if h.OldStart != 2 || h.OldLines != 13 || h.NewStart != 2 || h.NewLines != 13 || h.Lines[0] != " l02" || h.Lines[3] != "-l05" || h.Lines[4] != "+X" {
		t.Fatalf("第一段: %+v", h)
	}
	if h := c.Hunks[1]; h.OldStart != 23 || h.OldLines != 7 || h.Lines[len(h.Lines)-1] != " l29" {
		t.Fatalf("第二段: %+v", h)
	}
}

// 只改了行尾 (CRLF 换成 LF) 的行照 git 的写法留着 \r, 删掉与加上的两行看得出不同.
func TestLineEndingChangesAreVisible(t *testing.T) {
	c := diffOf("f", []byte("a\r\nb\r\n"), []byte("a\nb\r\n"), false)
	if c.Added != 1 || c.Removed != 1 || len(c.Hunks) != 1 || !reflect.DeepEqual(c.Hunks[0].Lines, []string{"-a\r", "+a", " b\r"}) {
		t.Fatalf("改动: %+v", c)
	}
}

// 一个文件里散落的很多处改动逐处对上, 加减的行数就是改了的行数.
func TestScatteredChangesStayExact(t *testing.T) {
	var old, next []string
	for i := range 3000 {
		old = append(old, fmt.Sprintf("line %d", i))
		if i%30 == 0 {
			next = append(next, fmt.Sprintf("LINE %d", i))
		} else {
			next = append(next, old[i])
		}
	}
	c := diffOf("f", []byte(strings.Join(old, "\n")+"\n"), []byte(strings.Join(next, "\n")+"\n"), false)
	if c.Added != 100 || c.Removed != 100 || len(c.Hunks) != 100 || c.Clipped {
		t.Fatalf("+%d -%d, %d 段, clipped=%v", c.Added, c.Removed, len(c.Hunks), c.Clipped)
	}
}

// 改动太长时只记前面一部分, 行数仍是全部的.
func TestLongChangesAreClipped(t *testing.T) {
	old := strings.Repeat("a\n", maxDiffLines)
	next := strings.Repeat("b\n", maxDiffLines)
	c := diffOf("f", []byte(old), []byte(next), false)
	n := 0
	for _, h := range c.Hunks {
		n += len(h.Lines)
	}
	if !c.Clipped || n != maxDiffLines || c.Added != maxDiffLines || c.Removed != maxDiffLines {
		t.Fatalf("clipped=%v, 记了 %d 行, +%d -%d", c.Clipped, n, c.Added, c.Removed)
	}
}

// Edit 的入参是平铺的 (file_path, old_string, new_string, replace_all).
func TestEditSchemas(t *testing.T) {
	reg := tool.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatal(err)
	}
	props := func(name string) map[string]any {
		d, _ := reg.Get(name)
		var s map[string]any
		if err := json.Unmarshal(d.Schema, &s); err != nil {
			t.Fatal(err)
		}
		return s["properties"].(map[string]any)
	}
	for _, k := range []string{"file_path", "old_string", "new_string", "replace_all"} {
		if _, ok := props("Edit")[k]; !ok {
			t.Fatalf("Edit 的入参缺 %s: %v", k, props("Edit"))
		}
	}
}
