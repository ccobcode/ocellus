package fsx

import (
	"cmp"
	"context"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Find 按五档相关性 (文件名前缀/包含/子序列, 相对路径包含/子序列) 检索文件, 同档按紧凑度与修改时间排序, 跳过默认排除项与可选 gitignore.
func (r *Root) Find(ctx context.Context, query string, limit int, gitignore bool) ([]Entry, error) {
	rt, err := r.open()
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	q := strings.ToLower(strings.TrimSpace(query))
	loose := strings.Join(strings.Fields(q), "")
	type hit struct {
		Entry
		rank, span int
		mod        time.Time
	}
	var hits []hit
	s := newScan(ctx, rt)
	s.ignore(r.Dir, ".", gitignore)
	err = s.run(".", func(d *dirHandle, p string, e fs.DirEntry) error {
		rank, span := 0, 0
		if q != "" {
			name, rel := strings.ToLower(e.Name()), strings.ToLower(p)
			var found bool
			switch {
			case strings.HasPrefix(name, q):
			case strings.Contains(name, q):
				rank = 1
			default:
				if span, found = inOrder(name, loose); found {
					rank = 2
				} else if strings.Contains(rel, q) {
					rank = 3
				} else if span, found = inOrder(rel, loose); found {
					rank = 4
				} else {
					return nil
				}
			}
		}
		size, regular := s.statEntry(d, p, e)
		if !regular {
			return nil
		}
		st, err := rt.Stat(p)
		if err != nil {
			return nil
		}
		hits = append(hits, hit{Entry{Name: e.Name(), Path: relPath(p), Kind: "file", Size: size}, rank, span, st.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.span, b.span), b.mod.Compare(a.mod), strings.Compare(a.Path, b.Path))
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Entry, len(hits))
	for i, h := range hits {
		out[i] = h.Entry
	}
	return out, nil
}

// inOrder 检查 q 各字符是否按序出现在 s 中, 返回匹配跨度 (字节数).
func inOrder(s, q string) (span int, ok bool) {
	if q == "" {
		return 0, false
	}
	first, rest := -1, q
	for at, c := range s {
		r, size := utf8.DecodeRuneInString(rest)
		if c != r {
			continue
		}
		if first < 0 {
			first = at
		}
		if rest = rest[size:]; rest == "" {
			return at - first, true
		}
	}
	return 0, false
}
