package asset

import "testing"

func TestExtractHTMLTitle(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"entities and whitespace", "<html><head><TITLE lang=\"en\">\n  GitLab &amp; Sign in \t</TITLE></head></html>", "GitLab & Sign in"},
		{"title inside a comment is skipped", "<!-- <title>old</title> --><title>new</title>", "new"},
		{"title inside a script is skipped", "<script>var s = '<title>fake</title>';</script><title>real</title>", "real"},
		{"markup inside title is text", "<title>a <b>b</b></title>", "a <b>b</b>"},
		{"no title", "<html><body>hi</body></html>", ""},
		{"empty title", "<title></title>", ""},
		{"not html", "{\"ok\":true}", ""},
		{"empty body", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractHTMLTitle(tc.body); got != tc.want {
				t.Fatalf("ExtractHTMLTitle(%q) = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}
