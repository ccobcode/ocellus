package wiring

import (
	"context"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/survey"
)

// 跨领域读视图：按页批量补齐关联领域名称与计数，供 REST 与会话工具共用。

type ResourceView struct {
	resource.Resource
	HostKey       string       `json:"host_key,omitempty"`
	NetworkKey    string       `json:"network_key,omitempty"`
	SourceHostKey string       `json:"source_host_key,omitempty"`
	Route         []bridge.Hop `json:"route,omitempty"`
}

func (s *Services) ResourceViews(ctx context.Context, items []resource.Resource) ([]ResourceView, error) {
	out := make([]ResourceView, len(items))
	if len(items) == 0 {
		return out, nil
	}
	ids := make([]int64, len(items))
	var hostIDs, networkIDs, routeResourceIDs []int64
	for i, c := range items {
		ids[i] = c.ID
		out[i].Resource = c
		for _, id := range []*int64{c.HostID, c.SourceHostID} {
			if id != nil && *id > 0 {
				hostIDs = append(hostIDs, *id)
			}
		}
		if c.NetworkID != nil && *c.NetworkID > 0 {
			networkIDs = append(networkIDs, *c.NetworkID)
		}
	}
	routes, err := s.Bridges.ResourceRoutes(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i, c := range items {
		if hops := routes[c.ID]; len(hops) > 0 {
			out[i].Route = hops
			for _, h := range hops {
				if h.Kind == bridge.HopResource {
					routeResourceIDs = append(routeResourceIDs, h.ResourceID)
				}
			}
		}
	}
	networks, err := s.Assets.NetworksByID(ctx, networkIDs)
	if err != nil {
		return nil, err
	}
	hosts := map[int64]asset.Host{}
	if len(hostIDs) > 0 {
		list, err := s.Assets.Hosts(ctx, hostIDs)
		if err != nil {
			return nil, err
		}
		for _, h := range list {
			hosts[h.ID] = h
		}
	}
	var nodes map[int64]string
	var labels map[int64]string
	if len(routeResourceIDs) > 0 || slices.ContainsFunc(out, func(v ResourceView) bool { return len(v.Route) > 0 }) {
		if nodes, err = s.Nodes.Names(ctx); err != nil {
			return nil, err
		}
		if labels, err = s.Resources.Labels(ctx, routeResourceIDs); err != nil {
			return nil, err
		}
	}
	for i, c := range items {
		if h, ok := hosts[deref(c.HostID)]; ok {
			out[i].HostKey = h.Key
		}
		out[i].NetworkKey = networks[deref(c.NetworkID)].Key
		if h, ok := hosts[deref(c.SourceHostID)]; ok {
			out[i].SourceHostKey = h.Key
		}
		nameHops(out[i].Route, nodes, labels)
	}
	return out, nil
}

type BrowserSessionView struct {
	browser.Session
	BridgeName string `json:"bridge_name,omitempty"`
}

func (s *Services) BrowserSessionViews(ctx context.Context, items []browser.Session) ([]BrowserSessionView, error) {
	ids := make([]int64, 0, len(items))
	for _, sess := range items {
		if sess.BridgeID > 0 {
			ids = append(ids, sess.BridgeID)
		}
	}
	names, err := s.Bridges.Names(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]BrowserSessionView, len(items))
	for i, sess := range items {
		out[i] = BrowserSessionView{Session: sess, BridgeName: names[sess.BridgeID]}
	}
	return out, nil
}

type NetworkRef struct {
	ID   int64  `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

type BridgeView struct {
	bridge.Bridge
	ReachNetworks []NetworkRef `json:"reach_networks"`
	Hops          []bridge.Hop `json:"hops"`
}

// BridgeViews 批量补齐平面与跳显示名（节点与资源含已删除记录）。
func (s *Services) BridgeViews(ctx context.Context, items []bridge.Bridge) ([]BridgeView, error) {
	out := make([]BridgeView, len(items))
	if len(items) == 0 {
		return out, nil
	}
	var netIDs, resourceIDs []int64
	for _, b := range items {
		netIDs = append(netIDs, b.Reach...)
		for _, h := range b.Hops {
			if h.Kind == bridge.HopResource {
				resourceIDs = append(resourceIDs, h.ResourceID)
			}
		}
	}
	nets, err := s.Assets.NetworksByID(ctx, netIDs)
	if err != nil {
		return nil, err
	}
	nodes, err := s.Nodes.Names(ctx)
	if err != nil {
		return nil, err
	}
	labels, err := s.Resources.Labels(ctx, resourceIDs)
	if err != nil {
		return nil, err
	}
	for i, b := range items {
		v := BridgeView{Bridge: b, Hops: slices.Clone(b.Hops), ReachNetworks: []NetworkRef{}}
		for _, id := range b.Reach {
			if n, ok := nets[id]; ok {
				v.ReachNetworks = append(v.ReachNetworks, NetworkRef{ID: id, Key: n.Key, Name: n.Name})
			}
		}
		nameHops(v.Hops, nodes, labels)
		out[i] = v
	}
	return out, nil
}

func nameHops(hops []bridge.Hop, nodes, labels map[int64]string) {
	for i := range hops {
		h := &hops[i]
		switch {
		case h.Label != "":
		case h.Kind == bridge.HopNode:
			h.Label = nodes[h.NodeID]
		case h.Kind == bridge.HopResource:
			h.Label = labels[h.ResourceID]
		}
	}
}

type EffectiveBridgeView struct {
	OrganizationID int64       `json:"organization_id"`
	Inherited      bool        `json:"inherited"`
	Effective      *BridgeView `json:"effective,omitempty"`
	Global         *BridgeView `json:"global,omitempty"`
	Custom         *BridgeView `json:"custom,omitempty"`
}

func (s *Services) EffectiveBridgeViews(ctx context.Context, e bridge.EffectiveView) (EffectiveBridgeView, error) {
	out := EffectiveBridgeView{OrganizationID: e.OrganizationID, Inherited: e.Inherited}
	var items []bridge.Bridge
	var slots []**BridgeView
	for _, f := range []struct {
		src *bridge.Bridge
		dst **BridgeView
	}{{e.Effective, &out.Effective}, {e.Global, &out.Global}, {e.Custom, &out.Custom}} {
		if f.src != nil {
			items, slots = append(items, *f.src), append(slots, f.dst)
		}
	}
	views, err := s.BridgeViews(ctx, items)
	if err != nil {
		return EffectiveBridgeView{}, err
	}
	for i := range views {
		*slots[i] = &views[i]
	}
	return out, nil
}

type FindingView struct {
	finding.Finding
	Assets []asset.Ref       `json:"assets"`
	Hosts  []asset.HostBrief `json:"hosts"`
}

func (s *Services) FindingViews(ctx context.Context, items []finding.Finding) ([]FindingView, error) {
	var ids, hostIDs []int64
	for _, f := range items {
		ids = append(ids, f.AssetIDs...)
		hostIDs = append(hostIDs, f.HostIDs...)
	}
	byID := map[int64]asset.Ref{}
	if len(ids) > 0 {
		refs, err := s.Assets.AssetRefs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range refs {
			byID[r.ID] = r
		}
	}
	hosts := map[int64]asset.HostBrief{}
	if len(hostIDs) > 0 {
		list, err := s.Assets.Hosts(ctx, hostIDs)
		if err != nil {
			return nil, err
		}
		for _, h := range list {
			hosts[h.ID] = asset.HostBrief{ID: h.ID, Key: h.Key, Kind: h.Kind}
		}
	}
	out := make([]FindingView, len(items))
	for i, f := range items {
		out[i] = FindingView{Finding: f, Assets: []asset.Ref{}, Hosts: []asset.HostBrief{}}
		for _, id := range f.AssetIDs {
			if r, ok := byID[id]; ok {
				out[i].Assets = append(out[i].Assets, r)
			}
		}
		for _, id := range f.HostIDs {
			if h, ok := hosts[id]; ok {
				out[i].Hosts = append(out[i].Hosts, h)
			}
		}
	}
	return out, nil
}

type ExpkitIntakeView struct {
	expkit.Intake
	SourceFindingTitle string `json:"source_finding_title,omitempty"`
}

// ExpkitIntakeViews 批量补齐录入来源漏洞的标题（含已删除漏洞）。
func (s *Services) ExpkitIntakeViews(ctx context.Context, items []expkit.Intake) ([]ExpkitIntakeView, error) {
	var ids []int64
	for _, in := range items {
		if in.SourceFindingID > 0 {
			ids = append(ids, in.SourceFindingID)
		}
	}
	titles, err := s.Findings.Titles(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ExpkitIntakeView, len(items))
	for i, in := range items {
		out[i] = ExpkitIntakeView{Intake: in, SourceFindingTitle: titles[in.SourceFindingID]}
	}
	return out, nil
}

type ProbeView struct {
	probe.Probe
	ResourceLabel string `json:"resource_label,omitempty"`
	BridgeName    string `json:"bridge_name,omitempty"`
	NodeName      string `json:"node_name,omitempty"`
}

// ProbeViews 批量补齐探针关联名称（节点与资源含已删除记录；优先取执行节点，否则取目标节点）。
func (s *Services) ProbeViews(ctx context.Context, items []probe.Probe) ([]ProbeView, error) {
	out := make([]ProbeView, len(items))
	if len(items) == 0 {
		return out, nil
	}
	var bridgeIDs, resourceIDs []int64
	for _, p := range items {
		resourceIDs = append(resourceIDs, p.ResourceID)
		if p.BridgeID != nil {
			bridgeIDs = append(bridgeIDs, *p.BridgeID)
		}
	}
	nodes, err := s.Nodes.Names(ctx)
	if err != nil {
		return nil, err
	}
	bridges, err := s.Bridges.Names(ctx, bridgeIDs)
	if err != nil {
		return nil, err
	}
	labels, err := s.Resources.Labels(ctx, resourceIDs)
	if err != nil {
		return nil, err
	}
	for i, p := range items {
		out[i] = ProbeView{Probe: p, ResourceLabel: labels[p.ResourceID], BridgeName: bridges[deref(p.BridgeID)]}
		switch {
		case p.NodeID != nil:
			out[i].NodeName = nodes[*p.NodeID]
		case p.AssignedNodeID != nil:
			out[i].NodeName = nodes[*p.AssignedNodeID]
		}
	}
	return out, nil
}

type TaskView struct {
	survey.Task
	NodeName string `json:"node_name,omitempty"`
}

func (s *Services) TaskViews(ctx context.Context, tasks []survey.Task) ([]TaskView, error) {
	out := make([]TaskView, len(tasks))
	if len(tasks) == 0 {
		return out, nil
	}
	names, err := s.Nodes.Names(ctx)
	if err != nil {
		return nil, err
	}
	for i, t := range tasks {
		out[i] = TaskView{Task: t, NodeName: names[deref(t.NodeID)]}
	}
	return out, nil
}

type SurveyBrief struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type HostView struct {
	asset.HostRow
	Survey *SurveyBrief `json:"survey,omitempty"`
}

func (s *Services) HostViews(ctx context.Context, organizationID int64, rows []asset.HostRow) ([]HostView, error) {
	out := make([]HostView, len(rows))
	ids := make([]int64, len(rows))
	for i, r := range rows {
		out[i].HostRow = r
		ids[i] = r.ID
	}
	if len(rows) == 0 {
		return out, nil
	}
	latest, err := s.Surveys.Latest(ctx, organizationID, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if j, ok := latest[out[i].ID]; ok {
			out[i].Survey = &SurveyBrief{ID: j.ID, Status: j.Status, Error: j.Error}
		}
	}
	return out, nil
}

type NodeView struct {
	node.Node
	Running int `json:"running"`
}

func (s *Services) NodeViews(ctx context.Context, items []node.Node) ([]NodeView, error) {
	tasks, err := s.Surveys.RunningByNode(ctx)
	if err != nil {
		return nil, err
	}
	probes, err := s.Probes.RunningByNode(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]NodeView, len(items))
	for i, n := range items {
		out[i] = NodeView{Node: n, Running: tasks[n.ID] + probes[n.ID]}
	}
	return out, nil
}

type NetworkView struct {
	asset.Network
	Hosts            int64  `json:"hosts"`
	Bridges          int64  `json:"bridges"`
	OrganizationName string `json:"organization_name,omitempty"`
}

func (s *Services) NetworkViews(ctx context.Context, organizationID int64, items []asset.Network) ([]NetworkView, error) {
	ids := make([]int64, len(items))
	var owners []int64
	for i, n := range items {
		ids[i] = n.ID
		if n.OrganizationID != nil {
			owners = append(owners, *n.OrganizationID)
		}
	}
	hosts, err := s.Assets.NetworkHostCounts(ctx, organizationID, ids)
	if err != nil {
		return nil, err
	}
	bridges, err := s.Bridges.CountByNetwork(ctx, organizationID)
	if err != nil {
		return nil, err
	}
	names, err := s.Organizations.Names(ctx, owners)
	if err != nil {
		return nil, err
	}
	out := make([]NetworkView, len(items))
	for i, n := range items {
		out[i] = NetworkView{Network: n, Hosts: hosts[n.ID], Bridges: bridges[n.ID], OrganizationName: names[deref(n.OrganizationID)]}
	}
	return out, nil
}

// OrganizationActivity 汇总组织执行中作业数（测绘与探针，不含排队）与最近流水时间。
type OrganizationActivity struct {
	OrganizationID int64      `json:"organization_id"`
	RunningJobs    int64      `json:"running_jobs"`
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
}

func (s *Services) OrganizationActivities(ctx context.Context) ([]OrganizationActivity, error) {
	ids, err := s.Organizations.WorkspaceIDs(ctx)
	if err != nil {
		return nil, err
	}
	surveys, err := s.Surveys.RunningByOrganization(ctx)
	if err != nil {
		return nil, err
	}
	probes, err := s.Probes.RunningByOrganization(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := s.Journal.LatestAt(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]OrganizationActivity, len(ids))
	for i, id := range ids {
		out[i] = OrganizationActivity{OrganizationID: id, RunningJobs: surveys[id] + probes[id]}
		if at, ok := latest[id]; ok {
			out[i].LastActivityAt = &at
		}
	}
	return out, nil
}
