// Package clip 按 Unicode 字符数截断字符串并追加省略号.
package clip

import "unicode/utf8"

const Mark = "…"

// Runes 将 s 截断至多 n 个字符 (含 Mark); n <= 0 或未超限时原样返回.
func Runes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + Mark
}
