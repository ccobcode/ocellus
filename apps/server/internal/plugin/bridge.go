package plugin

import (
	"context"
	"fmt"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/wiring"
)

type bridgeListIn struct {
	Enabled *bool  `json:"enabled,omitempty" jsonschema:"Optional filter: true lists only enabled bridges, false only disabled ones"`
	Query   string `json:"query,omitempty" jsonschema:"Optional keywords on bridge name or remark; space-separated, a record matching any keyword is listed, more matches first"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum bridges to return (default 50)"`
	Offset  int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type bridgeRefIn struct {
	Bridge string `json:"bridge" jsonschema:"Bridge name (slug) or numeric ID (e.g. vpc-prod or 12)"`
}

type bridgeHopIn struct {
	Kind       string `json:"kind" jsonschema:"Hop kind: node (Hop #0 only), resource (SSH), or proxy"`
	NodeID     int64  `json:"node_id,omitempty" jsonschema:"Node ID when kind is node (allowed only at Hop #0)"`
	ResourceID int64  `json:"resource_id,omitempty" jsonschema:"SSH resource ID in this organization when kind is resource"`
	Address    string `json:"address,omitempty" jsonschema:"Optional host:port override for a resource hop"`
	ProxyURL   string `json:"proxy_url,omitempty" jsonschema:"Upstream proxy URL (http://, https://, socks5://, or socks5h://) when kind is proxy"`
}

type bridgeCreateIn struct {
	Name   string        `json:"name" jsonschema:"Unique lowercase slug within this organization (a-z, 0-9, '-' or '_', e.g. vpc-prod)"`
	Hops   []bridgeHopIn `json:"hops" jsonschema:"Ordered hop chain of 1..8 hops (node only at Hop #0; resource and proxy at any position). The networks the bridge reaches follow from its last hop: a node's network, an SSH resource's host networks, or the public network for a proxy"`
	Remark string        `json:"remark,omitempty" jsonschema:"Optional description of what network or target range this bridge reaches"`
}

type bridgeTestIn struct {
	Bridge string `json:"bridge" jsonschema:"Bridge name (slug) or numeric ID"`
	Target string `json:"target,omitempty" jsonschema:"Optional host:port to dial through the bridge exit hop to verify end-to-end reachability"`
	Tor    bool   `json:"tor,omitempty" jsonschema:"Also verify that the bridge exits through Tor"`
}

type resourceRouteSetIn struct {
	ID          string         `json:"id" jsonschema:"Resource ID (numeric string or ocellus:resource:<id>)"`
	Route       *[]bridgeHopIn `json:"route,omitempty" jsonschema:"Ordered hop chain (1..8 hops) pinned to this resource; pass an empty array [] to clear the pinned route and return to topology routing"`
	ViaBridgeID int64          `json:"via_bridge_id,omitempty" jsonschema:"Copy the current hop chain of this bridge (workspace or global) as this resource's pinned route. Use either route or via_bridge_id"`
}

func (p *Plugin) registerBridgeTools(r *rt.Registrar) {
	r.AddTool("bridge_list", p.bridgeListTool())
	r.AddTool("bridge_get", p.bridgeGetTool())
	r.AddTool("bridge_create", p.bridgeCreateTool())
	r.AddTool("bridge_delete", p.bridgeDeleteTool())
	r.AddTool("bridge_test", p.bridgeTestTool())
	r.AddTool("resource_route_set", p.resourceRouteSetTool())
}

func aiBridge(b wiring.BridgeView) map[string]any {
	scope := "workspace"
	if b.OrganizationID == 0 {
		scope = "global"
	}
	out := map[string]any{
		"id":               b.ID,
		"name":             b.Name,
		"scope":            scope,
		"hops":             b.Hops,
		"reach":            b.ReachNetworks,
		"is_default":       b.IsDefault,
		"tun":              b.Tun,
		"expose":           b.Expose,
		"enabled":          b.Enabled,
		"ready":            b.Ready,
		"container_socks5": fmt.Sprintf("socks5h://%s@127.0.0.1:1080", b.Name),
		"container_http":   fmt.Sprintf("http://%s@127.0.0.1:1080", b.Name),
	}
	if b.Remark != "" {
		out["remark"] = b.Remark
	}
	if b.Problem != "" {
		out["problem"] = b.Problem
	}
	return out
}

func (p *Plugin) bridgeListTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "List composable network bridges available to the current organization (workspace bridges plus inherited global bridges, metadata and redacted hops only; never returns external gateway auth tokens or proxy passwords). Inside sandbox containers, 127.0.0.1:1080 routes through the effective default bridge (or direct guarded egress when no default bridge is configured), and socks5h://<name>@127.0.0.1:1080 selects a specific bridge. When the effective default is in TUN mode (tun = true), sandbox and Expkit containers have a single TUN network card leading to it: every program goes through it without proxy settings or proxychains, a port shows as open only once the target has accepted the connection, closed when the target refused it and filtered otherwise, and only TCP and DNS are carried (no ping, no other UDP; give scanners generous timeouts such as nmap --max-rtt-timeout 10s over a slow bridge). The public network is then reached only through that bridge: another bridge can be named only if it leads to a private network of the organization and either starts with the default bridge's hops or enters from a private network (a node on it, or an SSH resource at a private IP), public hosts are not surveyed (except .onion addresses, through the default bridge) and Expkit rules with callback ports do not run.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in bridgeListIn) rt.ToolResult {
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		page, err := p.deps.Bridges.List(ctx, bridge.Filter{
			OrganizationID: orgID,
			IncludeGlobal:  true,
			Enabled:        in.Enabled,
			Query:          in.Query,
			Limit:          min(limit, 200),
			Offset:         in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		eff, err := p.deps.Bridges.Effective(ctx, orgID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		views, err := p.deps.BridgeViews(ctx, page.Items)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		items := make([]map[string]any, len(views))
		for i, b := range views {
			m := aiBridge(b)
			if eff.Effective != nil && eff.Effective.ID == b.ID {
				m["effective_default"] = true
			}
			items[i] = m
		}
		out := map[string]any{"items": items, "total": page.Total, "inherited_default": eff.Inherited}
		if eff.Effective != nil {
			out["effective_default"] = eff.Effective.Name
		} else {
			out["effective_default"] = "direct"
		}
		return jsonResult(out)
	})
}

func (p *Plugin) bridgeGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get details of a single network bridge in the current organization by name or ID (redacted hops, never returns external auth_token).",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in bridgeRefIn) rt.ToolResult {
		b, err := p.deps.Bridges.Find(ctx, orgID, in.Bridge)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return p.bridgeResult(ctx, b)
	})
}

func (p *Plugin) bridgeCreateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Create a composable network bridge in the current organization from 1..8 ordered hops (node at Hop #0 only; SSH resource or proxy at any position). Making it the organization's default or tun, and external gateway exposure, are console-only; a first-hop proxy or SSH resource cannot point at the center host's loopback or cloud metadata addresses.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in bridgeCreateIn) rt.ToolResult {
		hops := make([]bridge.Hop, len(in.Hops))
		for i, h := range in.Hops {
			hops[i] = bridge.Hop{
				Kind:       h.Kind,
				NodeID:     h.NodeID,
				ResourceID: h.ResourceID,
				Address:    h.Address,
				ProxyURL:   h.ProxyURL,
			}
		}
		created, err := p.deps.Bridges.Create(ctx, p.actor(ctx, env), bridge.CreateInput{
			OrganizationID: orgID,
			Name:           in.Name,
			Hops:           hops,
			Remark:         in.Remark,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return p.bridgeResult(ctx, created)
	})
}

func (p *Plugin) bridgeResult(ctx context.Context, b bridge.Bridge) rt.ToolResult {
	views, err := p.deps.BridgeViews(ctx, []bridge.Bridge{b})
	if err != nil {
		return rt.ErrorResult("%v", err)
	}
	return jsonResult(aiBridge(views[0]))
}

func (p *Plugin) bridgeDeleteTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Delete a manually created network bridge belonging to the current organization by name or ID (the default bridge is deleted by an operator).",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in bridgeRefIn) rt.ToolResult {
		b, err := p.deps.Bridges.Find(ctx, orgID, in.Bridge)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		if err := p.deps.Bridges.Delete(ctx, p.actor(ctx, env), orgID, b.ID); err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"deleted": true, "id": b.ID, "name": b.Name})
	})
}

func (p *Plugin) bridgeTestTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Test a network bridge in the current organization: the handshake with its entry proxy and its SSH hops, optionally a dial to target host:port through the exit hop, and with tor: true whether the exit is a Tor exit (asks check.torproject.org through the bridge).",
		Timeout:     time.Minute,
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in bridgeTestIn) rt.ToolResult {
		b, err := p.deps.Bridges.Find(ctx, orgID, in.Bridge)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		res, err := p.deps.Bridges.Test(ctx, p.actor(ctx, env), orgID, b.ID, in.Target, in.Tor)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(res)
	})
}

func (p *Plugin) resourceRouteSetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Pin a reachable route override (1..8 hops or copied from a bridge) to a resource in the current organization, or pass route: [] to clear it and return to topology routing; a first-hop proxy or SSH resource cannot point at the center host's loopback or cloud metadata addresses.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in resourceRouteSetIn) rt.ToolResult {
		id, err := parseRef(in.ID, "resource")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		actor := p.actor(ctx, env)
		switch {
		case in.ViaBridgeID > 0 && in.Route != nil:
			return rt.ErrorResult("give either route or via_bridge_id, not both")
		case in.ViaBridgeID > 0:
			if _, err := p.deps.Bridges.CopyBridgeToResource(ctx, actor, orgID, id, in.ViaBridgeID); err != nil {
				return rt.ErrorResult("%v", err)
			}
		case in.Route != nil && len(*in.Route) == 0:
			if err := p.deps.Bridges.ClearResourceRoute(ctx, actor, orgID, id); err != nil {
				return rt.ErrorResult("%v", err)
			}
		case in.Route != nil:
			hops := make([]bridge.Hop, len(*in.Route))
			for i, h := range *in.Route {
				hops[i] = bridge.Hop{Kind: h.Kind, NodeID: h.NodeID, ResourceID: h.ResourceID, Address: h.Address, ProxyURL: h.ProxyURL}
			}
			if _, err := p.deps.Bridges.PinResourceRoute(ctx, actor, orgID, id, hops); err != nil {
				return rt.ErrorResult("%v", err)
			}
		default:
			return rt.ErrorResult("give route (1..8 hops or [] to clear) or via_bridge_id")
		}
		item, err := p.deps.Resources.Get(ctx, orgID, id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		view, err := p.resourceView(ctx, item)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"resource": view})
	})
}
