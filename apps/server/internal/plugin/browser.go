package plugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/wiring"
)

const maxBrowserFileBytes = 10 << 20

type browserOpenIn struct {
	Origin         string                  `json:"origin" jsonschema:"Target site origin (e.g. https://app.example.com)"`
	Name           string                  `json:"name,omitempty" jsonschema:"Optional semantic session name within this organization, case-insensitive (reused idempotently if already live)"`
	Bridge         string                  `json:"bridge,omitempty" jsonschema:"Optional bridge (name or ID, this organization's or a global one) to route this browser session through (defaults to the organization's default bridge)"`
	RestoreFrom    string                  `json:"restore_from,omitempty" jsonschema:"Optional existing browser session ID in this organization to clone state from"`
	ContextOptions *browser.ContextOptions `json:"context_options,omitempty" jsonschema:"Optional browser context options: viewport {width, height}, user_agent, locale, timezone_id (no other keys)"`
	TTLSec         int                     `json:"ttl_sec,omitempty" jsonschema:"Idle hibernation TTL in seconds (30-1800, default 300)"`
	Remark         string                  `json:"remark,omitempty" jsonschema:"Optional note on what this session is for"`
}

type browserListIn struct {
	Origin string `json:"origin,omitempty" jsonschema:"Filter by exact normalized origin"`
	Status string `json:"status,omitempty" jsonschema:"Filter by status: active, hibernated, or closed"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum sessions to return (default 50)"`
	Offset int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

func (browserListIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["status"].Enum = enumAny(browser.Statuses)
}

type browserSessionRefIn struct {
	BrowserSessionID string `json:"browser_session_id" jsonschema:"Browser session ID returned by ocellus__browser_open"`
}

type browserEvalIn struct {
	BrowserSessionID string            `json:"browser_session_id" jsonschema:"Browser session ID"`
	Code             string            `json:"code" jsonschema:"Async JavaScript body executed with Playwright bindings (page, context, session, files, console). Use Playwright APIs directly (page.goto, locator, mouse, keyboard, setViewportSize, evaluate, context.newPage, context.route, context.request, etc.); session exposes tabs(), usePage(p), recreate(options) with options among viewport {width, height}, user_agent, locale and timezone_id, network(filter?), consoleLogs(filter?), and save(bufOrStr)."`
	TabID            string            `json:"tab_id,omitempty" jsonschema:"Optional tab ID to bind as page (defaults to active tab)"`
	Files            map[string]string `json:"files,omitempty" jsonschema:"Optional map of key -> workspace file path injected as files[key] = {name, mimeType, buffer} for page.setInputFiles() or upload scripts"`
	SaveTo           string            `json:"save_to,omitempty" jsonschema:"Optional workspace file path to write binary/text data passed to session.save(...) or returned as a Buffer"`
	TimeoutMS        int               `json:"timeout_ms,omitempty" jsonschema:"Execution timeout in milliseconds (1000-120000, default 30000)"`
}

type browserExportIn struct {
	BrowserSessionID string `json:"browser_session_id" jsonschema:"Browser session ID"`
	TargetPath       string `json:"target_path" jsonschema:"Workspace file path to write the Netscape cookie jar"`
}

// browserTools 构造 ocellus__browser_* 工具: 仅 browser_list 标 ReadOnly 进入普通会话, 写工具由团队模板授予.
func (p *Plugin) browserTools() map[string]rt.ToolDef {
	return map[string]rt.ToolDef{
		"browser_open":      p.browserOpenTool(),
		"browser_list":      p.browserListTool(),
		"browser_hibernate": p.browserHibernateTool(),
		"browser_close":     p.browserCloseTool(),
		"browser_eval":      p.browserEvalTool(),
		"browser_export":    p.browserExportTool(),
	}
}

func (p *Plugin) registerBrowserTools(r *rt.Registrar) {
	tools := p.browserTools()
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		r.AddTool(name, tools[name])
	}
}

func browserErrResult(err error) rt.ToolResult {
	if errors.Is(err, browser.ErrUnavailable) {
		return rt.ErrorResult("browser.unavailable: %v", err)
	}
	return rt.ErrorResult("%v", err)
}

func (p *Plugin) browserOpenTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Open or resume a managed Playwright browser session bound to the current organization. Pass viewport, user_agent, locale or timezone_id via context_options. A name (case-insensitive) reuses the organization's live or hibernated session of that name idempotently; asking for a different origin, ttl_sec, context_options or restore_from on reuse is an error.",
		Timeout:     45 * time.Second,
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in browserOpenIn) rt.ToolResult {
		var restoreID int64
		if raw := strings.TrimSpace(in.RestoreFrom); raw != "" {
			id, err := parseRef(raw, "browser_session")
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			restoreID = id
		}
		var ctxOpts browser.ContextOptions
		if in.ContextOptions != nil {
			ctxOpts = *in.ContextOptions
		}
		sess, err := p.deps.Browser.Open(ctx, p.actor(ctx, env), orgID, browser.OpenInput{
			Origin:         in.Origin,
			Name:           in.Name,
			Bridge:         in.Bridge,
			RestoreFromID:  restoreID,
			ContextOptions: ctxOpts,
			TTLSec:         in.TTLSec,
			Remark:         in.Remark,
		})
		if err != nil {
			return browserErrResult(err)
		}
		views, err := p.deps.BrowserSessionViews(ctx, []browser.Session{sess})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		out := browserSessionOut(views[0])
		out["active_tab_id"], out["expires_at"] = sess.ActiveTabID, sess.ExpiresAt
		if !sess.ContextOptions.IsEmpty() {
			out["context_options"] = sess.ContextOptions
		}
		return jsonResult(out)
	})
}

func (p *Plugin) browserListTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "List managed browser sessions belonging to the current organization (metadata and cookie names only, no secret cookie values).",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in browserListIn) rt.ToolResult {
		page, err := p.deps.Browser.List(ctx, browser.Filter{
			OrganizationID: orgID,
			Origin:         in.Origin,
			Status:         in.Status,
			Limit:          in.Limit,
			Offset:         in.Offset,
		})
		if err != nil {
			return browserErrResult(err)
		}
		views, err := p.deps.BrowserSessionViews(ctx, page.Items)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		items := make([]map[string]any, len(views))
		for i, v := range views {
			items[i] = browserSessionOut(v)
			items[i]["last_active_at"] = v.LastActiveAt
		}
		return jsonResult(map[string]any{"items": items, "total": page.Total})
	})
}

func browserSessionOut(v wiring.BrowserSessionView) map[string]any {
	out := map[string]any{
		"browser_session_id": v.SessionID(),
		"controller":         v.Controller,
		"name":               v.Name,
		"origin":             v.Origin,
		"status":             v.Status,
		"cookie_names":       v.CookieNames,
		"current_url":        v.CurrentURL,
	}
	if v.BridgeID > 0 {
		out["bridge_id"], out["bridge_name"] = v.BridgeID, v.BridgeName
	}
	return out
}

func (p *Plugin) browserHibernateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Hibernate a browser session: save its storage state (cookies and local storage) and close its live context; the next ocellus__browser_eval on it resumes it from that state.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in browserSessionRefIn) rt.ToolResult {
		id, err := parseRef(in.BrowserSessionID, "browser_session")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		sess, err := p.deps.Browser.Hibernate(ctx, p.actor(ctx, env), orgID, id)
		if err != nil {
			return browserErrResult(err)
		}
		return jsonResult(map[string]any{"browser_session_id": sess.SessionID(), "status": sess.Status})
	})
}

func (p *Plugin) browserCloseTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Close a browser session for good: its hot context and cold storage state are discarded and it cannot be resumed (open a new session instead).",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in browserSessionRefIn) rt.ToolResult {
		id, err := parseRef(in.BrowserSessionID, "browser_session")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		sess, err := p.deps.Browser.Close(ctx, p.actor(ctx, env), orgID, id)
		if err != nil {
			return browserErrResult(err)
		}
		return jsonResult(map[string]any{"browser_session_id": sess.SessionID(), "status": sess.Status})
	})
}

func (p *Plugin) browserEvalTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Run async Playwright JavaScript directly against a live managed browser session. Receives native Playwright (page, context, session, files, console): use page.goto, locators, mouse/keyboard/drag, setViewportSize, page.evaluate, context.newPage, context.route, context.request, or session.recreate({user_agent, locale, timezone_id, viewport}) to change them while preserving cookies. Fails while an operator has taken the session over. Returns the script's return value, console logs, and updated session summary.",
		Timeout:     135 * time.Second,
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in browserEvalIn) rt.ToolResult {
		id, err := parseRef(in.BrowserSessionID, "browser_session")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}

		var injectedFiles map[string]browser.EvalFile
		if len(in.Files) > 0 {
			ws := env.Workspace()
			if ws == nil || ws.Files() == nil {
				return rt.ErrorResult("the current workspace has no accessible file system for files")
			}
			injectedFiles = make(map[string]browser.EvalFile, len(in.Files))
			for key, rel := range in.Files {
				k := strings.TrimSpace(key)
				if k == "" {
					continue
				}
				data, rerr := ws.Files().ReadBytes(strings.TrimSpace(rel), maxBrowserFileBytes)
				if rerr != nil {
					return rt.ErrorResult("read workspace file %q: %v", rel, rerr)
				}
				injectedFiles[k] = browser.EvalFile{
					Name:       filepath.Base(rel),
					MIMEType:   http.DetectContentType(data),
					DataBase64: base64.StdEncoding.EncodeToString(data),
				}
			}
		}

		saveTo := strings.TrimSpace(in.SaveTo)
		res, err := p.deps.Browser.Eval(ctx, p.actor(ctx, env), orgID, id, browser.EvalInput{
			Code:       in.Code,
			TabID:      in.TabID,
			Files:      injectedFiles,
			TimeoutMS:  in.TimeoutMS,
			ExpectSave: saveTo != "",
		})
		if err != nil {
			return browserErrResult(err)
		}

		var decodedVal any
		if len(res.Value) > 0 {
			_ = json.Unmarshal(res.Value, &decodedVal)
		}
		out := map[string]any{
			"tab_id":       res.TabID,
			"final_url":    res.FinalURL,
			"title":        res.Title,
			"value":        decodedVal,
			"truncated":    res.Truncated,
			"logs":         res.Logs,
			"tabs":         res.Tabs,
			"cookie_names": res.CookieNames,
			"elapsed_ms":   res.ElapsedMS,
		}
		if saveTo != "" && res.SavedBase64 != "" {
			ws := env.Workspace()
			if ws == nil || ws.Files() == nil {
				return rt.ErrorResult("the current workspace has no accessible file system for save_to")
			}
			raw, derr := base64.StdEncoding.DecodeString(res.SavedBase64)
			if derr != nil {
				return rt.ErrorResult("decode saved output: %v", derr)
			}
			if werr := ws.Files().WriteFile(saveTo, raw); werr != nil {
				return rt.ErrorResult("write saved output to %q: %v", saveTo, werr)
			}
			out["saved_path"] = saveTo
			out["saved_bytes"] = len(raw)
		}
		return jsonResult(out)
	})
}

func (p *Plugin) browserExportTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Export a managed browser session's cookies as a Netscape cookie jar file in the current workspace for CLI tools (curl, ffuf, nuclei, sqlmap, etc.).",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in browserExportIn) rt.ToolResult {
		id, err := parseRef(in.BrowserSessionID, "browser_session")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		target := strings.TrimSpace(in.TargetPath)
		if target == "" {
			return rt.ErrorResult("target_path is required")
		}
		ws := env.Workspace()
		if ws == nil || ws.Files() == nil {
			return rt.ErrorResult("the current workspace has no accessible file system for target_path")
		}
		exp, err := p.deps.Browser.Export(ctx, p.actor(ctx, env), orgID, id, target)
		if err != nil {
			return browserErrResult(err)
		}
		if err := ws.Files().WriteFile(target, []byte(exp.CookieJar)); err != nil {
			return rt.ErrorResult("write cookie jar to %q: %v", target, err)
		}
		return jsonResult(map[string]any{
			"path":         target,
			"cookie_count": exp.CookieCount,
		})
	})
}
