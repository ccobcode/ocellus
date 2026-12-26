// Package router 挂载 Ocellus 的 REST 路由，运行时端点与前端控制台。
package router

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type Deps struct {
	*wiring.Services
	Config config.Config
	PingDB func(context.Context) error
	// NodeReleases 提供各平台节点更新包；为 nil 时关闭自动更新。
	NodeReleases *node.Releases
	Docker       *docker.Client
	Agent        http.Handler
	// Completer 为组织说明草稿调用模型；为 nil 时该接口回答模型未配置。
	Completer Completer
	// MCP 为 MCP 服务提供只读工具；为 nil 时不挂载该服务。
	MCP     ReadTools
	Editor  http.Handler
	Plugins http.Handler
	Changes http.Handler
	// Closing 在中心停机时关闭，用于立即结束长轮询与 SSE 流。
	Closing <-chan struct{}
}

// 领域哨兵错误到 HTTP 状态的映射；自带 HTTPStatus/ErrorKey 的错误使用空表 ownStatus。
var (
	ownStatus          httpx.Errors
	organizationErrors = httpx.Errors{
		{Err: organization.ErrNameRequired, Status: http.StatusBadRequest},
		{Err: organization.ErrNotFound, Status: http.StatusNotFound, Key: "organization.notFound"},
		{Err: organization.ErrNameConflict, Status: http.StatusConflict},
	}
	resourceErrors = httpx.Errors{
		{Err: resource.ErrInvalid, Status: http.StatusBadRequest},
		{Err: resource.ErrNotFound, Status: http.StatusNotFound},
	}
	findingErrors = httpx.Errors{
		{Err: finding.ErrInvalid, Status: http.StatusBadRequest},
		{Err: finding.ErrNotFound, Status: http.StatusNotFound},
	}
	dockerErrors = httpx.Errors{
		{Err: docker.ErrImageRequired, Status: http.StatusBadRequest},
	}
	expkitErrors = httpx.Errors{
		{Err: expkit.ErrRuleBusy, Status: http.StatusConflict, Key: "expkit.ruleBusy"},
		{Err: expkit.ErrIntakeClosed, Status: http.StatusConflict, Key: "expkit.intakeClosed"},
		{Err: expkit.ErrSnapshotChanged, Status: http.StatusConflict, Key: "intake.snapshotChanged"},
		{Err: expkit.ErrTunPorts, Status: http.StatusBadRequest, Key: "expkit.tunPorts"},
		{Err: expkit.ErrInvalid, Status: http.StatusBadRequest},
		{Err: expkit.ErrNotFound, Status: http.StatusNotFound},
		{Err: expkit.ErrConflict, Status: http.StatusConflict},
	}
)

// upserted 写出幂等 POST 的结果：新建返回 201，命中既有记录返回 200。
func upserted(w http.ResponseWriter, created bool, data any) {
	if created {
		httpx.Created(w, data)
		return
	}
	httpx.OK(w, data)
}

func operator(r *http.Request) journal.Actor {
	c, _ := auth.ClaimsFromContext(r.Context())
	if c == nil {
		return journal.User("")
	}
	return journal.User(c.Username)
}

func withLocale(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(rt.LocaleHeader, rt.LocaleOf(r))
		next.ServeHTTP(w, r)
	})
}

func New(d Deps) (http.Handler, error) {
	mux := http.NewServeMux()

	// ---- 运行时子模块与 SSE 变更流 ----
	mux.HandleFunc("GET /api/v1/runtime/info", func(w http.ResponseWriter, r *http.Request) {
		c, _ := auth.ClaimsFromContext(r.Context())
		// platform_workspace_id/name 为规则编写工作空间的编号与显示名（它不在组织列表里）。
		httpx.OK(w, map[string]any{
			"username":                c.Username,
			"developer":               d.Config.Developer,
			"platform_workspace_id":   organization.AuthorWorkspaceID,
			"platform_workspace_name": organization.AuthorWorkspaceName,
		})
	})
	if d.Agent != nil {
		mux.Handle("/api/v1/agent/", withLocale(http.StripPrefix("/api/v1/agent", d.Agent)))
	}
	if d.Plugins != nil {
		mux.Handle("/api/v1/plugins/", withLocale(http.StripPrefix("/api/v1", d.Plugins)))
	}
	if d.Editor != nil {
		mux.Handle("/api/v1/editor/", withLocale(http.StripPrefix("/api/v1/editor", d.Editor)))
	}
	if d.Changes != nil {
		mux.Handle("GET /api/v1/changes", d.Changes)
	}

	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if err := d.PingDB(r.Context()); err != nil {
			httpx.Fail(w, http.StatusServiceUnavailable, "", "database unavailable", nil)
			return
		}
		httpx.OK(w, map[string]any{"status": "ok"})
	})

	mux.HandleFunc("GET /api/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		orgCount, err := d.Organizations.Count(ctx)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		resourceCount, err := d.Resources.Count(ctx)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		findingCounts, err := d.Findings.Counts(ctx)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		assetStats, err := d.Assets.Stats(ctx)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		pathsPage, err := d.Assets.SearchPaths(ctx, asset.PathFilter{Limit: 1})
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		expkitIntakesOpen, _ := d.Expkit.OpenIntakeCount(ctx)
		fpIntakesOpen, _ := d.Assets.OpenFingerprintIntakeCount(ctx)
		dkr := d.Docker.Snapshot(ctx)
		activeSurveys, _ := d.Surveys.ActiveCount(ctx)
		activeProbes, _ := d.Probes.ActiveCount(ctx)
		httpx.OK(w, map[string]any{
			"counts": map[string]any{
				"organizations": orgCount,
				"assets":        assetStats.Endpoints + assetStats.Sites,
				"paths":         pathsPage.Total,
				"resources":     resourceCount,
				"findings":      findingCounts.Findings,
			},
			"asset_stats":              assetStats,
			"surveys_active":           activeSurveys,
			"probes_active":            activeProbes,
			"fingerprint_intakes_open": fpIntakesOpen,
			"expkit_count":             d.Expkit.Count(),
			"expkit_intakes_open":      expkitIntakesOpen,
			"docker_available":         dkr.Status.Available,
			"docker_images":            dkr.Status.ImagesTotal,
			"browser":                  d.Browser.Health(ctx),
			"bridge":                   d.Bridges.Health(ctx),
		})
	})

	// ---- 组织与工作空间（1:1 同源映射：Organization.ID == WorkspaceID）----

	mux.HandleFunc("GET /api/v1/organizations", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		page, err := d.Organizations.List(r.Context(), q.Get("q"), limit, offset)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("GET /api/v1/organizations/activity", func(w http.ResponseWriter, r *http.Request) {
		items, err := d.OrganizationActivities(r.Context())
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, items)
	})

	mux.HandleFunc("GET /api/v1/organizations/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Organizations.Get(r.Context(), id)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("GET /api/v1/organizations/{id}/delete-preview", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		preview, err := d.Organizations.DeletePreview(r.Context(), id)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, preview)
	})

	mux.HandleFunc("POST /api/v1/organizations", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Organizations.Create(r.Context(), operator(r), in.Name, in.Description)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.Created(w, item)
	})

	mux.HandleFunc("PUT /api/v1/organizations/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in organization.OrganizationPatch
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Organizations.Update(r.Context(), operator(r), id, in)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("DELETE /api/v1/organizations/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Organizations.Delete(r.Context(), operator(r), id); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	// ---- 资产、路径、测绘、主机与站点 ----

	mux.HandleFunc("GET /api/v1/paths", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		orgID := q.ID("organization_id")
		port := q.Int("port", 0)
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.SearchPaths(r.Context(), asset.PathFilter{
			OrganizationID: orgID,
			Host:           q.Get("host"),
			Port:           port,
			Method:         q.Get("method"),
			Query:          q.Get("q"),
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("GET /api/v1/paths/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Assets.GetPath(r.Context(), id, 0)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("POST /api/v1/paths", func(w http.ResponseWriter, r *http.Request) {
		var in asset.PathInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, created, err := d.Assets.UpsertPath(r.Context(), operator(r), in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		upserted(w, created, item)
	})

	mux.HandleFunc("DELETE /api/v1/paths/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Assets.DeletePath(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	mountOrganizationDescribe(mux, d)
	mountHosts(mux, d)
	mountExclusions(mux, d)
	mountMCP(mux, d)
	mountNotifications(mux, d)
	mountFindingGroups(mux, d)
	mountGroups(mux, d)
	mountNodes(mux, d)

	// ---- 指纹规则 ----
	mountFingerprints(mux, d)

	// ---- 资源（Resources、列表与详情不含 password）----

	mux.HandleFunc("GET /api/v1/resources", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		f := resourceFilter(q)
		if q.Fail(w) {
			return
		}
		f.Limit, f.Offset, f.Sort = limit, offset, q.Get("sort")
		page, err := d.Resources.List(r.Context(), 0, f)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		views, err := d.ResourceViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.ResourceView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("GET /api/v1/resources/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Resources.Get(r.Context(), 0, id)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		writeResource(w, r, d, item, nil, http.StatusOK)
	})

	mux.HandleFunc("GET /api/v1/resources/{id}/value", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		val, err := d.Resources.Reveal(r.Context(), operator(r), 0, id, "rest")
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		httpx.OK(w, val)
	})

	mux.HandleFunc("POST /api/v1/resources", func(w http.ResponseWriter, r *http.Request) {
		var in resource.NewInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Resources.Upsert(r.Context(), operator(r), in)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		status := http.StatusCreated
		if !res.Created {
			status = http.StatusOK
		}
		writeResource(w, r, d, res.Resource, res.Skipped, status)
	})

	mux.HandleFunc("PUT /api/v1/resources/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in resource.Patch
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, skipped, err := d.Resources.Update(r.Context(), operator(r), 0, id, in)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		writeResource(w, r, d, item, skipped, http.StatusOK)
	})

	mux.HandleFunc("DELETE /api/v1/resources/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Resources.Delete(r.Context(), operator(r), 0, id); err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	mux.HandleFunc("PUT /api/v1/resources/{id}/route", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in struct {
			Route       []bridge.Hop `json:"route"`
			ViaBridgeID int64        `json:"via_bridge_id"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		var err error
		switch {
		case in.ViaBridgeID > 0 && len(in.Route) > 0:
			err = bridge.InvalidError{Key: "bridge.routeBoth", Msg: "give either route or via_bridge_id, not both"}
		case in.ViaBridgeID > 0:
			_, err = d.Bridges.CopyBridgeToResource(r.Context(), operator(r), 0, id, in.ViaBridgeID)
		case len(in.Route) > 0:
			_, err = d.Bridges.PinResourceRoute(r.Context(), operator(r), 0, id, in.Route)
		default:
			err = bridge.InvalidError{Key: "bridge.routeEmpty", Msg: "give route or via_bridge_id; use DELETE to clear"}
		}
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		item, err := d.Resources.Get(r.Context(), 0, id)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		writeResource(w, r, d, item, nil, http.StatusOK)
	})

	mux.HandleFunc("DELETE /api/v1/resources/{id}/route", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Bridges.ClearResourceRoute(r.Context(), operator(r), 0, id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "cleared"})
	})

	// ---- 漏洞（Findings）----

	mux.HandleFunc("GET /api/v1/findings", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		f, empty, err := findingFilter(r.Context(), q, d.Assets)
		if q.Fail(w) {
			return
		}
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if empty {
			httpx.OK(w, httpx.Page[wiring.FindingView]{Items: []wiring.FindingView{}})
			return
		}
		f.Limit, f.Offset, f.Sort = limit, offset, q.Get("sort")
		page, err := d.Findings.List(r.Context(), 0, f)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		views, err := d.FindingViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.FindingView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("GET /api/v1/findings/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Findings.Get(r.Context(), 0, id)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		writeFinding(w, r, d, item, nil, http.StatusOK)
	})

	mux.HandleFunc("POST /api/v1/findings", func(w http.ResponseWriter, r *http.Request) {
		var in finding.NewInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Findings.Create(r.Context(), operator(r), in.OrganizationID, in)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		writeFinding(w, r, d, res.Finding, res.Skipped, http.StatusCreated)
	})

	mux.HandleFunc("PUT /api/v1/findings/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in finding.Patch
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, skipped, err := d.Findings.Update(r.Context(), operator(r), 0, id, in)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		writeFinding(w, r, d, item, skipped, http.StatusOK)
	})

	mux.HandleFunc("DELETE /api/v1/findings/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Findings.Delete(r.Context(), operator(r), 0, id); err != nil {
			findingErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	// ---- 网络 / 探针 / Expkit / Docker ----

	mountNetworks(mux, d)
	mountProbes(mux, d)
	mountBridges(mux, d)
	mountGraph(mux, d)
	mountExpkit(mux, d)
	mountBrowser(mux, d)

	mux.HandleFunc("GET /api/v1/docker", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, d.Docker.Snapshot(r.Context()))
	})

	mux.HandleFunc("POST /api/v1/docker/images/pull", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Image string `json:"image"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Docker.Pull(r.Context(), in.Image); err != nil {
			dockerErrors.Fail(w, err)
			return
		}
		httpx.OK(w, d.Docker.Snapshot(r.Context()))
	})

	mux.HandleFunc("DELETE /api/v1/docker/images", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		ref, force := q.Get("image"), q.Bool("force")
		if q.Fail(w) {
			return
		}
		if err := d.Docker.RemoveImage(r.Context(), ref, force); err != nil {
			dockerErrors.Fail(w, err)
			return
		}
		httpx.OK(w, d.Docker.Snapshot(r.Context()))
	})

	authCtrl := newAuthController(d.Config.AdminUsername, d.Config.AdminPassword, d.Config.AuthSecret)
	authCtrl.mount(mux)

	uiHandler, err := consoleHandler(d.Config.ConsoleURL, d.Config.WebDir)
	if err != nil {
		return nil, err
	}
	mux.Handle("/", uiHandler)

	return authCtrl.middleware(mux), nil
}

func consoleHandler(consoleURL, webDir string) (http.Handler, error) {
	if consoleURL != "" {
		target, err := url.Parse(consoleURL)
		if err != nil {
			return nil, err
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		// 忽略浏览器中止请求导致的 context.Canceled，其余代理失败返回 502。
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			slog.Warn("console dev server proxy failed", "url", consoleURL, "err", err)
			httpx.Fail(w, http.StatusBadGateway, "", "console dev server unavailable", nil)
		}
		return proxy, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			httpx.Fail(w, http.StatusNotFound, "", "route not found", nil)
			return
		}
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		candidate := filepath.Join(webDir, clean)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			// 仅 assets/ 的文件名带内容哈希；其余地址固定而内容随升级变化，由浏览器带条件请求校验
			if !strings.HasPrefix(filepath.ToSlash(clean), "assets/") {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFile(w, r, candidate)
			return
		}
		index := filepath.Join(webDir, "index.html")
		if _, err := os.Stat(index); err == nil {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, index)
			return
		}
		httpx.OK(w, map[string]string{"service": "ocellus"})
	}), nil
}
