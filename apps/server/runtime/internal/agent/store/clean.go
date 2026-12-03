package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"
)

// 写入参数经 cleaningQ 统一清洗: 文本与 JSON 中的 NUL, 非法 UTF-8, \u0000 转义及孤立代理对替换为 U+FFFD.

// CleanText 将 NUL 与非法 UTF-8 替换为 U+FFFD, 合法字符串零分配原样返回.
func CleanText(s string) string {
	if strings.IndexByte(s, 0) < 0 && utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", "\uFFFD"), "\uFFFD")
}

// CleanJSON 清洗 JSON 字符串与对象键中的非法序列 (\u0000, 孤立代理对, 非法 UTF-8); 合法载荷走零解码快路径, 非法 JSON 原样透传由数据库 JSON 列拒绝.
func CleanJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	if utf8.Valid(raw) && !hasRiskyEscape(raw) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	if _, err := dec.Token(); err == nil { // 拒绝尾随多余 token
		return raw
	}
	v = cleanValue(v)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return raw
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// hasRiskyEscape 检测 JSON 字节中是否包含 \u0000 或 \ud800-\udfff 代理对转义.
func hasRiskyEscape(raw []byte) bool {
	for i := 0; i+5 < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if raw[i+1] == '\\' { // 跳过转义反斜杠
			i++
			continue
		}
		if raw[i+1] != 'u' {
			continue
		}
		h := raw[i+2 : i+6]
		if string(h) == "0000" {
			return true
		}
		if (h[0] == 'd' || h[0] == 'D') && (h[1] >= '8' && h[1] <= '9' || h[1] >= 'a' && h[1] <= 'f' || h[1] >= 'A' && h[1] <= 'F') {
			return true
		}
	}
	return false
}

func cleanValue(v any) any {
	switch x := v.(type) {
	case string:
		return CleanText(x)
	case []any:
		for i := range x {
			x[i] = cleanValue(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[CleanText(k)] = cleanValue(e)
		}
		return out
	}
	return v
}

// rawBytes 标记 BYTEA 原始二进制参数, cleaningQ 跳过文本清洗.
type rawBytes []byte

// cleaningQ 包装 *sql.DB/*sql.Tx 统一清洗参数: 文本走 CleanText, json.RawMessage/[]byte 走 CleanJSON 并转文本, rawBytes 原样传 BYTEA.
type cleaningQ struct{ q q }

func (c cleaningQ) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.q.ExecContext(ctx, query, cleanArgs(args)...)
}

func (c cleaningQ) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.q.QueryContext(ctx, query, cleanArgs(args)...)
}

func (c cleaningQ) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return c.q.QueryRowContext(ctx, query, cleanArgs(args)...)
}

func cleanArgs(args []any) []any {
	var out []any
	for i, a := range args {
		c, changed := cleanArg(a)
		if changed && out == nil {
			out = append([]any(nil), args...)
		}
		if changed {
			out[i] = c
		}
	}
	if out == nil {
		return args
	}
	return out
}

func cleanArg(a any) (any, bool) {
	switch v := a.(type) {
	case nil, int, int32, int64, bool, float64:
		return a, false
	case string:
		c := CleanText(v)
		return c, c != v
	case *string:
		if v == nil {
			return a, false
		}
		c := CleanText(*v)
		return &c, c != *v
	case json.RawMessage: // 按文本传递以匹配 JSON 列 ([]byte 会编码为 BYTEA)
		if v == nil {
			return nil, true
		}
		return string(CleanJSON(v)), true
	case []byte:
		if v == nil {
			return nil, true
		}
		return string(CleanJSON(v)), true
	case rawBytes:
		return []byte(v), true
	case []int64: // nil 转为空数组, 避免 PostgreSQL ANY/ALL(NULL) 语义异常
		if v == nil {
			return []int64{}, true
		}
		return a, false
	case []string:
		out := make([]string, len(v))
		for i, e := range v {
			out[i] = CleanText(e)
		}
		return out, true
	}
	if rv := reflect.ValueOf(a); rv.Kind() == reflect.String { // 自定义字符串底层类型
		s := rv.String()
		c := CleanText(s)
		return c, c != s
	}
	return a, false
}

const maxErrorTextBytes = 2000

// CleanErrorText 清洗错误文本并按 UTF-8 字符边界截断至 maxErrorTextBytes.
func CleanErrorText(s string) string {
	s = CleanText(s)
	if len(s) <= maxErrorTextBytes {
		return s
	}
	cut := maxErrorTextBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
