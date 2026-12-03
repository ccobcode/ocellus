package clip

import (
	"testing"
	"unicode/utf8"
)

func TestRunesKeepsAtMostNCharactersIncludingTheMark(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"hello", 5, "hello"},
		{"hello", 4, "hel…"},
		{"你好世界", 3, "你好…"},
		{"hello", 0, "hello"},
		{"hello", 1, "…"},
		{"", 3, ""},
	} {
		got := Runes(c.s, c.n)
		if got != c.want {
			t.Errorf("Runes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if c.n > 0 && utf8.RuneCountInString(got) > c.n {
			t.Errorf("Runes(%q, %d) has %d characters", c.s, c.n, utf8.RuneCountInString(got))
		}
	}
}
