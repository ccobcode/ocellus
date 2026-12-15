// Package webfetch 实现 WebFetch 工具: 经 Workspace.Fetch 抓取网页转 Markdown 后交由单轮模型作答, 二进制内容保存至工作空间.
package webfetch

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

const (
	answerTimeout = 3 * time.Minute
	// maxContent 为传给单轮模型作答的网页正文上限 (字符), 超长全文另存工作空间.
	maxContent = 100_000
	Dir        = layout.Fetch
	UsageKind  = "web_fetch"
)

// Ask 使用指定会话的模型执行单轮补全并将用量计入该会话.
type Ask func(ctx context.Context, sessionID int64, prompt string) (string, error)

func Register(reg *tool.Registry, ask Ask) error { return reg.Register(def(ask)) }

type input struct {
	URL    string `json:"url" jsonschema:"The URL to fetch content from"`
	Prompt string `json:"prompt" jsonschema:"The prompt to run on the fetched content"`
}

func def(ask Ask) tool.Def {
	return tool.Typed(tool.Def{
		Name: "WebFetch",
		Description: "Fetches a URL, converts the page to markdown, and answers `prompt` against it using this session's model.\n" +
			"- Fails on authenticated/private URLs — use an authenticated MCP tool or `gh` for those instead.\n" +
			"- A page longer than 100000 characters is answered from its start; the full text is saved in the ocellus directory's " + Dir + "/ and the result says where.\n" +
			"- Binary content (images, PDFs and the like) is saved in the ocellus directory's " + Dir + "/ instead of answered; the result says where, view it with Read.",
		ReadOnly: true,
		Timeout:  web.Timeout + answerTimeout,
	}, func(ctx context.Context, env tool.Env, a input) tool.Result {
		p, err := env.Workspace().Fetch(ctx, a.URL)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		lead := ""
		if p.Redirected {
			lead = "Redirected to " + p.URL + ".\n\n"
		}
		if p.Code >= 400 {
			return tool.Errorf("%sRequest failed with status %s", lead, p.Status)
		}
		if !textual(p.MediaType) {
			saved, err := save(env, p.URL, p.MediaType, p.Body)
			if err != nil {
				return tool.Errorf("%v", err)
			}
			out := fmt.Sprintf("Binary content (%s, %s) saved to %s.", cmp.Or(p.MediaType, "unknown type"), web.Size(int64(len(p.Body))), saved)
			if strings.HasPrefix(p.MediaType, "image/") || p.MediaType == "application/pdf" {
				out += " View it with Read."
			}
			return tool.Text(lead + out)
		}
		text, err := markdown(p)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		tail := ""
		if n := utf8.RuneCountInString(text); n > maxContent {
			saved, err := save(env, p.URL, "text/markdown", []byte(text))
			if err != nil {
				return tool.Errorf("%v", err)
			}
			text = clip.Runes(text, maxContent) + "\n\n[Content truncated due to length...]"
			tail = fmt.Sprintf("\n\n(The page is %d characters long; the answer covers the first %d. The full text is saved at %s; read on with Read or Grep.)", n, maxContent, saved)
		}
		answer, err := ask(ctx, env.SessionID(), promptFor(text, a.Prompt))
		if err != nil {
			return tool.Errorf("the model could not answer about the fetched content: %v", err)
		}
		// 按工具输出预算截断回答正文, 保留首尾的重定向与续读提示.
		limit := env.OutputLimit()
		if tail == "" && utf8.RuneCountInString(lead+answer) > limit {
			tail = fmt.Sprintf("\n\n(The answer is clipped to the %d-character tool output limit; for the rest, run WebFetch again with a narrower prompt.)", limit)
		}
		// 余量不足时仍至少截到 1 个字符: clip.Runes 对非正上限不截断
		return tool.Text(lead + clip.Runes(answer, max(limit-utf8.RuneCountInString(lead+tail), 1)) + tail)
	})
}

const answerRules = `Provide a concise response based only on the content above. In your response:
 - Enforce a strict 125-character maximum for quotes from any source document. Open Source Software is ok as long as we respect the license.
 - Use quotation marks for exact language from articles; any language outside of the quotation should never be word-for-word the same.
 - You are not a lawyer and never comment on the legality of your own prompts and responses.
 - Never produce or reproduce exact song lyrics.`

func promptFor(content, prompt string) string {
	return "\nWeb page content:\n---\n" + content + "\n---\n\n" + prompt + "\n\n" + answerRules + "\n"
}

func markdown(p *web.Page) (string, error) {
	isHTML := p.MediaType == "text/html" || p.MediaType == "application/xhtml+xml"
	text, err := decode(p.Body, p.ContentType, isHTML)
	if err != nil {
		return "", err
	}
	if isHTML {
		if text, err = htmltomarkdown.ConvertString(text, converter.WithDomain(p.URL)); err != nil {
			return "", fmt.Errorf("converting the page to Markdown failed: %w", err)
		}
	}
	return strings.TrimSpace(text), nil
}

func textual(mt string) bool {
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/xml", "application/xhtml+xml", "application/javascript", "application/ecmascript",
		"application/x-yaml", "application/yaml", "application/toml", "application/x-ndjson", "application/graphql", "application/sql":
		return true
	}
	return strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}

// decode 将响应正文解码为 UTF-8: 优先按 BOM 与 Content-Type charset, HTML 按 <meta> 探测 (无法判定且全文为有效 UTF-8 时采用 UTF-8).
func decode(body []byte, ctype string, isHTML bool) (string, error) {
	enc := unicode.UTF8
	_, params, _ := mime.ParseMediaType(ctype)
	if e, _ := charset.Lookup(params["charset"]); e != nil {
		enc = e
	} else if isHTML {
		if e, name, _ := charset.DetermineEncoding(body, ""); name != "windows-1252" || !utf8.Valid(body) {
			enc = e
		}
	}
	text, _, err := transform.Bytes(unicode.BOMOverride(enc.NewDecoder()), body)
	if err != nil {
		return "", fmt.Errorf("decoding the content failed: %w", err)
	}
	return strings.ToValidUTF8(string(text), "\uFFFD"), nil
}

// save 按主机名与 URL 短哈希将抓取内容写入工作空间 Dir (同 URL 覆写), 返回会话侧绝对路径.
func save(env tool.Env, rawURL, mt string, data []byte) (string, error) {
	ws := env.Workspace()
	root := ws.Ocellus()
	if root == nil {
		return "", errors.New("the current workspace has no usable directory to save the fetched content in")
	}
	u, _ := url.Parse(rawURL)
	sum := sha1.Sum([]byte(rawURL))
	ext := path.Ext(u.Path)
	if len(ext) > 8 || ext == "" || mt == "text/markdown" {
		ext = ""
		if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
			ext = exts[0]
		}
		if mt == "text/markdown" {
			ext = ".md"
		}
	}
	host := strings.NewReplacer(":", "_", "[", "", "]", "").Replace(u.Host)
	p := fmt.Sprintf("%s/%s-%s%s", Dir, host, hex.EncodeToString(sum[:4]), ext)
	if err := root.WriteFile(p, data); err != nil {
		return "", fmt.Errorf("saving the fetched content: %w", err)
	}
	return ws.OcellusPath(p), nil
}
