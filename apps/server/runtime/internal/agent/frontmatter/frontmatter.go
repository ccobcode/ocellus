// Package frontmatter 解析 Markdown 文件开头的 YAML frontmatter (以 --- 围栏界定), 供 Skill 与记忆主题文件共用.
package frontmatter

import (
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	ErrMissing  = errors.New("the first line must be the --- of a YAML frontmatter")
	ErrUnclosed = errors.New("the frontmatter has no closing ---")
)

// Split 拆分 YAML frontmatter 与正文; 允许前导 UTF-8 BOM, \r\n 换行与 --- 行尾空白.
func Split(content string) (header, body string, err error) {
	first, rest, _ := strings.Cut(strings.TrimPrefix(content, "\ufeff"), "\n")
	if !fence(first) {
		return "", "", ErrMissing
	}
	for at := 0; ; {
		line, after, more := strings.Cut(rest[at:], "\n")
		if fence(line) {
			return rest[:at], after, nil
		}
		if !more {
			return "", "", ErrUnclosed
		}
		at += len(line) + 1
	}
}

func fence(line string) bool { return strings.TrimRight(line, " \t\r") == "---" }

// Parse 拆分并将 YAML frontmatter 解码至 out, 返回正文.
func Parse(content string, out any) (body string, err error) {
	header, body, err := Split(content)
	if err != nil {
		return "", err
	}
	if err := yaml.Unmarshal([]byte(header), out); err != nil {
		return "", fmt.Errorf("frontmatter: %w", err)
	}
	return body, nil
}
