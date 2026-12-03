package bridge

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/internal/dialer"
)

// chainProblem 返回点链不可用的原因, 空串表示就绪.
// Bridge.Ready 与全部选路共用此规则; 节点在线状态仅依据节点租约心跳 (NodeState.Online).
func chainProblem(what string, hops []Hop, nodes map[int64]NodeState, resources map[int64]ResourceInfo, usable map[int64]bool) string {
	if len(hops) == 0 {
		return fmt.Sprintf("%s has no hops", what)
	}
	for i, h := range hops {
		switch h.Kind {
		case HopNode:
			n, ok := nodes[h.NodeID]
			switch {
			case i > 0:
				return fmt.Sprintf("%s hop %d: a node hop is only valid at position 0", what, i)
			case !ok || n.Deleted:
				return fmt.Sprintf("%s requires node #%d, which no longer exists", what, h.NodeID)
			case n.Status != "active":
				return fmt.Sprintf("%s requires node %q, which is revoked", what, n.Name)
			case !usable[max(n.NetworkID, PublicNetworkID)]:
				return fmt.Sprintf("%s starts at node %q, which stands on a network the route's scope cannot use", what, n.Name)
			case !n.Online:
				return fmt.Sprintf("%s requires node %q, which is offline", what, n.Name)
			}
		case HopResource:
			c, ok := resources[h.ResourceID]
			switch {
			case !ok:
				return fmt.Sprintf("%s hop %d: resource #%d not found", what, i, h.ResourceID)
			case !dialer.ResourceServesHop(dialer.HopSSH, c.Kind):
				return fmt.Sprintf("%s hop %d: resource #%d is %q, expected ssh", what, i, h.ResourceID, c.Kind)
			case c.Status != "valid":
				return fmt.Sprintf("%s hop %d: resource #%d is %s", what, i, h.ResourceID, statusWord(c.Status))
			case h.Address == "" && c.Address == "" && c.HostKey == "":
				return fmt.Sprintf("%s hop %d: resource #%d has no address", what, i, h.ResourceID)
			}
		case HopProxy:
			if _, err := dialer.ValidateProxyURL(h.ProxyURL); err != nil {
				return fmt.Sprintf("%s hop %d: invalid proxy url: %v", what, i, err)
			}
		default:
			return fmt.Sprintf("%s hop %d has unsupported kind %q", what, i, h.Kind)
		}
	}
	return ""
}

func statusWord(status string) string {
	if status == "" {
		return "unchecked"
	}
	return status
}

func (s *Service) pointFacts(ctx context.Context, chains ...[]Hop) (map[int64]NodeState, map[int64]ResourceInfo, error) {
	var nodeIDs, resourceIDs []int64
	for _, hops := range chains {
		for _, h := range hops {
			switch h.Kind {
			case HopNode:
				nodeIDs = append(nodeIDs, h.NodeID)
			case HopResource:
				resourceIDs = append(resourceIDs, h.ResourceID)
			}
		}
	}
	nodes, err := s.dir.Nodes(ctx, nodeIDs)
	if err != nil {
		return nil, nil, err
	}
	resources, err := s.dir.Resources(ctx, resourceIDs)
	if err != nil {
		return nil, nil, err
	}
	return nodes, resources, nil
}

func nodePlanes(nodes map[int64]NodeState) []int64 {
	out := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, max(n.NetworkID, PublicNetworkID))
	}
	return out
}

// ChainProblem 校验点链在作用域 scope (0 为全局) 下的就绪状态, 返回空串表示可用.
func (s *Service) ChainProblem(ctx context.Context, scope int64, what string, hops []Hop) (string, error) {
	nodes, resources, err := s.pointFacts(ctx, hops)
	if err != nil {
		return "", err
	}
	usable, err := s.dir.UsableNetworks(ctx, scope, nodePlanes(nodes))
	if err != nil {
		return "", err
	}
	return chainProblem(what, hops, nodes, resources, usable), nil
}
