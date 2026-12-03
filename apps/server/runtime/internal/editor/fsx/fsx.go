// Package fsx 封装目录受限文件访问: 每次 I/O 经 os.Root 实时强制根目录边界, 拒绝越界与符号链接逃逸.
// 跨根路径归属由 Reach 统一解析, 供文件工具, 控制台文件区与插件复用.
package fsx

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

const (
	MaxFile      = 10 << 20 // Read 与 Edit 能处理的最大文件
	ReadLines    = 2000     // Read 缺省读的行数 (同 Claude Code)
	MaxLine      = 2000     // 单行超过就截断
	MaxList      = 500      // List 一次最多列多少项
	MaxGlob      = 200      // glob 最多返回多少条
	MaxScan      = 20_000   // glob / grep 最多检查多少个文件
	MaxGrepFile  = 2 << 20  // 更大的文件 grep 跳过
	MaxGrepLines = 20_000   // grep 的 content 模式最多收多少行 (命中行与上下文行)
	MaxImage     = 5 << 20  // 图片 (界面显示, 也是交给模型的单张上限)
	MaxPDF       = 20 << 20 // 交给模型的单份 PDF
	MaxPreview   = 1 << 20
	MaxUpload    = 25 << 20
	MaxDownload  = 100 << 20 // 控制台下载的单个文件 (整个读进内存再交出去)
)

// ErrOutside 表示路径越出当前 Root (直接操作 Root 或符号链接逃逸时触发).
var ErrOutside = errors.New("the path is outside its directory")

var ErrNotExist = errors.New("file does not exist")

var ErrExist = errors.New("already exists")

var ErrTooLarge = errors.New("file is too large")

var ErrInvalid = errors.New("invalid file operation")

type invalidError struct{ msg string }

func (e *invalidError) Error() string        { return e.msg }
func (e *invalidError) Is(target error) bool { return target == ErrInvalid }

func (e *invalidError) ErrorKey() (string, map[string]any) {
	return "file.invalid", map[string]any{"error": e.msg}
}

func invalidf(format string, a ...any) error { return &invalidError{fmt.Sprintf(format, a...)} }

func IsNotExist(err error) bool { return errors.Is(err, ErrNotExist) || errors.Is(err, fs.ErrNotExist) }

type Root struct {
	Dir string
}

func New(dir string) (*Root, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, invalidf("%s is not a directory", dir)
	}
	return &Root{Dir: real}, nil
}

// open 每次按需打开目录根, 避免目录重建后长期句柄仍指向已删除的旧目录.
func (r *Root) open() (*os.Root, error) { return os.OpenRoot(r.Dir) }

// clean 将相对路径, 盘符前导斜杠与当前根内绝对路径规整为根相对路径; 空串表示根目录.
func (r *Root) clean(rel string) string {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	rel = strings.TrimPrefix(rel, "./")
	// 还原 Windows 盘符路径的 Linux 前导斜杠
	if strings.HasPrefix(rel, "/") && filepath.VolumeName(filepath.FromSlash(rel[1:])) != "" {
		rel = rel[1:]
	}
	dir := filepath.ToSlash(r.Dir)
	if rel == dir {
		return ""
	}
	if strings.HasPrefix(rel, dir+"/") {
		return strings.TrimPrefix(rel, dir+"/")
	}
	return rel
}

// Resolve 词法规整路径为根内相对路径 ("." 为根), 越界返回 ErrOutside; 符号链接逃逸由每次 os.Root I/O 拦截.
func (r *Root) Resolve(rel string) (string, error) {
	rel = r.clean(rel)
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return "", ErrOutside
	}
	p := path.Clean(rel)
	if !fs.ValidPath(p) {
		return "", ErrOutside
	}
	return p, nil
}

// resolveWritable 解析可写路径并拒绝根目录本身; 路径符号链接在写入时逐段 O_NOFOLLOW 拦截.
func (r *Root) resolveWritable(rel string) (string, error) {
	p, err := r.Resolve(rel)
	if err != nil {
		return "", err
	}
	if p == "." {
		return "", invalidf("cannot modify the root directory itself")
	}
	return p, nil
}

func (r *Root) reading(rel string, fn func(p string, f *os.File, st fs.FileInfo) error) error {
	p, err := r.Resolve(rel)
	if err != nil {
		return err
	}
	rt, err := r.open()
	if err != nil {
		return err
	}
	defer rt.Close()
	f, st, err := openRegular(rt, p)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn(p, f, st)
}

func (r *Root) writing(rel string, fn func(rt *os.Root, p string) error) error {
	p, err := r.resolveWritable(rel)
	if err != nil {
		return err
	}
	rt, err := r.open()
	if err != nil {
		return err
	}
	defer rt.Close()
	return fn(rt, p)
}

// mapErr 将 os.Root 越界错误统一映射为 ErrOutside.
func mapErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "path escapes from parent") {
		return ErrOutside
	}
	return err
}

type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

func (r *Root) List(rel string) ([]Entry, error) {
	p, err := r.Resolve(rel)
	if err != nil {
		return nil, err
	}
	rt, err := r.open()
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	f, err := openDir(rt, p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		if it.Name() == ".git" {
			continue
		}
		full := path.Join(p, it.Name())
		st, err := rt.Stat(full) // 仅跟随根内符号链接, 越界链接忽略
		if err != nil {
			continue
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			continue
		}
		e := Entry{Name: it.Name(), Path: relPath(full), Kind: "file", Size: st.Size()}
		if st.IsDir() {
			e.Kind, e.Size = "dir", 0
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name)) }) // "dir" 排在 "file" 前
	if len(out) > MaxList {
		out = out[:MaxList]
	}
	return out, nil
}

func relPath(p string) string {
	if p == "." {
		return ""
	}
	return p
}

// openRegular 先 Stat 过滤非普通文件 (避免打开设备文件引发副作用), 再非阻塞打开并以 fstat 复核类型.
func openRegular(rt *os.Root, p string) (*os.File, fs.FileInfo, error) {
	pre, err := rt.Stat(p)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	if pre.IsDir() {
		return nil, nil, invalidf("not a file: %s is a directory", p)
	}
	if !pre.Mode().IsRegular() {
		return nil, nil, invalidf("not a regular file: %s", p)
	}
	f, err := rt.OpenFile(p, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if st.IsDir() {
		f.Close()
		return nil, nil, invalidf("not a file: %s is a directory", p)
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, invalidf("not a regular file: %s", p)
	}
	return f, st, nil
}

// openDir 以 O_DIRECTORY|O_NONBLOCK 打开目录并用 fstat 复核, 防止被替换为命名管道阻塞.
func openDir(rt *os.Root, p string) (*os.File, error) {
	f, err := rt.OpenFile(p, os.O_RDONLY|oDirectory|oNonblock, 0)
	if err != nil {
		return nil, mapErr(err)
	}
	st, err := f.Stat()
	if err != nil || !st.IsDir() {
		f.Close()
		return nil, invalidf("not a directory: %s", p)
	}
	return f, nil
}

// rewrite 打开原文件供 next 计算新内容, 关闭旧句柄 (兼容 Windows 覆盖重命名) 后经 replace 原子替换.
func rewrite(rt *os.Root, p string, create bool, next func(old *os.File) ([]byte, error)) error {
	dir, name, old, err := openTarget(rt, p, create)
	if err != nil {
		return err
	}
	defer dir.close()
	var st fs.FileInfo
	if old != nil {
		st, err = old.Stat()
	}
	var data []byte
	if err == nil {
		data, err = next(old)
	}
	if old != nil {
		old.Close() // Windows 要求关闭目标文件后才可覆盖重命名
	}
	if err != nil {
		return err
	}
	return replace(dir, name, st, data)
}

// replace 在父目录内经独占临时文件写入, Sync, 校验目标未变更后原子 renameat 覆盖, 失败清理临时文件.
func replace(dir *dirHandle, name string, old fs.FileInfo, data []byte) error {
	perm := fs.FileMode(0o644)
	if old != nil {
		perm = old.Mode().Perm()
	}
	tmp, tmpName, err := dir.createTemp(name, perm)
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil && old != nil {
		err = tmp.Chmod(perm) // 恢复被 umask 削减的原文件权限
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && !dir.same(name, old) {
		err = fmt.Errorf("%s was replaced by something else while it was being rewritten; nothing was written", name)
	}
	if err == nil {
		err = dir.rename(tmpName, name)
	}
	if err != nil {
		dir.remove(tmpName)
	}
	return err
}

func tempName(name string) string {
	for len(name) > 100 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return fmt.Sprintf(".%s.%08x.tmp", name, rand.Uint32())
}

func readLimited(f *os.File, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, limit)
	}
	return data, nil
}

// Sum 为文件整份内容的 SHA-256 摘要, 供先读后写校验.
type Sum [sha256.Size]byte

func SumOf(data []byte) Sum { return sha256.Sum256(data) }

func (s Sum) Hex() string { return hex.EncodeToString(s[:]) }

// Read 按行区间 (offset 从 1 计, 缺省 ReadLines) 与字符预算读取文本并返回全文摘要, 超长行截断至 MaxLine.
func (r *Root) Read(rel string, offset, limit, budget int) (string, Sum, error) {
	var data []byte
	err := r.reading(rel, func(_ string, f *os.File, st fs.FileInfo) (err error) {
		if st.Size() > MaxFile {
			return fmt.Errorf("%w (%d bytes): over 10 MB", ErrTooLarge, st.Size())
		}
		data, err = readLimited(f, MaxFile)
		return err
	})
	if err != nil {
		return "", Sum{}, err
	}
	if IsBinary(data) {
		return "", Sum{}, invalidf("cannot read a binary file: %s", rel)
	}
	sum := SumOf(data)
	lines := strings.Split(string(data), "\n")
	if offset < 1 {
		offset = 1
	}
	if offset > len(lines) {
		return "", sum, nil
	}
	if limit <= 0 {
		limit = ReadLines
	}
	end := min(len(lines), offset-1+limit)
	const readNote = 100 // 预留末尾续读提示字符空间
	room := budget - readNote
	if budget <= 0 {
		room = math.MaxInt
	}
	var b strings.Builder
	chars, last := 0, offset-1
	for i := offset - 1; i < end; i++ {
		row := fmt.Sprintf("%d\t%s\n", i+1, clip.Runes(lines[i], MaxLine))
		n := utf8.RuneCountInString(row)
		if chars+n > room {
			if i == offset-1 { // 首行超预算时截断返回
				b.WriteString(clip.Runes(row, max(1, room)) + "\n")
				last = i + 1
			}
			break
		}
		b.WriteString(row)
		chars += n
		last = i + 1
	}
	if last < len(lines) {
		fmt.Fprintf(&b, "(Showing lines %d-%d of %d. Read on with offset %d.)\n", offset, last, len(lines), last+1)
	}
	return b.String(), sum, nil
}

// ReadAll 读取完整文本供预览 (上限 MaxPreview), 二进制文件返回空文本与大小.
func (r *Root) ReadAll(rel string) (string, int64, error) {
	var text string
	var size int64
	err := r.reading(rel, func(_ string, f *os.File, st fs.FileInfo) error {
		size = st.Size()
		if size > MaxPreview {
			return fmt.Errorf("%w: over 1 MB, cannot be previewed", ErrTooLarge)
		}
		data, err := readLimited(f, MaxPreview)
		if err == nil && !IsBinary(data) {
			text = string(data)
		}
		return err
	})
	return text, size, err
}

func (r *Root) File(rel string) (p string, size int64, err error) {
	err = r.reading(rel, func(rp string, _ *os.File, st fs.FileInfo) error {
		p, size = rp, st.Size()
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	return p, size, nil
}

func (r *Root) ReadBytes(rel string, limit int64) (data []byte, err error) {
	err = r.reading(rel, func(_ string, f *os.File, st fs.FileInfo) error {
		if st.Size() > limit {
			return fmt.Errorf("%w (%d bytes): over %d bytes", ErrTooLarge, st.Size(), limit)
		}
		data, err = readLimited(f, limit)
		return err
	})
	return data, err
}

// ReadRange 自 offset 读取至多 limit 字节并报告是否仍有剩余.
func (r *Root) ReadRange(rel string, offset, limit int64) ([]byte, bool, error) {
	var data []byte
	err := r.reading(rel, func(_ string, f *os.File, _ fs.FileInfo) (err error) {
		data, err = io.ReadAll(io.NewSectionReader(f, offset, limit+1))
		return err
	})
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

func (r *Root) Write(rel, content string) error { return r.WriteFile(rel, []byte(content)) }

// WriteFile 原子覆盖写入文件并自动创建父目录.
func (r *Root) WriteFile(rel string, data []byte) error {
	return r.writing(rel, func(rt *os.Root, p string) error {
		return rewrite(rt, p, true, func(*os.File) ([]byte, error) { return data, nil })
	})
}

// OpenAppend 逐段 O_NOFOLLOW 打开普通文件追加写入, 拒绝多硬链接文件以防写穿其他路径.
func (r *Root) OpenAppend(rel string) (io.WriteCloser, error) {
	var f *os.File
	err := r.writing(rel, func(rt *os.Root, p string) (err error) {
		f, err = openWritable(rt, p, true)
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err == nil && linkCount(st) > 1 {
			err = invalidf("the file has %d hard links; it cannot be appended to: %s", linkCount(st), p)
		}
		if err == nil {
			_, err = f.Seek(0, io.SeekEnd)
		}
		if err != nil {
			f.Close()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (r *Root) Mkdir(rel string) error { return r.writing(rel, mkdirNoFollow) }

func (r *Root) Create(rel string) error { return r.writing(rel, createNoFollow) }

func (r *Root) Move(from, to string) error {
	return r.writing(from, func(rt *os.Root, src string) error {
		dst, err := r.resolveWritable(to)
		if err != nil {
			return err
		}
		if afterWriteCheck != nil {
			afterWriteCheck()
		}
		return moveNoFollow(rt, src, dst)
	})
}

// afterWriteCheck 为测试接缝, 用于在路径检查与实际操作之间注入符号链接替换.
var afterWriteCheck func()

func (r *Root) Delete(rel string) error {
	return r.writing(rel, func(rt *os.Root, p string) error {
		if afterWriteCheck != nil {
			afterWriteCheck()
		}
		return removeNoFollow(rt, p)
	})
}

// Rewrite 读取原内容 (上限 MaxFile) 交给 fn 计算并原子替换, 并发替换时报错.
func (r *Root) Rewrite(rel string, create bool, fn func(old []byte, existed bool) ([]byte, error)) error {
	return r.writing(rel, func(rt *os.Root, p string) error {
		return rewrite(rt, p, create, func(f *os.File) ([]byte, error) {
			if f == nil {
				return fn(nil, false)
			}
			old, err := readLimited(f, MaxFile)
			if err != nil {
				return nil, err
			}
			return fn(old, true)
		})
	})
}

// Glob 按 globMatcher 匹配文件并按修改时间降序返回 (上限 MaxGlob), 返回截断提示; rel 指向单文件时仅匹配该文件.
func (r *Root) Glob(ctx context.Context, pattern, rel string, gitignore bool) ([]Entry, string, error) {
	match, err := globMatcher("pattern", pattern)
	if err != nil {
		return nil, "", err
	}
	base, err := r.Resolve(rel)
	if err != nil {
		return nil, "", err
	}
	rt, err := r.open()
	if err != nil {
		return nil, "", err
	}
	defer rt.Close()
	// 单文件直接匹配, 避免目录遍历器忽略非目录起点
	if st, statErr := rt.Stat(base); statErr == nil && !st.IsDir() {
		return globOneFile(rt, base, match)
	}
	type found struct {
		Entry
		mod time.Time
	}
	var matched []found
	s := newScan(ctx, rt)
	s.ignore(r.Dir, base, gitignore)
	err = s.run(base, func(d *dirHandle, p string, e fs.DirEntry) error {
		if !match(under(base, p)) {
			return nil
		}
		size, regular := s.statEntry(d, p, e) // 符号链接按目标统计, 越界项跳过
		if !regular {
			return nil
		}
		st, err := rt.Stat(p)
		if err != nil {
			return nil
		}
		matched = append(matched, found{Entry{Name: e.Name(), Path: relPath(p), Kind: "file", Size: size}, st.ModTime()})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	slices.SortFunc(matched, func(a, b found) int { return cmp.Or(b.mod.Compare(a.mod), strings.Compare(a.Path, b.Path)) })
	if len(matched) > MaxGlob {
		s.note("more than %d matches; only the first %d are listed", MaxGlob, MaxGlob)
		matched = matched[:MaxGlob]
	}
	out := make([]Entry, len(matched))
	for i, m := range matched {
		out[i] = m.Entry
	}
	return out, s.notice(), nil
}

// globMatcher 编译 doublestar 模式: 不含 "/" 匹配文件名, 含 "/" 匹配相对起点路径.
func globMatcher(what, pattern string) (func(rel string) bool, error) {
	pattern = filepath.ToSlash(pattern)
	if !doublestar.ValidatePattern(pattern) {
		return nil, invalidf("%s is not a valid glob pattern (an unclosed [ or {, or a trailing lone \\): %q", what, pattern)
	}
	if !strings.Contains(pattern, "/") {
		return func(rel string) bool { return doublestar.MatchUnvalidated(pattern, path.Base(rel)) }, nil
	}
	pattern = strings.TrimPrefix(pattern, "/")
	return func(rel string) bool { return doublestar.MatchUnvalidated(pattern, rel) }, nil
}

func under(base, p string) string {
	if base == "." {
		return p
	}
	return strings.TrimPrefix(p, base+"/")
}

func globOneFile(rt *os.Root, rel string, match func(string) bool) ([]Entry, string, error) {
	if !match(rel) {
		return []Entry{}, "", nil
	}
	f, st, err := openRegular(rt, rel)
	if err != nil {
		return []Entry{}, "", nil // 越界符号链接或非普通文件按未命中处理
	}
	f.Close()
	return []Entry{{Name: path.Base(rel), Path: relPath(rel), Kind: "file", Size: st.Size()}}, "", nil
}

// IsBinary 判断内容是否为二进制 (前 8000 字节含 NUL, 与 git 一致).
func IsBinary(data []byte) bool { return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 }
