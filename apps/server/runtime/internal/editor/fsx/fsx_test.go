package fsx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var bg = context.Background()

func newRoot(t *testing.T) *Root {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\nworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestResolveRejectsEscape(t *testing.T) {
	root := newRoot(t)
	for _, p := range []string{"../x", "/etc/passwd", "sub/../../x"} {
		if _, err := root.Resolve(p); err == nil {
			t.Fatalf("%q 应当被拒绝", p)
		}
	}
	if _, err := root.Resolve("sub/b.go"); err != nil {
		t.Fatalf("合法路径被拒绝: %v", err)
	}
}

func TestReadWriteEdit(t *testing.T) {
	root := newRoot(t)
	out, _, err := root.Read("a.txt", 0, 0, 0)
	if err != nil || !strings.Contains(out, "1\thello") {
		t.Fatalf("read = %q, %v", out, err)
	}
	if err := root.Write("sub/new.txt", "x"); err != nil {
		t.Fatal(err)
	}
	n, err := edit(root, "sub/new.txt", "x", "y")
	if err != nil || n != 1 {
		t.Fatalf("edit = %d, %v", n, err)
	}
	if b, err := os.ReadFile(filepath.Join(root.Dir, "sub", "new.txt")); err != nil || string(b) != "y" {
		t.Fatalf("写入的内容: %q, %v", b, err)
	}
}

func TestGlobAndGrep(t *testing.T) {
	root := newRoot(t)
	files, _, err := root.Glob(bg, "*.go", "sub", false)
	if err != nil || len(files) != 1 || files[0].Path != "sub/b.go" {
		t.Fatalf("glob = %+v, %v", files, err)
	}
	hits, _, err := grepHits(root, bg, "package", "", "", false)
	if err != nil || len(hits) != 1 || hits[0].Line != 1 {
		t.Fatalf("grep = %+v, %v", hits, err)
	}
}

// path 指向单个文件时也要匹配. 与 Grep 同一个坑: 遍历器只接受目录, 打开失败被静默吞掉, 报成"没有匹配的文件".
func TestGlobOnASingleFilePath(t *testing.T) {
	root := newRoot(t)
	files, _, err := root.Glob(bg, "a.txt", "a.txt", false)
	if err != nil || len(files) != 1 || files[0].Path != "a.txt" || files[0].Kind != "file" {
		t.Fatalf("单文件 Glob = %+v, err=%v", files, err)
	}
	// 同一个文件, 模式不匹配就是没命中 (而不是报成路径不存在).
	if files, notice, err := root.Glob(bg, "b.txt", "a.txt", false); err != nil || len(files) != 0 || notice != "" {
		t.Fatalf("不匹配的单文件 Glob = %+v, notice=%q, err=%v", files, notice, err)
	}
	// 含目录的模式按文件相对根的路径匹配.
	if files, _, err := root.Glob(bg, "sub/b.go", "sub/b.go", false); err != nil || len(files) != 1 || files[0].Path != "sub/b.go" {
		t.Fatalf("含目录的单文件 Glob = %+v, err=%v", files, err)
	}
}

// path 指向单个文件时也要搜. 遍历器只接受目录, 用目录句柄打开文件会失败; 这个失败不能被静默吞掉,
// 报成"没有匹配" —— 文件里明明有这一行.
func TestGrepOnASingleFilePath(t *testing.T) {
	root := newRoot(t)
	hits, notice, err := grepHits(root, bg, "world", "a.txt", "", false)
	if err != nil || len(hits) != 1 || hits[0].Path != "a.txt" || hits[0].Line != 2 {
		t.Fatalf("单文件 Grep = %+v, notice=%q, err=%v", hits, notice, err)
	}
	if hits, _, err := grepHits(root, bg, "nothing-here", "a.txt", "", false); err != nil || len(hits) != 0 {
		t.Fatalf("没命中的单文件 Grep = %+v, err=%v", hits, err)
	}
	// 目录照常搜.
	if hits, _, err := grepHits(root, bg, "package", "sub", "", false); err != nil || len(hits) != 1 || hits[0].Path != "sub/b.go" {
		t.Fatalf("子目录 Grep = %+v, err=%v", hits, err)
	}
}

// 工作空间里的符号链接 (容器里的 Bash 随便建) 不能把宿主机上的 Ocellus 进程带出工作空间:
// Grep 不能顺着链接读到工作空间外 (如 ln -s /proc/self/environ e): 文件大小取链接本身的话, 2MB 上限也被绕过.
func TestSymlinksCannotLeadOutOfTheWorkspace(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(outside, "big.txt")
	if err := os.WriteFile(big, []byte(strings.Repeat("needle needle needle\n", MaxGrepFile/10)), 0o644); err != nil {
		t.Fatal(err)
	}
	root := newRoot(t)
	mustLink := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(root.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	mustLink(secret, "link.txt")                  // 指到外面的文件
	mustLink(big, "biglink.txt")                  // 指到外面的大文件 (绕过大小上限)
	mustLink(outside, "dirlink")                  // 指到外面的目录
	mustLink("../"+filepath.Base(outside), "rel") // 相对路径逃逸
	mustLink("a.txt", "inside.txt")               // 指向根目录内的链接是合法的

	hits, _, err := grepHits(root, bg, "needle", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		t.Fatalf("Grep 读到了工作空间外的内容: %+v", h)
	}
	hits, _, _ = grepHits(root, bg, "hello", "", "", false)
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Path] = true
	}
	if !got["a.txt"] || !got["inside.txt"] {
		t.Fatalf("根目录内的文件 (含内部链接) 照常可搜: %+v", hits)
	}

	for _, p := range []string{"link.txt", "dirlink/secret.txt", "rel/secret.txt"} {
		if _, _, err := root.Read(p, 0, 0, 0); !errors.Is(err, ErrOutside) {
			t.Fatalf("Read(%s) 应被拒绝, err = %v", p, err)
		}
	}
	if out, _, err := root.Read("inside.txt", 0, 0, 0); err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("内部链接可读: %q, %v", out, err)
	}
	if _, _, err := root.ReadAll("link.txt"); err == nil {
		t.Fatalf("ReadAll 不该读到外面")
	}

	// 写入不能经链接落到外面; 外面的文件原封不动.
	for _, p := range []string{"link.txt", "dirlink/new.txt", "rel/new.txt"} {
		if err := root.Write(p, "pwn"); err == nil {
			t.Fatalf("Write(%s) 应被拒绝", p)
		}
	}
	if _, err := edit(root, "link.txt", "TOP", "pwn"); err == nil {
		t.Fatalf("Edit 不该经链接改外面的文件")
	}
	if data, _ := os.ReadFile(secret); string(data) != "TOP-SECRET needle\n" {
		t.Fatalf("外面的文件被改了: %q", data)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("不该在外面创建文件")
	}
	// 列目录 / Glob 也不跟随指向外面的链接.
	items, _ := root.List("")
	for _, it := range items {
		if it.Name == "dirlink" || it.Name == "rel" || it.Name == "biglink.txt" {
			t.Fatalf("List 列出了指到外面的链接: %+v", it)
		}
	}
	files, _, _ := root.Glob(bg, "*.txt", "", false)
	for _, f := range files {
		if f.Path == "biglink.txt" || f.Path == "link.txt" {
			t.Fatalf("Glob 返回了指到外面的链接: %+v", f)
		}
	}
	all, _, _ := root.Glob(bg, "*", "", false)
	for _, f := range all {
		if strings.Contains(f.Path, "link") && f.Path != "inside.txt" {
			t.Fatalf("遍历不跟随指向外面的链接: %s", f.Path)
		}
	}
}

// 写入前核对"打开的就是路径现在指向的那个文件": 路径在检查之后被换成指向别处的符号链接时, 不打开链接的目标 ——
// os.Root 下 O_NOFOLLOW 不起作用, 写入改持父目录句柄逐个分量不跟随地打开.
func TestOpenWritableDetectsAPathThatBecameASymlink(t *testing.T) {
	root := newRoot(t)
	target := otherFile(t, root)
	if err := os.Symlink("other/config", filepath.Join(root.Dir, "swapped.txt")); err != nil {
		t.Fatal(err)
	}
	rt, err := root.open()
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if f, err := openWritable(rt, "swapped.txt", true); err == nil {
		f.Close()
		t.Fatalf("打开到的是符号链接的目标 (other/config), 应被拒绝")
	}
	if data, _ := os.ReadFile(target); string(data) != "[core]\n" {
		t.Fatalf("other/config 被改了: %q", data)
	}
	// 普通文件不受影响; Edit 读写用同一个句柄.
	if err := root.Write("plain.txt", "alpha beta"); err != nil {
		t.Fatal(err)
	}
	if n, err := edit(root, "plain.txt", "alpha", "ALPHA"); err != nil || n != 1 {
		t.Fatalf("edit = %d, %v", n, err)
	}
	if out, _, _ := root.Read("plain.txt", 0, 0, 0); !strings.Contains(out, "ALPHA beta") {
		t.Fatalf("read = %q", out)
	}
}

// 遍历的成本和目录的深度成正比 (逐层持有句柄往下打开), 不是平方 (每次打开都从根逐级解析就是平方级).
// 上限放开, 400 层深的目录在 walkLimit 内走完, 底下的文件也搜得到. 平方级退化由 deep_unix_test.go 里 2000 层的用例把关;
// 这里层数再多, macOS 内核自己的路径开销会让建目录这一步慢到没法当单元测试.
func TestDeepTreesAreWalkedInLinearTime(t *testing.T) {
	root := newRoot(t)
	mkDeep(t, root.Dir, 400)
	setLimits(t, MaxScanDirs, 500)

	within(t, walkLimit, "Grep 400 层深的目录", func() {
		hits, notice, err := grepHits(root, bg, "needle", "", "", false)
		if err != nil || notice != "" || len(hits) != 1 || !strings.HasSuffix(hits[0].Path, "/bottom.txt") {
			t.Errorf("grep = %+v, %q, %v", hits, notice, err)
		}
	})
	within(t, walkLimit, "Glob 400 层深的目录", func() {
		files, notice, err := root.Glob(bg, "bottom.txt", "", false)
		if err != nil || notice != "" || len(files) != 1 || files[0].Size != int64(len("needle\n")) {
			t.Errorf("glob = %+v, %q, %v", files, notice, err)
		}
	})
	within(t, walkLimit, "全量 Glob 400 层深的目录", func() {
		files, notice, err := root.Glob(bg, "*", "", false)
		if err != nil || notice != "" || len(files) != 3 { // a.txt, sub/b.go, bottom.txt
			t.Errorf("glob = %+v, %q, %v", files, notice, err)
		}
	})
}

// 层数有上限: 超出的目录不再往下, 结果里说明 (不然"没找到"会被当成"不存在"); 不管目录有多深, 遍历在上限处就返回.
func TestDeepTreesAreTruncatedAtTheDepthLimit(t *testing.T) {
	root := newRoot(t)
	mkDeep(t, root.Dir, 200)

	within(t, walkLimit, "默认上限下的 Grep", func() {
		hits, notice, err := grepHits(root, bg, "needle", "", "", false)
		if err != nil || len(hits) != 0 || !strings.Contains(notice, "deeper than 64 levels") {
			t.Errorf("grep = %+v, %q, %v", hits, notice, err)
		}
	})
	within(t, walkLimit, "默认上限下的 Glob", func() {
		files, notice, err := root.Glob(bg, "*.txt", "", false)
		if err != nil || !strings.Contains(notice, "deeper than 64 levels") {
			t.Errorf("glob = %+v, %q, %v", files, notice, err)
		}
		if len(files) != 1 || files[0].Path != "a.txt" { // 上限之内的照常返回
			t.Errorf("glob = %+v", files)
		}
	})
	// 刚好在上限之内的深层目录照常搜到.
	deep := newRoot(t)
	mkDeep(t, deep.Dir, depthLimit-1)
	if hits, notice, err := grepHits(deep, bg, "needle", "", "", false); err != nil || notice != "" || len(hits) != 1 {
		t.Fatalf("上限之内: %+v, %q, %v", hits, notice, err)
	}
}

// 目录数有上限 (MaxScan 只数文件, 空目录没有上限的话遍历可以被拖很久).
func TestDirectoryCountIsCapped(t *testing.T) {
	root := newRoot(t)
	for i := 0; i < 200; i++ {
		d := filepath.Join(root.Dir, "many", fmt.Sprintf("d%03d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f.txt"), []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setLimits(t, 50, MaxDepth)
	files, notice, err := root.Glob(bg, "f.txt", "many", false)
	if err != nil || !strings.Contains(notice, "more than 50 directories") {
		t.Fatalf("glob: %q, %v", notice, err)
	}
	if len(files) != 50 { // 起点不算, 只进入了前 50 个子目录
		t.Fatalf("进入的目录数应当被限制在 50 个, 找到 %d 个文件", len(files))
	}
	hits, notice, err := grepHits(root, bg, "needle", "many", "", false)
	if err != nil || !strings.Contains(notice, "more than 50 directories") || len(hits) != 50 {
		t.Fatalf("grep: %d 条, %q, %v", len(hits), notice, err)
	}
}

// 工具的 ctx 一路传进遍历: ctx 结束立即停止, 不是工具超时之后协程还在后台走完.
func TestWalksStopWhenTheContextEnds(t *testing.T) {
	root := newRoot(t)
	for i := 0; i < 50; i++ {
		d := filepath.Join(root.Dir, fmt.Sprintf("d%02d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 5; j++ {
			if err := os.WriteFile(filepath.Join(d, fmt.Sprintf("f%d.txt", j)), []byte("needle\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	if hits, _, err := grepHits(root, dead, "needle", "", "", false); !errors.Is(err, context.Canceled) || len(hits) != 0 {
		t.Fatalf("Grep: %d 条, %v", len(hits), err)
	}
	if files, _, err := root.Glob(dead, "*.txt", "", false); !errors.Is(err, context.Canceled) || len(files) != 0 {
		t.Fatalf("Glob: %d 个, %v", len(files), err)
	}
	if err := scanAll(t, dead, root, func() error { t.Error("ctx 已结束, 不该再回调"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("遍历: %v", err)
	}

	// 遍历中途 ctx 结束: 当前这一项处理完就停, 后面的一项都不再回调.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	calls := 0
	err := scanAll(t, ctx, root, func() error {
		calls++
		stop()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("遍历中途取消: 回调 %d 次, err = %v", calls, err)
	}
	// 同一个目录里有很多项时, 取消之后也一项都不再回调 (不是等这个目录走完).
	flat := newRoot(t)
	for i := 0; i < 20; i++ {
		if err := os.WriteFile(filepath.Join(flat.Dir, fmt.Sprintf("f%02d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	calls = 0
	err = scanAll(t, ctx2, flat, func() error {
		calls++
		stop2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("同一目录里取消: 回调 %d 次, err = %v", calls, err)
	}
	// 读目录项本身分批读, 每批之间看 ctx (一个有几十万项的目录不能读完才发现已经取消).
	rt, err := flat.open()
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	top, err := openTopDir(rt, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer top.close()
	if entries, _, err := top.readEntries(dead, MaxScan); !errors.Is(err, context.Canceled) || len(entries) != 0 {
		t.Fatalf("readEntries: %d 项, %v", len(entries), err)
	}
	// 超时同理.
	tctx, tcancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer tcancel()
	time.Sleep(time.Millisecond)
	if _, _, err := grepHits(root, tctx, "needle", "", "", false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时: %v", err)
	}
}

// 起点 / 中途的目录被换成符号链接时不跟随 (逐层相对句柄带 O_NOFOLLOW 打开): 只搜得到根目录内真实的目录.
func TestWalkDoesNotDescendIntoSymlinkedDirectories(t *testing.T) {
	root := newRoot(t)
	if err := os.Symlink("sub", filepath.Join(root.Dir, "alias")); err != nil {
		t.Fatal(err)
	}
	hits, _, err := grepHits(root, bg, "package", "", "", false)
	if err != nil || len(hits) != 1 || hits[0].Path != "sub/b.go" {
		t.Fatalf("经符号链接搜到了重复的内容: %+v, %v", hits, err)
	}
	// 子目录里指向上一级的链接 (仍在根目录内) 读得到: 回退成从根按路径解析.
	if err := os.Symlink("../a.txt", filepath.Join(root.Dir, "sub", "up.txt")); err != nil {
		t.Fatal(err)
	}
	hits, _, _ = grepHits(root, bg, "hello", "", "", false)
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Path] = true
	}
	if !got["a.txt"] || !got["sub/up.txt"] {
		t.Fatalf("hits = %+v", hits)
	}
}

// Edit 只改已有的文件: 对一个不存在的文件 Edit 不能先建出一个空文件, 再报"没有找到要替换的内容".
func TestEditNeverCreatesAFile(t *testing.T) {
	root := newRoot(t)
	for _, p := range []string{"nope.txt", "sub/nope.txt", "nodir/nope.txt"} {
		_, err := edit(root, p, "a", "b")
		if err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("Edit(%s) 应报文件不存在, err = %v", p, err)
		}
		if _, err := os.Lstat(filepath.Join(root.Dir, p)); !os.IsNotExist(err) {
			t.Fatalf("Edit(%s) 留下了文件: %v", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "nodir")); !os.IsNotExist(err) {
		t.Fatalf("Edit 不该建目录: %v", err)
	}
	// Write 照常创建 (含缺的父目录), 之后 Edit 才有对象.
	if err := root.Write("nodir/deeper/new.txt", "x"); err != nil {
		t.Fatal(err)
	}
	if n, err := edit(root, "nodir/deeper/new.txt", "x", "y"); err != nil || n != 1 {
		t.Fatalf("edit = %d, %v", n, err)
	}
}

// 有硬链接的文件 (pnpm 装出来的 node_modules) 照常能 Write 与 Edit: 写入是写临时文件再改名, 换上的是新文件,
// 别的名字仍是原来的内容. 追加就地写同一个 inode, 有多个名字的文件 OpenAppend 不打开.
func TestHardLinkedFilesAreRewrittenButNotAppendedTo(t *testing.T) {
	root := newRoot(t)
	store := filepath.Join(root.Dir, "store.txt")
	if err := os.WriteFile(store, []byte("core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(store, filepath.Join(root.Dir, "written.txt")); err != nil {
		t.Skip("无法创建硬链接:", err)
	}
	if err := root.Write("written.txt", "written\n"); err != nil {
		t.Fatalf("Write 有硬链接的文件: %v", err)
	}
	if err := os.Link(store, filepath.Join(root.Dir, "edited.txt")); err != nil {
		t.Fatal(err)
	}
	if n, err := edit(root, "edited.txt", "core", "edited"); err != nil || n != 1 {
		t.Fatalf("Edit 有硬链接的文件 = %d, %v", n, err)
	}
	for name, want := range map[string]string{"written.txt": "written\n", "edited.txt": "edited\n", "store.txt": "core\n"} {
		if data, _ := os.ReadFile(filepath.Join(root.Dir, name)); string(data) != want {
			t.Fatalf("%s = %q, 想要 %q", name, data, want)
		}
	}
	if err := os.Link(store, filepath.Join(root.Dir, "log.txt")); err != nil {
		t.Fatal(err)
	}
	if w, err := root.OpenAppend("log.txt"); err == nil || !strings.Contains(err.Error(), "hard links") {
		if w != nil {
			w.Close()
		}
		t.Fatalf("OpenAppend 有两个名字的文件应被拒绝, err = %v", err)
	}
	if data, _ := os.ReadFile(store); string(data) != "core\n" {
		t.Fatalf("另一个名字下的内容被改了: %q", data)
	}
	w, err := root.OpenAppend("fresh.log")
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
}

// 中间目录是符号链接 (检查之后被换成指向别处的链接): 打开时每个分量都不跟随, 直接失败 ——
// 事后复核 (Lstat 最后一个分量 + SameFile) 拦不住这种情况, 路径经链接解析到的恰好就是打开的那个文件.
func TestWriteRejectsASymlinkedIntermediateDirectory(t *testing.T) {
	root := newRoot(t)
	cfg := otherFile(t, root)
	if err := os.Symlink("other", filepath.Join(root.Dir, "d")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root.Dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../other", filepath.Join(root.Dir, "real", "g")); err != nil {
		t.Fatal(err)
	}
	rt, err := root.open()
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	// 直接调 openWritable: 模拟 resolveWritable 检查通过之后路径才被换掉.
	for _, p := range []string{"d/config", "real/g/config", "d/new/x.txt"} {
		for _, create := range []bool{true, false} {
			if f, err := openWritable(rt, p, create); err == nil {
				f.Close()
				t.Fatalf("openWritable(%s, create=%v) 经中间目录的符号链接打开了文件", p, create)
			}
		}
	}
	// 经 Root 的公开接口同样不行, 也不会在 other 里建出目录 (经链接的写入先由 Reach 解开, 见 reach_test.go).
	if err := root.Write("d/new/x.txt", "pwn"); err == nil {
		t.Fatalf("Write 经符号链接目录应被拒绝")
	}
	if _, err := edit(root, "d/config", "core", "pwn"); err == nil {
		t.Fatalf("Edit 经符号链接目录应被拒绝")
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "other", "new")); !os.IsNotExist(err) {
		t.Fatalf("不该在 other 里建目录: %v", err)
	}
	if data, _ := os.ReadFile(cfg); string(data) != "[core]\n" {
		t.Fatalf("other/config 被改了: %q", data)
	}
}

// Glob: 含目录的模式按相对路径逐段匹配, ** 匹配零层或多层目录 (src/**/*.ts 命中 src/a.ts 和 src/x/y/c.ts); 不含目录的模式按文件名在任何深度里找;
// 结果按修改时间降序 (最新的在前), 不是按路径.
func TestGlobDoubleStarAndModificationOrder(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, f := range []struct{ path, content string }{
		{"src/a.ts", "a"}, {"src/x/y/c.ts", "c"}, {"src/x/b.js", "b"}, {"lib/d.ts", "d"}, {"e.ts", "e"}, {".hidden/f.ts", "f"},
	} {
		full := filepath.Join(dir, f.path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(f.content), 0o644); err != nil {
			t.Fatal(err)
		}
		mod := base.Add(time.Duration(i) * time.Minute) // 后写的文件更新
		if err := os.Chtimes(full, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := func(pattern, rel string) []string {
		t.Helper()
		files, _, err := root.Glob(bg, pattern, rel, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range files {
			out = append(out, f.Path)
		}
		return out
	}
	eq := func(what string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	eq("src/**/*.ts: 零层与多层目录都算, 最新的在前", paths("src/**/*.ts", ""), "src/x/y/c.ts", "src/a.ts")
	eq("**/*.ts 含根目录下的文件", paths("**/*.ts", ""), ".hidden/f.ts", "e.ts", "lib/d.ts", "src/x/y/c.ts", "src/a.ts")
	eq("src/*.ts 只命中 src 下一层", paths("src/*.ts", ""), "src/a.ts")
	eq("没有目录的 *.ts 按文件名在任何深度找", paths("*.ts", ""), ".hidden/f.ts", "e.ts", "lib/d.ts", "src/x/y/c.ts", "src/a.ts")
	eq("末尾的 ** 匹配其下的所有文件", paths("src/**", ""), "src/x/b.js", "src/x/y/c.ts", "src/a.ts")
	eq("起点目录下的相对路径", paths("x/**/*.ts", "src"), "src/x/y/c.ts")
	eq("没有匹配", paths("nothing/**/*.go", ""))
}

// Grep 按正则 (Go regexp) 逐行匹配; 不合法的正则报错, 工具说明里讲的就是这个.
func TestGrepTakesARegexpAndRejectsAnInvalidOne(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("foo(1)\nbar 22\nfoo bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	lines := func(pattern string) []int {
		t.Helper()
		hits, _, err := grepHits(root, bg, pattern, "", "", false)
		if err != nil {
			t.Fatalf("%q: %v", pattern, err)
		}
		var out []int
		for _, h := range hits {
			out = append(out, h.Line)
		}
		return out
	}
	for pattern, want := range map[string][]int{
		`foo\(\d\)`:    {1},    // 转义的括号 + 数字类
		`bar \d+`:      {2},    // 正则量词
		`^foo`:         {1, 3}, // 行首锚点
		`foo|22`:       {1, 2, 3},
		`foo\(1\)$`:    {1},
		`nothing-here`: nil,
	} {
		if got := lines(pattern); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q 命中行 %v, want %v", pattern, got, want)
		}
	}
	if _, _, err := grepHits(root, bg, `foo(`, "", "", false); err == nil || !strings.Contains(err.Error(), "regular expression") {
		t.Fatalf("不合法的正则应报错: %v", err)
	}
}

// Read 缺省读 ReadLines 行, 结果不超过预算; 没读到末尾时末尾写明读到哪一行, 从哪一行接着读, 照着接着读能读完.
func TestReadStaysWithinTheBudgetAndSaysWhereToContinue(t *testing.T) {
	root := newRoot(t)
	var b strings.Builder
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&b, "line %d %s\n", i, strings.Repeat("x", 40))
	}
	if err := root.Write("long.txt", b.String()); err != nil {
		t.Fatal(err)
	}
	out, _, err := root.Read("long.txt", 0, 0, 0)
	if err != nil || strings.Count(out, "\n") != ReadLines+1 || !strings.Contains(out, "(Showing lines 1-2000 of 3001. Read on with offset 2001.)") {
		t.Fatalf("缺省读 %d 行并写明接着读: %d 行, %v\n%s", ReadLines, strings.Count(out, "\n"), err, out[len(out)-200:])
	}
	const budget = 5000
	out, _, err = root.Read("long.txt", 0, 0, budget)
	if err != nil || utf8.RuneCountInString(out) > budget || utf8.RuneCountInString(out) < budget-200 || !strings.HasPrefix(out, "1\tline 1 ") ||
		!regexp.MustCompile(`\n\(Showing lines 1-(\d+) of 3001\. Read on with offset (\d+)\.\)\n$`).MatchString(out) {
		t.Fatalf("按预算截: %d 个字符, %v\n%s", utf8.RuneCountInString(out), err, out[len(out)-200:])
	}
	out, _, err = root.Read("long.txt", 2990, 0, budget)
	if err != nil || !strings.Contains(out, "2990\tline 2990 ") || !strings.Contains(out, "3000\tline 3000 ") || strings.Contains(out, "Read on") {
		t.Fatalf("读到末尾不再写接着读: %v\n%s", err, out)
	}
}
