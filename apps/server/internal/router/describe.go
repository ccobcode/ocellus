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

const describeSystem = `You write the description of a target organization in Ocellus, a security audit console.
From the facts given, say who the organization is (a company, institution or service, and its business) and what its known attack surface covers (its main domains or networks).
Write one or two plain sentences in %s, at most 60 Chinese characters or 40 English words.
No Markdown, no quotes, no preamble. State only what the facts support; when they say little, describe only that.`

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
			System: fmt.Sprintf(describeSystem, language), Prompt: describeFacts(org.Name, hosts, assets), MaxOutput: 512,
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

// describeFacts 列出模型据以描述组织的事实: 名称, 登记的主机, 资产数与站点标题, 技术栈.
func describeFacts(name string, hosts httpx.Page[asset.HostRow], assets httpx.Page[asset.AssetRow]) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Organization name: %s\n", name)
	keys := make([]string, 0, len(hosts.Items))
	for _, h := range hosts.Items {
		keys = append(keys, h.Key)
	}
	if len(keys) > 0 {
		fmt.Fprintf(&b, "Registered hosts (%d in all): %s\n", hosts.Total, strings.Join(keys, ", "))
	} else {
		b.WriteString("Registered hosts: none yet\n")
	}
	fmt.Fprintf(&b, "Assets (open ports and services): %d\n", assets.Total)
	var titles, techs []string
	seen := map[string]bool{}
	for _, a := range assets.Items {
		if t := strings.TrimSpace(a.HTTPTitle); t != "" && !seen["t:"+t] && len(titles) < 12 {
			seen["t:"+t] = true
			titles = append(titles, t)
		}
		for _, tech := range a.Technologies {
			if !seen["s:"+tech] && len(techs) < 15 {
				seen["s:"+tech] = true
				techs = append(techs, tech)
			}
		}
	}
	if len(titles) > 0 {
		fmt.Fprintf(&b, "Site titles: %s\n", strings.Join(titles, " | "))
	}
	if len(techs) > 0 {
		fmt.Fprintf(&b, "Technologies seen: %s\n", strings.Join(techs, ", "))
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
