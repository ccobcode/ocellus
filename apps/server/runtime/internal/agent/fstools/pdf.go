package fstools

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

const (
	pdfWholePages = 10
	pdfPages      = 20
	// pdfSource 放宽原始 PDF 读取上限, 以便按 pages 切出不超过 fsx.MaxPDF 的子集.
	pdfSource = 100 << 20
)

var pageRange = regexp.MustCompile(`^(\d{1,9})(?:\s*(-)\s*(\d{1,9})?)?$`)

// parsePages 解析 1 起始的页码范围 ("3", "1-5", "10-"); last 为 0 表示到末页.
func parsePages(s string) (first, last int, err error) {
	m := pageRange.FindStringSubmatch(strings.TrimSpace(s))
	if m != nil {
		first, _ = strconv.Atoi(m[1])
		switch {
		case m[3] != "":
			last, _ = strconv.Atoi(m[3])
		case m[2] == "":
			last = first
		}
	}
	if m == nil || first < 1 || last != 0 && last < first {
		return 0, 0, fmt.Errorf(`Invalid pages parameter: %q. Give one page ("3") or one range ("1-5"), not a list. To read several pages or ranges, read each one separately. Pages are 1-indexed.`, s)
	}
	if last != 0 && last-first+1 > pdfPages {
		return 0, 0, tooManyPages(s)
	}
	return first, last, nil
}

func tooManyPages(pages string) error {
	return fmt.Errorf("Page range %q exceeds maximum of %d pages per request. Please use a smaller range.", pages, pdfPages)
}

// readPDF 按页数与体积限制整份或切页输出 PDF, 并经 tool.SaveMedia 冻结快照.
func readPDF(ctx context.Context, ws tool.Workspace, at fsx.Spot, data []byte, pages string) tool.Result {
	const usePages = `Use the pages parameter to read specific page ranges (e.g., pages: "1-5"). Maximum %d pages per request.`
	count, countErr := tool.PDFPages(ctx, data)
	if pages == "" {
		switch {
		case countErr == nil && count > pdfWholePages:
			return tool.Errorf("This PDF has %d pages, which is too many to read at once. "+usePages, count, pdfPages)
		case len(data) > fsx.MaxPDF:
			return tool.Errorf("This PDF is %d bytes, more than the %d that can be read at once. "+usePages, len(data), fsx.MaxPDF, pdfPages)
		}
		return attach(ws, "application/pdf", data, fmt.Sprintf("%s (application/pdf, %d bytes)", at.Label, len(data)))
	}
	first, last, err := parsePages(pages)
	if err != nil {
		return tool.Errorf("%v", err)
	}
	if countErr != nil {
		return tool.Errorf("cannot split this PDF into pages: %v", countErr)
	}
	if first > count {
		return tool.Errorf("This PDF has %d pages; pages %q starts after the last one.", count, pages)
	}
	if last == 0 || last > count {
		last = count
	}
	if last-first+1 > pdfPages {
		return tool.Errorf("%v", tooManyPages(pages))
	}
	var out bytes.Buffer
	if err := api.Trim(ctx, bytes.NewReader(data), &out, []string{fmt.Sprintf("%d-%d", first, last)}, tool.PDFConfig()); err != nil {
		return tool.Errorf("cannot split this PDF into pages: %v", err)
	}
	if out.Len() > fsx.MaxPDF {
		return tool.Errorf("pages %d-%d of this PDF come to %d bytes, more than the %d that can be read at once; ask for fewer pages", first, last, out.Len(), fsx.MaxPDF)
	}
	return attach(ws, "application/pdf", out.Bytes(),
		fmt.Sprintf("PDF pages extracted: %d page(s) from %s (pages %d-%d of %d)", last-first+1, at.Label, first, last, count))
}

func attach(ws tool.Workspace, mediaType string, data []byte, what string) tool.Result {
	m, err := tool.SaveMedia(ws, mediaType, data)
	if err != nil {
		return tool.Errorf("%v", err)
	}
	return tool.Result{Output: what + "; the content is attached to this result", Media: []tool.Media{m}}
}
