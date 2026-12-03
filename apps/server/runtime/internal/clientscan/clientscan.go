// Package clientscan 按正则扫描控制台源码 (apps/web/src) 中的 /api/v1 调用, 供路由测试核对.
// 跳过以 DOC 结尾的文档常量; 未识别出方法时仅校验路径存在.
package clientscan

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Call struct {
	File   string // 相对扫描根
	Line   int
	Method string // HTTP 方法; 空串表示未识别
	Path   string // 已去查询串, ${...} 替换为 "{}"
}

// Concrete 将路径占位段 "{}" 替换为 "1", 供 http.ServeMux 匹配.
func (c Call) Concrete() string { return strings.ReplaceAll(c.Path, "{}", "1") }

func (c Call) String() string {
	m := c.Method
	if m == "" {
		m = "*"
	}
	return fmt.Sprintf("%s:%d %s %s", c.File, c.Line, m, c.Path)
}

var (
	pathRe   = regexp.MustCompile(`(?:/api/v1|\$\{AGENT\}|\$\{EDITOR\}|\$\{PLUGINS\}|\$\{base\})(?:/(?:[\w.-]+|\$\{[^{}]*\}))*`)
	exprRe   = regexp.MustCompile(`\$\{[^{}]*\}`)
	baseRe   = regexp.MustCompile("const base = `([^`]*)`")
	attrRe   = regexp.MustCompile(`\w="$`) // 过滤 JSX 文本属性
	calleeRe = regexp.MustCompile("(\\w+)(?:<[^()<>]*>)?\\(\\s*(?:[\\w.]+(?:\\s*[<>]=?\\s*\\w+)?\\s*\\?\\s*)?[\"'`]$")
	methodRe = regexp.MustCompile(`["'](GET|POST|PUT|PATCH|DELETE)["']`)
	optionRe = regexp.MustCompile(`method:\s*["'](GET|POST|PUT|PATCH|DELETE)["']`)
	// 匹配以 DOC 结尾的模板字符串文档常量
	docRe = regexp.MustCompile("(?s)const\\s+\\w*DOC\\s*=\\s*`(?:[^`\\\\]|\\\\.)*`")
)

// ScanSource 扫描单份源码中的 /api/v1 调用, 跳过注释, 常量定义, 前缀字面量与文档常量.
func ScanSource(file, src string) []Call {
	src = docRe.ReplaceAllStringFunc(src, blankOut)
	base := ""
	if m := baseRe.FindStringSubmatch(src); m != nil {
		base = m[1]
	}
	var out []Call
	off := 0
	for n, line := range strings.Split(src, "\n") {
		lineOff := off
		off += len(line) + 1
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "{/*") || strings.Contains(line, "const AGENT =") || strings.Contains(line, "const EDITOR =") || strings.Contains(line, "const PLUGINS =") {
			continue
		}
		for _, m := range pathRe.FindAllStringIndex(line, -1) {
			start, end := lineOff+m[0], lineOff+m[1]
			before := src[max(0, start-200):start]
			if attrRe.MatchString(before) || strings.HasPrefix(src[end:], "/") {
				continue
			}
			path := strings.NewReplacer("${base}", base, "${AGENT}", "/api/v1/agent", "${EDITOR}", "/api/v1/editor", "${PLUGINS}", "/api/v1/plugins").Replace(line[m[0]:m[1]])
			out = append(out, Call{File: file, Line: n + 1, Path: exprRe.ReplaceAllString(path, "{}"),
				Method: methodOf(before, src[end:min(len(src), end+200)])})
		}
	}
	return out
}

// blankOut 将非换行字符替换为空格以保持后续行号.
func blankOut(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, s)
}

// methodOf 根据字面量前后的调用形态推断 HTTP 方法.
func methodOf(before, after string) string {
	m := calleeRe.FindStringSubmatch(before)
	if m == nil {
		return ""
	}
	switch m[1] {
	case "useList", "useFetch", "fetchOnce", "streamEvents":
		return "GET"
	case "deleteRow":
		return "DELETE"
	case "saveRow", "apiSend", "command": // 路径后面的下一个方法字符串
		if s := methodRe.FindStringSubmatch(after); s != nil {
			return s[1]
		}
	case "apiFetch", "apiJSON", "fetch", "pluginSend": // 选项里的 method:, 缺省 GET
		if s := optionRe.FindStringSubmatch(after); s != nil {
			return s[1]
		}
		return "GET"
	}
	return ""
}

// Scan 递归扫描 root 下的 .ts 与 .tsx 文件 (跳过 node_modules).
func Scan(root string) ([]Call, error) {
	var out []Call
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".ts" && ext != ".tsx" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, ScanSource(filepath.ToSlash(rel), string(b))...)
		return nil
	})
	return out, err
}

type Router interface {
	Handler(r *http.Request) (h http.Handler, pattern string)
}

// Routed 检查路由表是否匹配调用 c (仅匹配路由); 方法未识别时任一标准方法命中即返回 true.
func Routed(routes Router, c Call, prefix string) bool {
	methods := []string{c.Method}
	if c.Method == "" {
		methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	}
	for _, m := range methods {
		if r, err := http.NewRequest(m, strings.TrimPrefix(c.Concrete(), prefix), nil); err == nil {
			if _, pattern := routes.Handler(r); pattern != "" {
				return true
			}
		}
	}
	return false
}
