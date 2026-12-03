package fsx

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

const grepColumns = 500

type GrepOptions struct {
	Pattern       string
	Path          string
	Globs         []string
	IgnoreCase    bool
	Multiline     bool // 允许 . 跨行匹配, ^ 与 $ 按行首尾匹配
	Lines         bool // 为真时返回命中行与上下文行, 否则仅计命中行数
	OnlyMatching  bool // Lines 为真时仅输出每处命中子串
	Before, After int
	GitIgnore     bool
}

type GrepFile struct {
	Path    string
	Matches int
	ModTime time.Time
	Lines   []GrepLine
}

type GrepLine struct {
	Line  int
	Text  string
	Match bool
}

// Grep 按 Go 正则搜索文件内容 (跳过默认排除项, 可选 gitignore, 二进制与超过 MaxGrepFile 的文件), 返回匹配列表与截断提示.
func (r *Root) Grep(ctx context.Context, o GrepOptions) ([]GrepFile, string, error) {
	flags := ""
	if o.IgnoreCase {
		flags += "i"
	}
	if o.Multiline {
		flags += "ms"
	}
	expr := o.Pattern
	if flags != "" {
		expr = "(?" + flags + ")" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, "", fmt.Errorf("pattern is not a valid regular expression (Go regexp syntax): %w", err)
	}
	var match []func(string) bool
	for _, g := range o.Globs {
		m, err := globMatcher("glob", g)
		if err != nil {
			return nil, "", err
		}
		match = append(match, m)
	}
	base, err := r.Resolve(o.Path)
	if err != nil {
		return nil, "", err
	}
	rt, err := r.open()
	if err != nil {
		return nil, "", err
	}
	defer rt.Close()
	// 单文件直接搜索
	if st, statErr := rt.Stat(base); statErr == nil && !st.IsDir() {
		f, notice := grepOneFile(rt, base, re, o)
		if f == nil {
			return []GrepFile{}, notice, nil
		}
		return []GrepFile{*f}, notice, nil
	}
	out := []GrepFile{}
	lines := 0
	s := newScan(ctx, rt)
	s.ignore(r.Dir, base, o.GitIgnore)
	err = s.run(base, func(d *dirHandle, p string, e fs.DirEntry) error {
		for _, m := range match {
			if !m(under(base, p)) {
				return nil
			}
		}
		f, st, err := s.openEntry(d, p, e) // 符号链接按目标校验, 越界项跳过
		if err != nil || st.Size() > MaxGrepFile {
			if f != nil {
				f.Close()
			}
			return nil
		}
		defer f.Close()
		found, err := grepFile(f, relPath(p), st.ModTime(), re, o)
		switch {
		case err != nil:
			s.note("%s could not be read: %v", relPath(p), err)
		case found != nil:
			out = append(out, *found)
			if lines += len(found.Lines); lines > MaxGrepLines {
				s.note("more than %d lines of output; the remaining files were not searched", MaxGrepLines)
				return io.EOF
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, s.notice(), nil
}

func grepOneFile(rt *os.Root, rel string, re *regexp.Regexp, o GrepOptions) (*GrepFile, string) {
	f, st, err := openRegular(rt, rel)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	if st.Size() > MaxGrepFile {
		return nil, fmt.Sprintf("the file is larger than %d bytes and was not searched", MaxGrepFile)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxGrepFile))
	switch {
	case err != nil:
		return nil, fmt.Sprintf("the file could not be read: %v", err)
	case IsBinary(data):
		return nil, "binary file, not searched"
	}
	return grepText(string(data), relPath(rel), st.ModTime(), re, o), ""
}

func grepFile(f io.Reader, rel string, mod time.Time, re *regexp.Regexp, o GrepOptions) (*GrepFile, error) {
	data, err := io.ReadAll(io.LimitReader(f, MaxGrepFile))
	if err != nil {
		return nil, err
	}
	if IsBinary(data) {
		return nil, nil
	}
	return grepText(string(data), rel, mod, re, o), nil
}

func grepText(text, rel string, mod time.Time, re *regexp.Regexp, o GrepOptions) *GrepFile {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // 剔除末尾换行产生的空段
	}
	hit := make([]bool, len(lines))
	var parts map[int][]string
	if o.Lines && o.OnlyMatching {
		parts = map[int][]string{}
	}
	if o.Multiline {
		var starts []int
		for i, at := 0, 0; i < len(lines); i++ {
			starts = append(starts, at)
			at += len(lines[i]) + 1
		}
		lineAt := func(off int) int { return sort.SearchInts(starts, off+1) - 1 }
		for _, m := range re.FindAllStringIndex(text, -1) {
			first, last := lineAt(m[0]), min(lineAt(max(m[0], m[1]-1)), len(lines)-1)
			for i := first; i <= last; i++ {
				hit[i] = true
			}
			if parts != nil {
				for k, piece := range strings.Split(text[m[0]:m[1]], "\n") {
					if piece != "" && first+k < len(lines) {
						parts[first+k] = append(parts[first+k], piece)
					}
				}
			}
		}
	} else {
		for i, line := range lines {
			if parts == nil {
				hit[i] = re.MatchString(line)
				continue
			}
			for _, piece := range re.FindAllString(line, -1) {
				hit[i] = true
				if piece != "" {
					parts[i] = append(parts[i], piece)
				}
			}
		}
	}
	out := GrepFile{Path: rel, ModTime: mod}
	for _, h := range hit {
		if h {
			out.Matches++
		}
	}
	if out.Matches == 0 {
		return nil
	}
	if !o.Lines {
		return &out
	}
	near := make([]bool, len(lines))
	for i, h := range hit {
		if h {
			for k := max(0, i-o.Before); k <= min(len(lines)-1, i+o.After); k++ {
				near[k] = true
			}
		}
	}
	text1 := func(s string) string { return clip.Runes(strings.TrimSuffix(s, "\r"), grepColumns) }
	for i, line := range lines {
		switch {
		case hit[i] && parts != nil:
			for _, piece := range parts[i] {
				out.Lines = append(out.Lines, GrepLine{Line: i + 1, Text: text1(piece), Match: true})
			}
		case hit[i]:
			out.Lines = append(out.Lines, GrepLine{Line: i + 1, Text: text1(line), Match: true})
		case near[i]:
			out.Lines = append(out.Lines, GrepLine{Line: i + 1, Text: text1(line)})
		}
	}
	return &out
}
