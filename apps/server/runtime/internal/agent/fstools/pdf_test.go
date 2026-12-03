package fstools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// pdfWithPages 是一份有 n 页的最小 PDF.
func pdfWithPages(n int) []byte {
	var b bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	var kids []string
	for i := range n {
		kids = append(kids, fmt.Sprintf("%d 0 R", i+3))
	}
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for range n {
		obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> >>")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return b.Bytes()
}

// Read 的 pages 同 Claude Code: 超过 10 页的 PDF 要带 pages, 一次至多 20 页, 写法是一页或一段; 切出来的页成一份新的 PDF 交给模型.
func TestReadPDFPages(t *testing.T) {
	dir := t.TempDir()
	for name, n := range map[string]int{"short.pdf": 3, "long.pdf": 30} {
		if err := os.WriteFile(filepath.Join(dir, name), pdfWithPages(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := &fsx.Root{Dir: dir}
	ctx := context.Background()
	attached := func(t *testing.T, input string) (string, int) {
		t.Helper()
		res := call(t, ctx, "Read", input, root)
		if res.IsError || len(res.Media) != 1 || res.Media[0].MediaType != "application/pdf" {
			t.Fatalf("%s: %+v", input, res)
		}
		data, err := os.ReadFile(res.Media[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		n, err := api.PageCount(ctx, bytes.NewReader(data), tool.PDFConfig())
		if err != nil {
			t.Fatal(err)
		}
		if res.Media[0].Pages != n {
			t.Fatalf("%s: the attachment records %d pages, the snapshot has %d", input, res.Media[0].Pages, n)
		}
		return res.Output, n
	}
	if out, n := attached(t, `{"file_path":"short.pdf"}`); n != 3 || !strings.HasPrefix(out, "short.pdf (application/pdf") {
		t.Fatalf("a short PDF is read whole: %q, %d pages", out, n)
	}
	for _, c := range []struct {
		pages string
		n     int
		out   string
	}{
		{"2", 1, "PDF pages extracted: 1 page(s) from long.pdf (pages 2-2 of 30)"},
		{"5-12", 8, "PDF pages extracted: 8 page(s) from long.pdf (pages 5-12 of 30)"},
		{"11-30", 20, "PDF pages extracted: 20 page(s) from long.pdf (pages 11-30 of 30)"},
		{"25-", 6, "PDF pages extracted: 6 page(s) from long.pdf (pages 25-30 of 30)"},
		{"28-40", 3, "PDF pages extracted: 3 page(s) from long.pdf (pages 28-30 of 30)"},
	} {
		out, n := attached(t, `{"file_path":"long.pdf","pages":"`+c.pages+`"}`)
		if n != c.n || out != c.out+"; the content is attached to this result" {
			t.Errorf("pages %s: %q, %d pages", c.pages, out, n)
		}
	}
	for input, want := range map[string]string{
		`{"file_path":"long.pdf"}`:                `This PDF has 30 pages, which is too many to read at once. Use the pages parameter to read specific page ranges (e.g., pages: "1-5"). Maximum 20 pages per request.`,
		`{"file_path":"long.pdf","pages":"1-21"}`: `Page range "1-21" exceeds maximum of 20 pages per request. Please use a smaller range.`,
		`{"file_path":"long.pdf","pages":"5-"}`:   `Page range "5-" exceeds maximum of 20 pages per request. Please use a smaller range.`,
		`{"file_path":"long.pdf","pages":"1,3"}`:  `Invalid pages parameter: "1,3". Give one page ("3") or one range ("1-5"), not a list. To read several pages or ranges, read each one separately. Pages are 1-indexed.`,
		`{"file_path":"long.pdf","pages":"0"}`:    `Invalid pages parameter: "0".`,
		`{"file_path":"long.pdf","pages":"9-3"}`:  `Invalid pages parameter: "9-3".`,
		`{"file_path":"long.pdf","pages":"31"}`:   `This PDF has 30 pages; pages "31" starts after the last one.`,
		`{"file_path":"short.pdf","pages":"1-3"}`: ``,
	} {
		res := call(t, ctx, "Read", input, root)
		if want == "" {
			if res.IsError {
				t.Errorf("%s: %+v", input, res)
			}
			continue
		}
		if !res.IsError || !strings.HasPrefix(res.Output, want) || len(res.Media) != 0 {
			t.Errorf("%s: %+v, want %q", input, res, want)
		}
	}
}
