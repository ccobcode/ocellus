package resource

import (
	"context"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

// 资产 Graph 中资源包的边 (上级 -> 子级).
const (
	GraphGrants       = "grants"
	GraphInNetwork    = "in_network"
	GraphHarvested    = "harvested"
	GraphDerived      = "derived"
	GraphOrganization = "has_resource"
)

const GraphKind = "resource"

func (s *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	var args []any
	org := ""
	if q.OrganizationID > 0 {
		args = []any{q.OrganizationID}
		org = " AND c.organization_id = $2"
	}
	var sql string
	switch edge {
	case GraphGrants:
		sql = `SELECT c.id AS parent, c.host_id AS child, c.updated_at AS rank FROM resources c WHERE c.host_id IS NOT NULL AND c.deleted_at IS NULL`
	case GraphInNetwork:
		sql = `SELECT c.network_id AS parent, c.id AS child, c.updated_at AS rank FROM resources c WHERE c.network_id IS NOT NULL AND c.deleted_at IS NULL`
	case GraphHarvested:
		sql = `SELECT c.source_host_id AS parent, c.id AS child, c.updated_at AS rank FROM resources c WHERE c.source_host_id IS NOT NULL AND c.deleted_at IS NULL`
	case GraphDerived:
		sql = `SELECT c.source_resource_id AS parent, c.id AS child, c.updated_at AS rank
			FROM resources c JOIN resources src ON src.id = c.source_resource_id AND src.deleted_at IS NULL
			WHERE c.deleted_at IS NULL`
	case GraphOrganization:
		sql = `SELECT c.organization_id AS parent, c.id AS child, c.updated_at AS rank FROM resources c WHERE c.deleted_at IS NULL`
	default:
		return pgdb.Links{}, fmt.Errorf("resource: no graph edge %q", edge)
	}
	return pgdb.QueryLinks(ctx, s.db, pgdb.Edges{SQL: sql + org, Args: args}, q)
}

func (s *store) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+` FROM resources c WHERE c.id = ANY($1) AND c.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pgdb.GraphNode{}
	for rows.Next() {
		c, err := scanResource(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, pgdb.GraphNode{ID: c.ID, Type: c.Kind, Label: c.Label(), Detail: c.Summary, Status: c.Status, OrganizationID: c.OrganizationID})
	}
	return out, rows.Err()
}

func (c Resource) Label() string {
	title := strings.TrimSpace(c.Title)
	switch {
	case title != "":
		return title
	case c.Username != "" && c.Address != "":
		return c.Username + "@" + c.Address
	case c.Address != "":
		return c.Address
	case c.Username != "":
		return c.Username
	}
	return fmt.Sprintf("#%d", c.ID)
}
