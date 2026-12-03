package wiring

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/resource"
)

// 资产 Graph 查询: 按中心节点分页读取一层双向邻居与子级计数.

const GraphPageSize = 12

// GraphAll 是跨组织根节点的种类标识 (编号 0, 仅组织外可用).
const GraphAll = "all"

var ErrGraphNode = errors.New("graph node not found")

// graphRelation 定义资产 Graph 的单条有向关系 (parent -> child); provenance 为真表示纯派生血缘, 不代表网络可达.
type graphRelation struct {
	rel           string
	parent, child string
	edge          string
	provenance    bool
	links         func(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error)
}

func graphRelations(s *Services) []graphRelation {
	assets, resources, findings, orgs := s.Assets.GraphLinks, s.Resources.GraphLinks, s.Findings.GraphLinks, s.Organizations.GraphLinks
	nodes, bridges := s.Nodes.GraphLinks, s.Bridges.GraphLinks
	const (
		org          = organization.GraphKind
		network      = asset.GraphKindNetwork
		host         = asset.GraphKindHost
		item         = asset.GraphKindAsset
		resourceKind = resource.GraphKind
		vuln         = finding.GraphKind
		nodeKind     = node.GraphKind
		bridgeKind   = bridge.GraphKind
	)
	rels := []graphRelation{
		{"has_organization", GraphAll, org, organization.GraphOrganizations, false, orgs},
		{"has_network", org, network, asset.GraphNetworks, false, assets},
		{"has_bridge", org, bridgeKind, bridge.GraphOrganization, false, bridges},
		{"has_resource", org, resourceKind, resource.GraphOrganization, false, resources},
		{"has_finding", org, vuln, finding.GraphOrganization, false, findings},
		{"resident", network, nodeKind, node.GraphResident, false, nodes},
		{"member", network, host, asset.GraphMember, false, assets},
		{"in_network", network, resourceKind, resource.GraphInNetwork, false, resources},
		{"owns", host, network, asset.GraphOwns, false, assets},
		{"has_asset", host, item, asset.GraphHasAsset, false, assets},
		{"affected_by", item, vuln, finding.GraphAsset, false, findings},
		{"grants", resourceKind, host, resource.GraphGrants, false, resources},
		{"hop", bridgeKind, nodeKind, bridge.GraphHopNode, false, bridges},
		{"hop", bridgeKind, resourceKind, bridge.GraphHopResource, false, bridges},
		{"pinned_via", resourceKind, nodeKind, bridge.GraphPinnedNode, false, bridges},
		{"pinned_via", resourceKind, resourceKind, bridge.GraphPinnedResource, false, bridges},
		// 纯派生血缘 (provenance = true): 仅记录来源关系, 不代表网络可达.
		{"derived", host, host, asset.GraphDerived, true, assets},
		{"harvested", host, resourceKind, resource.GraphHarvested, true, resources},
		{"derived", resourceKind, resourceKind, resource.GraphDerived, true, resources},
	}
	for _, kind := range []string{asset.RelationA, asset.RelationAAAA, asset.RelationCNAME, asset.RelationCert, asset.RelationOrigin} {
		rels = append(rels, graphRelation{kind, host, host, kind, false, assets})
	}
	return rels
}

func graphNames(s *Services) map[string]func(context.Context, []int64) ([]pgdb.GraphNode, error) {
	of := func(kind string) func(context.Context, []int64) ([]pgdb.GraphNode, error) {
		return func(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
			return s.Assets.GraphNodes(ctx, kind, ids)
		}
	}
	return map[string]func(context.Context, []int64) ([]pgdb.GraphNode, error){
		organization.GraphKind: s.Organizations.GraphNodes,
		node.GraphKind:         s.Nodes.GraphNodes,
		bridge.GraphKind:       s.Bridges.GraphNodes,
		asset.GraphKindNetwork: of(asset.GraphKindNetwork),
		asset.GraphKindHost:    of(asset.GraphKindHost),
		asset.GraphKindAsset:   of(asset.GraphKindAsset),
		resource.GraphKind:     s.Resources.GraphNodes,
		finding.GraphKind:      s.Findings.GraphNodes,
	}
}

// GraphNode 是资产 Graph 节点; Key 格式为 <kind>:<id>, Children 为全部出边邻居总数.
type GraphNode struct {
	Key            string `json:"key"`
	Kind           string `json:"kind"`
	ID             int64  `json:"id"`
	Type           string `json:"type"`
	Label          string `json:"label"`
	Detail         string `json:"detail,omitempty"`
	Status         string `json:"status"`
	OrganizationID int64  `json:"organization_id,omitempty"`
	Children       int    `json:"children"`
}

// GraphGroup 是中心节点按关系与方向 (out/in) 分组的一页邻居.
type GraphGroup struct {
	Rel        string      `json:"rel"`
	Dir        string      `json:"dir"`
	Kind       string      `json:"kind"`
	Provenance bool        `json:"provenance,omitempty"`
	Total      int         `json:"total"`
	Nodes      []GraphNode `json:"nodes"`
}

type GraphView struct {
	Node   GraphNode    `json:"node"`
	Groups []GraphGroup `json:"groups"`
}

type GraphPage struct {
	Provenance bool        `json:"provenance,omitempty"`
	Total      int         `json:"total"`
	Nodes      []GraphNode `json:"nodes"`
}

type Graph struct {
	org   int64
	rels  []graphRelation
	names map[string]func(context.Context, []int64) ([]pgdb.GraphNode, error)
}

// Graph 返回指定组织 (0 为全局) 的资产 Graph 查询句柄.
func (s *Services) Graph(organizationID int64) Graph {
	r := Graph{org: organizationID, names: graphNames(s)}
	for _, rel := range graphRelations(s) {
		if organizationID > 0 && rel.parent == GraphAll {
			continue
		}
		r.rels = append(r.rels, rel)
	}
	return r
}

func (r Graph) query(out bool, anchors []int64, offset, limit int) pgdb.LinkQuery {
	return pgdb.LinkQuery{OrganizationID: r.org, Out: out, Anchors: anchors, Offset: offset, Limit: limit}
}

func (r Graph) nodes(ctx context.Context, kind string, ids []int64) ([]GraphNode, error) {
	out := []GraphNode{}
	name, ok := r.names[kind]
	if (!ok && kind != GraphAll) || len(ids) == 0 {
		return out, nil
	}
	rows := []pgdb.GraphNode{{ID: 0}}
	if kind != GraphAll {
		var err error
		if rows, err = name(ctx, ids); err != nil {
			return nil, err
		}
	}
	children := map[int64]int{}
	for _, rel := range r.rels {
		if rel.parent != kind {
			continue
		}
		links, err := rel.links(ctx, rel.edge, r.query(true, ids, 0, 0))
		if err != nil {
			return nil, err
		}
		for id, n := range links.Counts {
			children[id] += n
		}
	}
	byID := map[int64]pgdb.GraphNode{}
	for _, n := range rows {
		byID[n.ID] = n
	}
	for _, id := range ids {
		if n, ok := byID[id]; ok {
			out = append(out, GraphNode{
				Key: fmt.Sprintf("%s:%d", kind, id), Kind: kind, ID: id, Type: n.Type, Label: n.Label, Detail: n.Detail,
				Status: n.Status, OrganizationID: n.OrganizationID, Children: children[id],
			})
		}
	}
	return out, nil
}

func (r Graph) center(ctx context.Context, kind string, id int64) (GraphNode, error) {
	if kind == GraphAll {
		if id != 0 || r.org > 0 {
			return GraphNode{}, ErrGraphNode
		}
		return GraphNode{Key: GraphAll + ":0", Kind: GraphAll}, nil
	}
	if _, ok := r.names[kind]; !ok || id <= 0 {
		return GraphNode{}, ErrGraphNode
	}
	nodes, err := r.nodes(ctx, kind, []int64{id})
	if err != nil {
		return GraphNode{}, err
	}
	if len(nodes) == 0 {
		return GraphNode{}, ErrGraphNode
	}
	return nodes[0], nil
}

// Around 读取 kind:id 及其全部非空双向邻居分组的第一页, 不存在时返回 ErrGraphNode.
func (r Graph) Around(ctx context.Context, kind string, id int64) (GraphView, error) {
	node, err := r.center(ctx, kind, id)
	if err != nil {
		return GraphView{}, err
	}
	first, err := r.groups(ctx, kind, []int64{id}, GraphPageSize)
	if err != nil {
		return GraphView{}, err
	}
	view := GraphView{Node: node, Groups: first[id]}
	if view.Groups == nil {
		view.Groups = []GraphGroup{}
	}
	view.Node.Children = 0
	for _, g := range view.Groups {
		if g.Dir == "out" {
			view.Node.Children += g.Total
		}
	}
	return view, nil
}

func (r Graph) groups(ctx context.Context, kind string, ids []int64, limit int) (map[int64][]GraphGroup, error) {
	type page struct {
		owner int64
		index int
		ids   []int64
	}
	out := map[int64][]GraphGroup{}
	pages := []page{}
	want := map[string][]int64{}
	for _, rel := range r.rels {
		for _, down := range []bool{true, false} {
			dir, from, end := "out", rel.parent, rel.child
			if !down {
				dir, from, end = "in", rel.child, rel.parent
			}
			if from != kind {
				continue
			}
			links, err := rel.links(ctx, rel.edge, pgdb.LinkQuery{OrganizationID: r.org, Out: down, Anchors: ids, Limit: limit, Each: true})
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				total := links.Counts[id]
				if total == 0 {
					continue
				}
				pages = append(pages, page{owner: id, index: len(out[id]), ids: links.Pages[id]})
				out[id] = append(out[id], GraphGroup{Rel: rel.rel, Dir: dir, Kind: end, Provenance: rel.provenance, Total: total, Nodes: []GraphNode{}})
				for _, n := range links.Pages[id] {
					if !slices.Contains(want[end], n) {
						want[end] = append(want[end], n)
					}
				}
			}
		}
	}
	read := map[string]map[int64]GraphNode{}
	for k, list := range want {
		nodes, err := r.nodes(ctx, k, list)
		if err != nil {
			return nil, err
		}
		read[k] = map[int64]GraphNode{}
		for _, n := range nodes {
			read[k][n.ID] = n
		}
	}
	for _, p := range pages {
		g := &out[p.owner][p.index]
		for _, id := range p.ids {
			if n, ok := read[g.Kind][id]; ok {
				g.Nodes = append(g.Nodes, n)
			}
		}
	}
	return out, nil
}

// Page 读取 kind:id 指定关系与方向的下一页邻居.
func (r Graph) Page(ctx context.Context, kind string, id int64, rel, dir, end string, offset int) (GraphPage, error) {
	if _, err := r.center(ctx, kind, id); err != nil {
		return GraphPage{}, err
	}
	for _, x := range r.rels {
		out := dir == "out" && x.parent == kind && x.child == end
		in := dir == "in" && x.child == kind && x.parent == end
		if x.rel != rel || (!out && !in) {
			continue
		}
		links, err := x.links(ctx, x.edge, r.query(out, []int64{id}, offset, GraphPageSize))
		if err != nil {
			return GraphPage{}, err
		}
		nodes, err := r.nodes(ctx, end, links.IDs)
		if err != nil {
			return GraphPage{}, err
		}
		return GraphPage{Provenance: x.provenance, Total: links.Total, Nodes: nodes}, nil
	}
	return GraphPage{}, ErrGraphNode
}
