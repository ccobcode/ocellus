package bridge

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

// 资产 Graph 中网桥包的节点种类与边 (上级 -> 子级).
const (
	GraphKind           = "bridge"
	GraphOrganization   = "has_bridge"
	GraphHopNode        = "hop_node"
	GraphHopResource    = "hop_resource"
	GraphPinnedNode     = "pinned_node"
	GraphPinnedResource = "pinned_resource"
)

func (s *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	var args []any
	bridgeScope := ""
	routeScope := ""
	if q.OrganizationID > 0 {
		args = []any{q.OrganizationID}
		bridgeScope = " AND (b.organization_id = 0 OR b.organization_id = $2)"
		routeScope = " AND rr.organization_id = $2"
	}
	var sql string
	switch edge {
	case GraphOrganization:
		orgFilter := " AND b.organization_id > 0"
		if q.OrganizationID > 0 {
			orgFilter = " AND b.organization_id = $2"
		}
		sql = `SELECT b.organization_id AS parent, b.id AS child, b.updated_at AS rank
			FROM bridges b WHERE b.deleted_at IS NULL` + orgFilter
	case GraphHopNode:
		sql = `SELECT b.id AS parent, (h->>'node_id')::bigint AS child, b.updated_at AS rank
			FROM bridges b, jsonb_array_elements(b.hops) h
			WHERE b.deleted_at IS NULL AND h->>'kind' = 'node' AND (h->>'node_id') IS NOT NULL` + bridgeScope
	case GraphHopResource:
		sql = `SELECT b.id AS parent, (h->>'resource_id')::bigint AS child, b.updated_at AS rank
			FROM bridges b, jsonb_array_elements(b.hops) h
			WHERE b.deleted_at IS NULL AND h->>'kind' = 'resource' AND (h->>'resource_id') IS NOT NULL` + bridgeScope
	case GraphPinnedNode:
		sql = `SELECT rr.resource_id AS parent, (h->>'node_id')::bigint AS child, rr.updated_at AS rank
			FROM resource_routes rr, jsonb_array_elements(rr.hops) h
			WHERE h->>'kind' = 'node' AND (h->>'node_id') IS NOT NULL` + routeScope
	case GraphPinnedResource:
		sql = `SELECT rr.resource_id AS parent, (h->>'resource_id')::bigint AS child, rr.updated_at AS rank
			FROM resource_routes rr, jsonb_array_elements(rr.hops) h
			WHERE h->>'kind' = 'resource' AND (h->>'resource_id') IS NOT NULL` + routeScope
	default:
		return pgdb.Links{}, fmt.Errorf("bridge: no graph edge %q", edge)
	}
	return pgdb.QueryLinks(ctx, s.db, pgdb.Edges{SQL: sql, Args: args}, q)
}

func (s *store) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	if len(ids) == 0 {
		return []pgdb.GraphNode{}, nil
	}
	return pgdb.GraphNodes(ctx, s.db, `
		SELECT id, CASE WHEN is_default THEN 'default' ELSE 'bridge' END, name, remark, CASE WHEN enabled THEN 'active' ELSE 'disabled' END, organization_id
		FROM bridges WHERE id = ANY($1) AND deleted_at IS NULL`, ids)
}
