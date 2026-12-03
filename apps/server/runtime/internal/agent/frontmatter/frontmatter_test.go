package frontmatter

import (
	"errors"
	"testing"
)

// 拆 frontmatter: 认 BOM, \r\n, 空的 frontmatter, 行尾空白, 以及作为最后一行 (后面没有换行) 的结束 ---.
func TestSplit(t *testing.T) {
	for _, c := range []struct {
		in, header, body string
		err              error
	}{
		{"---\nname: a\n---\nbody\n", "name: a\n", "body\n", nil},
		{"\xef\xbb\xbf---\nname: a\n---\nbody", "name: a\n", "body", nil},
		{"---\r\nname: a\r\n---\r\nbody\r\n", "name: a\r\n", "body\r\n", nil},
		{"---\n---\nbody", "", "body", nil},
		{"--- \nname: a\n---\t\n", "name: a\n", "", nil},
		{"---\nname: a\n---", "name: a\n", "", nil},
		{"---\nname: a\n--- x\nbody", "", "", ErrUnclosed},
		{"---", "", "", ErrUnclosed},
		{"---\nname: a\n", "", "", ErrUnclosed},
		{"name: a\n---\n", "", "", ErrMissing},
		{"", "", "", ErrMissing},
	} {
		header, body, err := Split(c.in)
		if header != c.header || body != c.body || !errors.Is(err, c.err) {
			t.Errorf("Split(%q) = %q, %q, %v; want %q, %q, %v", c.in, header, body, err, c.header, c.body, c.err)
		}
	}
}

// Parse 按 YAML 解 frontmatter, 返回正文; YAML 不合法时报错.
func TestParse(t *testing.T) {
	var meta struct {
		Name string `yaml:"name"`
	}
	body, err := Parse("\xef\xbb\xbf---\r\nname: \"a b\"\r\n---", &meta)
	if err != nil || meta.Name != "a b" || body != "" {
		t.Fatalf("Parse = %q, %+v, %v", body, meta, err)
	}
	if _, err := Parse("---\nname: [\n---\n", &meta); err == nil {
		t.Fatal("YAML 不合法应报错")
	}
}
