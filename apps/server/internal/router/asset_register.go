package router

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type registerLine struct {
	host   string
	isIP   bool
	port   int
	scheme string
	url    string
}

func parseRegisterLine(raw string) (registerLine, error) {
	s := strings.TrimSpace(raw)
	t, err := survey.ParseTarget(s)
	if err != nil {
		return registerLine{}, err
	}
	l := registerLine{host: t.Host, isIP: t.IsIP, port: t.Port}
	if !strings.Contains(s, "://") {
		return l, nil
	}
	u, _ := url.Parse(s)
	l.scheme = strings.ToLower(u.Scheme)
	if l.port == 0 {
		switch l.scheme {
		case "https":
			l.port = 443
		case "http":
			l.port = 80
		}
	}
	if p := u.EscapedPath(); p != "" && p != "/" && l.port > 0 {
		l.url = s
	}
	return l, nil
}

func (l registerLine) observation() asset.Observation {
	o := asset.Observation{Port: l.port}
	if l.isIP {
		ip := l.host
		o.IP = &ip
	} else {
		o.Hostname = l.host
	}
	switch l.scheme {
	case "https":
		o.Protocol, o.Security = "http", "tls"
	case "http":
		o.Protocol, o.Security = "http", "plain"
	}
	return o
}

type registeredRef struct {
	ID      int64  `json:"id"`
	Label   string `json:"label"`
	Created bool   `json:"created"`
}

type assetRegistration struct {
	Target            string           `json:"target"`
	Host              *wiring.HostView `json:"host,omitempty"`
	AlreadyRegistered bool             `json:"already_registered"`
	Asset             *registeredRef   `json:"asset,omitempty"`
	Path              *registeredRef   `json:"path,omitempty"`
	Error             string           `json:"error,omitempty"`
}

// registerAssets 处理 POST /api/v1/assets/register: 逐行去重登记主机, 资产与路径, 单行失败不影响其余项.
func registerAssets(w http.ResponseWriter, r *http.Request, d Deps) {
	var in struct {
		OrganizationID int64    `json:"organization_id"`
		Targets        []string `json:"targets"`
	}
	if !httpx.DecodeStrict(w, r, &in) {
		return
	}
	var targets []string
	seen := map[string]bool{}
	for _, raw := range in.Targets {
		if s := strings.TrimSpace(raw); s != "" && !seen[s] {
			seen[s] = true
			targets = append(targets, s)
		}
	}
	switch {
	case in.OrganizationID <= 0:
		httpx.Required(w, "organization_id")
		return
	case len(targets) == 0:
		httpx.Required(w, "targets")
		return
	case len(targets) > maxRegisterItems:
		httpx.Fail(w, http.StatusBadRequest, "request.tooMany", fmt.Sprintf("targets has more than %d entries", maxRegisterItems),
			map[string]any{"name": "targets", "max": maxRegisterItems})
		return
	}
	ctx := r.Context()
	if _, err := d.Organizations.Get(ctx, in.OrganizationID); err != nil {
		organizationErrors.Fail(w, err)
		return
	}
	org, by := in.OrganizationID, operator(r)
	out := make([]assetRegistration, len(targets))
	var rows []asset.HostRow
	var at []int
	for i, target := range targets {
		out[i].Target = target
		l, err := parseRegisterLine(target)
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		reg, err := d.Surveys.Register(ctx, by, survey.RegisterInput{OrganizationID: org, RegisterItem: survey.RegisterItem{Target: l.host}})
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		out[i].AlreadyRegistered = reg.AlreadyRegistered
		if row, err := d.Assets.HostRow(ctx, reg.Host.ID, org); err == nil {
			rows, at = append(rows, row), append(at, i)
		}
		if l.port == 0 {
			continue
		}
		res, err := d.Assets.UpsertAsset(ctx, by, asset.AssetWrite{OrganizationID: org, Observation: l.observation()})
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		out[i].Asset = &registeredRef{ID: res.Asset.ID, Label: fmt.Sprintf("%s:%d", hostLabel(l.host, l.isIP), l.port), Created: res.Created}
		if l.url == "" {
			continue
		}
		p, created, err := d.Assets.UpsertPath(ctx, by, asset.PathInput{OrganizationID: &org, URL: l.url})
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		out[i].Path = &registeredRef{ID: p.ID, Label: fmt.Sprintf("%s:%d%s", hostLabel(p.Host, l.isIP), p.Port, p.Path), Created: created}
	}
	views, err := d.HostViews(ctx, org, rows)
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	for j, i := range at {
		out[i].Host = &views[j]
	}
	httpx.OK(w, map[string]any{"items": out})
}

func hostLabel(host string, isIP bool) string {
	if isIP && strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}
