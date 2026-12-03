package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/wiring"
)

type graphGetIn struct {
	Node   string `json:"node" jsonschema:"The center node: ocellus:<kind>:<id> (kind organization, node, bridge, network, host, asset, resource or finding; ocellus:host:<id> and the like are the stub node IDs in Motive's graph), or <kind>:<id>"`
	Rel    string `json:"rel,omitempty" jsonschema:"To page one group of the center's neighbours, the group's rel, dir and kind as a previous result gave them (its more), with offset"`
	Dir    string `json:"dir,omitempty" jsonschema:"The group's direction: out (the center's children) or in (its parents)"`
	Kind   string `json:"kind,omitempty" jsonschema:"The kind of the nodes in the group"`
	Offset int    `json:"offset,omitempty" jsonschema:"How many nodes of the group to skip (the more's offset)"`
}

var graphKinds = []string{organization.GraphKind, node.GraphKind, bridge.GraphKind, asset.GraphKindNetwork, asset.GraphKindHost, asset.GraphKindAsset, resource.GraphKind, finding.GraphKind}

func parseGraphNode(raw string) (string, int64, error) {
	kind, rawID, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(raw), "ocellus:"), ":")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if !ok || err != nil || id <= 0 || !slices.Contains(graphKinds, kind) {
		return "", 0, fmt.Errorf("invalid node %q: want ocellus:<kind>:<id> with kind one of %s", raw, strings.Join(graphKinds, ", "))
	}
	return kind, id, nil
}

func aiGraphNode(n wiring.GraphNode) map[string]any {
	out := map[string]any{"id": fmt.Sprintf("ocellus:%s:%d", n.Kind, n.ID), "kind": n.Kind, "label": n.Label, "children": n.Children}
	for k, v := range map[string]string{"type": n.Type, "detail": n.Detail, "status": n.Status} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func aiGraphGroup(rel, dir, kind string, provenance bool, total, offset int, nodes []wiring.GraphNode) map[string]any {
	list := make([]map[string]any, len(nodes))
	for i, n := range nodes {
		list[i] = aiGraphNode(n)
	}
	out := map[string]any{"rel": rel, "dir": dir, "kind": kind, "total": total, "nodes": list}
	if provenance {
		out["provenance"] = true
	}
	if next := offset + len(nodes); next < total {
		out["more"] = map[string]any{"rel": rel, "dir": dir, "kind": kind, "offset": next}
	}
	return out
}

// graphVisible 校验中心节点属于会话所属组织的可见范围.
func (p *Plugin) graphVisible(ctx context.Context, orgID int64, around wiring.GraphView) (bool, error) {
	n := around.Node
	hostVisible := func(id int64) (bool, error) {
		in, err := p.deps.Assets.HostsInOrganization(ctx, orgID, []int64{id})
		return in[id], err
	}
	switch n.Kind {
	case organization.GraphKind:
		return n.ID == orgID, nil
	case bridge.GraphKind:
		return n.OrganizationID == 0 || n.OrganizationID == orgID, nil
	case node.GraphKind:
		for _, g := range around.Groups {
			if g.Rel == "resident" && g.Dir == "in" && len(g.Nodes) > 0 {
				usable, err := p.deps.Assets.UsableNetworks(ctx, orgID, []int64{g.Nodes[0].ID})
				return usable[g.Nodes[0].ID], err
			}
		}
		return false, nil
	case resource.GraphKind, finding.GraphKind:
		return n.OrganizationID == orgID, nil
	case asset.GraphKindHost:
		return hostVisible(n.ID)
	case asset.GraphKindAsset:
		for _, g := range around.Groups {
			if g.Rel == "has_asset" && g.Dir == "in" && len(g.Nodes) > 0 {
				return hostVisible(g.Nodes[0].ID)
			}
		}
	case asset.GraphKindNetwork:
		usable, err := p.deps.Assets.UsableNetworks(ctx, orgID, []int64{n.ID})
		return usable[n.ID], err
	}
	return false, nil
}

func (p *Plugin) graphGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "View the current organization's topology around one node: the node and its neighbours grouped by relation, each group's first " +
			strconv.Itoa(wiring.GraphPageSize) + " nodes with the group's total, every neighbour with its number of children. Walk by calling again with a neighbour as the node; a group with more nodes than shown carries `more` (rel, dir, kind, offset): pass those back to read its next page. " +
			"A relation points from parent to child (dir out lists the node's children, in its parents). Network & spatial topology relations: has_network, has_bridge, has_resource and has_finding (organization), resident (network to node), member (network to host), in_network (network to resource), owns (host to its local network), has_asset (host to asset), affected_by (asset to finding), grants (resource to the host it opens), hop (bridge to node/resource), pinned_via (resource route override to node/resource), and a/aaaa/cname/cert/origin (host to host). " +
			"Groups marked `provenance: true` (derived, harvested) record discovery lineage only and do not imply network reachability.",
		ReadOnly: true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in graphGetIn) rt.ToolResult {
		kind, id, err := parseGraphNode(in.Node)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		g := p.deps.Graph(orgID)
		around, err := g.Around(ctx, kind, id)
		if err == nil {
			var ok bool
			if ok, err = p.graphVisible(ctx, orgID, around); err == nil && !ok {
				err = wiring.ErrGraphNode
			}
		}
		if err != nil {
			if errors.Is(err, wiring.ErrGraphNode) {
				return rt.ErrorResult("%s is not a node of this organization", in.Node)
			}
			return rt.ErrorResult("%v", err)
		}
		center := aiGraphNode(around.Node)
		if in.Rel == "" {
			groups := make([]map[string]any, len(around.Groups))
			for i, grp := range around.Groups {
				groups[i] = aiGraphGroup(grp.Rel, grp.Dir, grp.Kind, grp.Provenance, grp.Total, 0, grp.Nodes)
			}
			return jsonResult(map[string]any{"node": center, "groups": groups})
		}
		if in.Dir != "out" && in.Dir != "in" {
			return rt.ErrorResult("dir must be out or in")
		}
		page, err := g.Page(ctx, kind, id, in.Rel, in.Dir, in.Kind, max(in.Offset, 0))
		if errors.Is(err, wiring.ErrGraphNode) {
			return rt.ErrorResult("%s has no group %s %s %s", in.Node, in.Rel, in.Dir, in.Kind)
		}
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"node": center, "group": aiGraphGroup(in.Rel, in.Dir, in.Kind, page.Provenance, page.Total, max(in.Offset, 0), page.Nodes)})
	})
}
