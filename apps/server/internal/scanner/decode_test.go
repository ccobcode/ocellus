package scanner

import (
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func encode(t *testing.T, e encoding.Encoding, s string) []byte {
	t.Helper()
	b, err := e.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeBodyFollowsDeclaredAndDetectedCharsets(t *testing.T) {
	const page = `<html><head><meta charset="gbk"><title>管理后台登录</title></head></html>`
	cases := []struct {
		name  string
		body  []byte
		ctype string
		want  string
	}{
		{"charset in Content-Type", encode(t, simplifiedchinese.GBK, "<title>管理后台登录</title>"), "text/html; charset=GBK", "<title>管理后台登录</title>"},
		{"charset in meta", encode(t, simplifiedchinese.GBK, page), "text/html", page},
		{"meta without Content-Type", encode(t, japanese.ShiftJIS, `<meta http-equiv="Content-Type" content="text/html; charset=Shift_JIS"><title>ログイン</title>`), "", `<meta http-equiv="Content-Type" content="text/html; charset=Shift_JIS"><title>ログイン</title>`},
		{"undeclared UTF-8 HTML", []byte("<title>管理后台</title>"), "text/html", "<title>管理后台</title>"},
		{"UTF-8 BOM", append([]byte{0xEF, 0xBB, 0xBF}, "<title>管理后台</title>"...), "text/html; charset=GBK", "<title>管理后台</title>"},
		{"JSON stays UTF-8", []byte(`{"msg":"管理后台"}`), "application/json", `{"msg":"管理后台"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(decodeBody(tc.body, tc.ctype)); got != tc.want {
				t.Fatalf("decodeBody = %q, want %q", got, tc.want)
			}
		})
	}
}
