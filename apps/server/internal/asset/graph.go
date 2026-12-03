package asset

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

// 资产 Graph 的边名 (parent -> child); 主机关系边名同 Relation* 常量.
const (
	GraphMember   = "member"
	GraphOwns     = "owns"
	GraphHasAsset = "has_asset"
	GraphDerived  = "derived"
	GraphNetworks = "has_network"
)

// GraphLinks 执行资产 Graph 邻接查询; OrganizationID > 0 时按 visibleToOrganization 过滤平面, 且公网主机限本组织成员.
func (s *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	e, err := graphEdges(edge, q.OrganizationID)
	if err != nil {
		return pgdb.Links{}, err
	}
	return pgdb.QueryLinks(ctx, s.db, e, q)
}

func graphEdges(edge string, organizationID int64) (pgdb.Edges, error) {
	var args []any
	network := ""
	if organizationID > 0 {
		args = []any{organizationID}
		network = " AND " + fmt.Sprintf(visibleToOrganization, 2)
	}
	switch edge {
	case GraphMember:
		host := ""
		if organizationID > 0 {
			host = " AND (n.kind <> 'public' OR EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $2 AND oh.host_id = m.child))"
		}
		return pgdb.Edges{SQL: `
			SELECT m.parent, m.child, m.rank FROM (
				SELECT h.network_id AS parent, h.id AS child, h.updated_at AS rank FROM hosts h
				UNION SELECT hn.network_id, h.id, h.updated_at FROM host_networks hn JOIN hosts h ON h.id = hn.host_id
			) m JOIN networks n ON n.id = m.parent` + network + host, Args: args}, nil
	case GraphOwns:
		return pgdb.Edges{SQL: `
			SELECT n.owner_host_id AS parent, n.id AS child, n.updated_at AS rank
			FROM networks n WHERE n.owner_host_id IS NOT NULL` + network, Args: args}, nil
	case GraphHasAsset:
		return pgdb.Edges{SQL: `
			SELECT a.host_id AS parent, a.id AS child, a.last_seen_at AS rank
			FROM assets a`}, nil
	case GraphDerived:
		both := ""
		if organizationID > 0 {
			both = " AND " + hostInOrganization("h.source_host_id", 2) + " AND " + hostInOrganization("h.id", 2)
		}
		return pgdb.Edges{SQL: `
			SELECT h.source_host_id AS parent, h.id AS child, h.updated_at AS rank
			FROM hosts h WHERE h.source_host_id IS NOT NULL` + both, Args: args}, nil
	case GraphNetworks:
		org := ""
		if organizationID > 0 {
			org = " WHERE x.parent = $2"
		}
		return pgdb.Edges{SQL: `
			SELECT x.parent, x.child, x.rank FROM (
				SELECT n.organization_id AS parent, n.id AS child, n.updated_at AS rank
				FROM networks n WHERE n.organization_id IS NOT NULL
				UNION SELECT oh.organization_id, n.id, n.updated_at
				FROM organization_hosts oh JOIN hosts h ON h.id = oh.host_id
				JOIN networks n ON n.kind = 'public'
				WHERE h.network_id = n.id OR EXISTS (SELECT 1 FROM host_networks hn WHERE hn.host_id = h.id AND hn.network_id = n.id)
			) x` + org, Args: args}, nil
	}
	if relationKinds[edge] {
		both := ""
		if organizationID > 0 {
			both = " AND " + hostInOrganization("r.host_id", 3) + " AND " + hostInOrganization("r.target_host_id", 3)
		}
		return pgdb.Edges{SQL: `
			SELECT r.host_id AS parent, r.target_host_id AS child, r.updated_at AS rank
			FROM host_relations r
			WHERE r.kind = $2` + both, Args: append([]any{edge}, args...)}, nil
	}
	return pgdb.Edges{}, fmt.Errorf("asset: no graph edge %q", edge)
}

const (
	GraphKindNetwork = "network"
	GraphKindHost    = "host"
	GraphKindAsset   = "asset"
)

func (s *store) GraphNodes(ctx context.Context, kind string, ids []int64) ([]pgdb.GraphNode, error) {
	switch kind {
	case GraphKindNetwork:
		return pgdb.GraphNodes(ctx, s.db, `
			SELECT id, kind, key, CASE WHEN name <> '' AND name <> key THEN name ELSE cidr END, '', COALESCE(organization_id, 0)
			FROM networks WHERE id = ANY($1)`, ids)
	case GraphKindHost:
		return pgdb.GraphNodes(ctx, s.db, `
			SELECT id, kind, key, COALESCE(cdn, ''), '', 0 FROM hosts WHERE id = ANY($1)`, ids)
	case GraphKindAsset:
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, kind, COALESCE(host(ip), ''), COALESCE(hostname, ''), port, COALESCE(protocol, ''), COALESCE(http_title, ''), status
			FROM assets WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []pgdb.GraphNode{}
		for rows.Next() {
			var n pgdb.GraphNode
			var ip, hostname, protocol, title string
			var port int
			if err := rows.Scan(&n.ID, &n.Type, &ip, &hostname, &port, &protocol, &title, &n.Status); err != nil {
				return nil, err
			}
			addr := ip
			if n.Type == KindSite {
				addr = hostname
			}
			n.Label = net.JoinHostPort(addr, strconv.Itoa(port))
			n.Detail = protocol
			if title != "" {
				n.Detail = title
			}
			out = append(out, n)
		}
		return out, rows.Err()
	}
	return nil, fmt.Errorf("asset: no graph node kind %q", kind)
}
