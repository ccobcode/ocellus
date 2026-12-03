package store

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanTextReplacesNULAndBadUTF8WithoutTruncating(t *testing.T) {
	long := strings.Repeat("长", 5000)
	for in, want := range map[string]string{
		"":                   "",
		"干净的 clean":          "干净的 clean",
		"a\x00b":             "a\uFFFDb",
		"a\xffb":             "a\uFFFDb",
		"\x00\x00":           "\uFFFD\uFFFD",
		"x\xc3(y":            "x\uFFFD(y",
		"尾巴\xe4\xb8":         "尾巴\uFFFD",
		long + "\x00" + long: long + "\uFFFD" + long, // 不截断 (截断只用于错误列)
	} {
		if got := CleanText(in); got != want {
			t.Errorf("CleanText(%q...) = %q..., want %q...", in[:min(len(in), 12)], got[:min(len(got), 12)], want[:min(len(want), 12)])
		}
	}
	if c := CleanErrorText(long); len(c) > maxErrorTextBytes+3 || !utf8.ValidString(c) {
		t.Errorf("错误文本要截断: %d 字节", len(c))
	}
}

func TestCleanJSON(t *testing.T) {
	decode := func(t *testing.T, raw []byte) any {
		t.Helper()
		var v any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("清洗之后不是合法 JSON: %v\n%s", err, raw)
		}
		return v
	}
	cases := []struct{ name, in, want string }{
		{"转义的 NUL", `{"a":"x\u0000y"}`, `{"a":"x` + "\uFFFD" + `y"}`},
		{"键里的 NUL", `{"k\u0000":1}`, `{"k` + "\uFFFD" + `":1}`},
		{"孤立的高代理", `["a\ud800b"]`, `["a` + "\uFFFD" + `b"]`},
		{"孤立的低代理 (大写)", `["a\uDC00b"]`, `["a` + "\uFFFD" + `b"]`},
		{"成对的代理保留", `["😀"]`, "[\"😀\"]"},
		{"嵌套", `{"a":[{"b":"\u0000"}],"c":{"d":"\u0000"}}`, `{"a":[{"b":"` + "\uFFFD" + `"}],"c":{"d":"` + "\uFFFD" + `"}}`},
		{"数字不丢精度", `{"n":12345678901234567890,"f":1.50,"s":"\u0000"}`, `{"f":1.50,"n":12345678901234567890,"s":"` + "\uFFFD" + `"}`},
		{"字符串里的非法 UTF-8 字节", "[\"a\xffb\"]", `["a` + "\uFFFD" + `b"]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CleanJSON([]byte(c.in))
			if string(got) != c.want {
				t.Errorf("CleanJSON(%s) = %s, want %s", c.in, got, c.want)
			}
			decode(t, got)
			if bytes.Contains(got, []byte(`\u0000`)) {
				t.Errorf("清洗之后还有 \\u0000: %s", got)
			}
		})
	}
	// 快路径: 干净的 JSON 原样返回 (同一块内存), 包括 HTML 转义 (<) 和转义的反斜杠后面的 u0000 (那是字面文字, 不是转义).
	for _, in := range []string{
		`{"a":"x"}`, `{"html":"<b>"}`, `{"lit":"\\u0000"}`, `{"cn":"中文"}`, `[1,2,3]`, `"x"`, `null`,
	} {
		b := []byte(in)
		if got := CleanJSON(b); &got[0] != &b[0] {
			t.Errorf("干净的 JSON 要走快路径原样返回: %s", in)
		}
	}
	// 不是合法 JSON 的原样返回 (让库去拒绝, 那是调用方的 bug).
	if got := CleanJSON([]byte(`{"a":`)); string(got) != `{"a":` {
		t.Errorf("不是合法 JSON: %s", got)
	}
	if got := CleanJSON([]byte(`{"a":1} {"b":"\u0000"}`)); !strings.Contains(string(got), `\u0000`) {
		t.Errorf("多个 JSON 值不是一个 JSON: 原样返回: %s", got)
	}
}

func TestCleanArgsCleansTextAndJSONAndEncodesSlices(t *testing.T) {
	type role string
	raw := json.RawMessage(`{"a":"\u0000"}`)
	nilStr := (*string)(nil)
	args := []any{int64(7), "ok", "a\x00", role("r\xff"), raw, []byte(`["\u0000"]`), []byte("not json \x00"), nil, true,
		[]int64{1, 2}, rawBytes(`["\u0000"]`), []string{"a", `b"c`}, []int64{}, json.RawMessage(nil), []byte(nil), nilStr,
		[]int64(nil), []string(nil)}
	got := cleanArgs(args)
	if got[0] != int64(7) || got[1] != "ok" || got[2] != "a\uFFFD" || got[3] != "r\uFFFD" {
		t.Fatalf("文本: %v", got[:4])
	}
	// JSON (json.RawMessage 与 []byte) 清洗后按文本传; 不是合法 JSON 的原样按文本传, 由库的 JSON 列拒绝.
	if got[4] != `{"a":"`+"\uFFFD"+`"}` || got[5] != `["`+"\uFFFD"+`"]` || got[6] != "not json \x00" {
		t.Fatalf("JSON 按文本传: %#v %#v %#v", got[4], got[5], got[6])
	}
	if got[7] != nil || got[8] != true {
		t.Fatalf("别的类型原样: %#v %#v", got[7], got[8])
	}
	// 一组值作数组传 (nil 是空数组), 字符串逐个清洗.
	if !reflect.DeepEqual(got[9], []int64{1, 2}) || !reflect.DeepEqual(got[11], []string{"a", `b"c`}) || !reflect.DeepEqual(got[12], []int64{}) ||
		!reflect.DeepEqual(got[16], []int64{}) || !reflect.DeepEqual(got[17], []string{}) {
		t.Fatalf("一组值按数组传: %#v %#v %#v %#v %#v", got[9], got[11], got[12], got[16], got[17])
	}
	// rawBytes 按字节原样作 BYTEA 传.
	if b, ok := got[10].([]byte); !ok || string(b) != `["\u0000"]` {
		t.Fatalf("BYTEA 的原始字节原样: %#v", got[10])
	}
	// nil 的 JSON 是 NULL; nil 的 *string 原样 (驱动按 NULL 写).
	if got[13] != nil || got[14] != nil || got[15] != nilStr {
		t.Fatalf("nil 的 JSON 是 NULL: %#v %#v %#v", got[13], got[14], got[15])
	}
	// 传入的参数原样不动 (调用方还要用).
	if args[2] != "a\x00" || string(raw) != `{"a":"\u0000"}` {
		t.Fatal("清洗不能改调用方的参数")
	}
	if clean := []any{int64(1), "x"}; &cleanArgs(clean)[0] != &clean[0] {
		t.Fatal("没有要改的参数就不分配")
	}
}
