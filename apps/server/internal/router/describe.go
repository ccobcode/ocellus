package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	rt "github.com/ccobcode/ocellus/runtime"
	"github.com/ccobcode/ocellus/runtime/httpx"

	"github.com/ccobcode/ocellus/internal/asset"
)

// Completer 执行一次不属于会话的单轮模型调用 (运行时门面 *rt.Host).
type Completer interface {
	Complete(ctx context.Context, c rt.Completion) (string, error)
}

// 组织说明草稿的用量记在组织工作空间的 describeRole 名下, 种类为 describeKind.
const (
	describeRole = "ocellus"
	describeKind = "describe"
	// describeMaxRunes 截断模型回复, 说明在台账里只占一行.
	describeMaxRunes = 300
)

// describeSystem 要求说明直述组织是谁, 做什么: 说明长期使用, 主机数量, 登记进度这类随时在变的状态不写进去.
const describeSystem = `You write the description of a target organization in Ocellus, a security audit console. The description is kept for a long time, so it states only lasting facts about who the organization is.
State plainly what the organization is (a company, institution, government body or service), what it does, and where it is based when that is clear. The domains, addresses and site titles given are only evidence for identifying it: never mention them, the evidence or how you reached a fact, and state facts without hedging words such as appears, seems, suggests or shows.
Never describe the state of the audit or its data: no counts, nothing about what is registered, known, found, open or missing, no attack surface, and no time words such as currently, yet, so far or for now.
Write one or two plain declarative sentences in %s, at most 60 Chinese characters or 40 English words. No Markdown, no quotes, no preamble. When the evidence does not identify the organization, describe it from its name alone without inventing details.`

func mountOrganizationDescribe(mux *http.ServeMux, d Deps) {
	// 只生成草稿, 不写库: 控制台展示给用户, 用户保存时经 PUT /api/v1/organizations/{id} 写入说明.
	mux.HandleFunc("POST /api/v1/organizations/{id}/describe", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		org, err := d.Organizations.Get(r.Context(), id)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		if d.Completer == nil {
			httpx.Fail(w, http.StatusServiceUnavailable, "model.notConfigured", rt.ErrNoModel.Error(), nil)
			return
		}
		hosts, err := d.Assets.ListHosts(r.Context(), asset.HostFilter{OrganizationID: id, Source: asset.SourceRegistered, Limit: 20})
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		assets, err := d.Assets.ListAssets(r.Context(), asset.AssetFilter{OrganizationID: id, Limit: 100})
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		language := "English"
		if strings.HasPrefix(rt.LocaleOf(r), "zh") {
			language = "Simplified Chinese"
		}
		reply, err := d.Completer.Complete(r.Context(), rt.Completion{
			WorkspaceID: id, Role: describeRole, Kind: describeKind,
			System: fmt.Sprintf(describeSystem, language), Prompt: describeFacts(org.Name, hosts.Items, assets.Items), MaxOutput: 512,
		})
		if errors.Is(err, rt.ErrNoModel) {
			httpx.Fail(w, http.StatusServiceUnavailable, "model.notConfigured", err.Error(), nil)
			return
		}
		text := cleanDescription(reply)
		if err == nil && text == "" {
			err = errors.New("the model returned no text")
		}
		if err != nil {
			httpx.Fail(w, http.StatusBadGateway, "organization.describeFailed", "couldn't draft a description", map[string]any{"error": err.Error()})
			return
		}
		httpx.OK(w, map[string]string{"description": text})
	})
}

// describeFacts 给出模型据以识别组织的依据: 名称, 登记主机的键 (域名最能说明身份) 与站点标题.
// 数量, 登记进度与技术栈随时在变, 不属于说明, 不交给模型.
func describeFacts(name string, hosts []asset.HostRow, assets []asset.AssetRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Organization name: %s\n", name)
	keys := make([]string, 0, len(hosts))
	for _, h := range hosts {
		keys = append(keys, h.Key)
	}
	if len(keys) > 0 {
		fmt.Fprintf(&b, "Domains and addresses: %s\n", strings.Join(keys, ", "))
	}
	var titles []string
	seen := map[string]bool{}
	for _, a := range assets {
		if t := strings.TrimSpace(a.HTTPTitle); t != "" && !seen[t] && len(titles) < 12 {
			seen[t] = true
			titles = append(titles, t)
		}
	}
	if len(titles) > 0 {
		fmt.Fprintf(&b, "Site titles: %s\n", strings.Join(titles, " | "))
	}
	return b.String()
}

// cleanDescription 把回复收成一行: 合并空白, 去掉首尾引号, 超长时按字符截断.
func cleanDescription(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, "\"'`\u201c\u201d\u2018\u2019\u300c\u300d")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > describeMaxRunes {
		s = string([]rune(s)[:describeMaxRunes])
	}
	return s
}
