package contrib

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ccobcode/ocellus/runtime/internal/locale"
)

// Text 表示插件清单中的双语文本, 支持单字符串或 {"en": ..., "zh-CN": ...} 两种 JSON 形式.
type Text struct {
	En string
	Zh string
	// Object 记录源 JSON 为双语对象形式, 序列化时保持同一形态.
	Object bool
}

func TextOf(s string) Text { return Text{En: s, Zh: s} }

// In 按语言取文本, 缺失时回退另一种语言; 非 en 语言 (含空串) 优先取 zh-CN.
func (t Text) In(lang string) string {
	if lang == locale.En {
		if t.En != "" {
			return t.En
		}
		return t.Zh
	}
	if t.Zh != "" {
		return t.Zh
	}
	return t.En
}

func (t Text) Default() string { return t.In("") }

func (t Text) IsZero() bool { return t.En == "" && t.Zh == "" }

func (t *Text) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		*t = Text{}
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		*t = TextOf(s)
		return nil
	}
	var obj map[string]string
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("a name is a string or {\"en\": ..., \"zh-CN\": ...}: %w", err)
	}
	for k := range obj {
		if k != locale.En && k != locale.ZhCN {
			return fmt.Errorf("a name's languages are %s and %s, got %q", locale.En, locale.ZhCN, k)
		}
	}
	if obj[locale.En] == "" || obj[locale.ZhCN] == "" {
		return fmt.Errorf("a name written as an object needs both %s and %s", locale.En, locale.ZhCN)
	}
	*t = Text{En: obj[locale.En], Zh: obj[locale.ZhCN], Object: true}
	return nil
}

func (t Text) MarshalJSON() ([]byte, error) {
	if t.Object {
		return json.Marshal(map[string]string{locale.En: t.En, locale.ZhCN: t.Zh})
	}
	return json.Marshal(t.Default())
}

type localeKey struct{}

// WithLocale 将合法的界面语言 (en 或 zh-CN) 写入 ctx, 非法值返回原 ctx.
func WithLocale(ctx context.Context, lang string) context.Context {
	if locale.Exact(lang) == "" {
		return ctx
	}
	return context.WithValue(ctx, localeKey{}, lang)
}

func LocaleOf(ctx context.Context) string {
	l, _ := ctx.Value(localeKey{}).(string)
	return l
}

// RequestLocale 提取请求头 locale.Header 中的精确界面语言, 其余返回空串.
func RequestLocale(r *http.Request) string {
	return locale.Exact(r.Header.Get(locale.Header))
}
