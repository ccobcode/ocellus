// Package ctxml 编码交给模型的 XML 上下文标签: 自由文本放入 CDATA 原样保留, 标识放入属性或文本节点转义.
package ctxml

import (
	"encoding/xml"
	"fmt"
	"strings"
)

// CDATA 封装以 CDATA 节输出的纯文本元素 (如 <summary><![CDATA[...]]></summary>).
type CDATA struct {
	Text string `xml:",cdata"`
}

// Marshal 编码标签并将非 XML 合法控制字符替换为 U+FFFD (弥补 encoding/xml 对 CDATA 内控制字符不转义的问题); 编码失败直接 panic.
func Marshal(v any) string {
	out, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(fmt.Sprintf("ctxml: %v", err))
	}
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF {
			return r
		}
		return '�'
	}, string(out))
}
