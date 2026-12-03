package organization

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

const (
	GraphOrganizations = "organizations"
	GraphKind          = "organization"
)

func (s *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	if edge != GraphOrganizations {
		return pgdb.Links{}, fmt.Errorf("organization: no graph edge %q", edge)
	}
	e := pgdb.Edges{SQL: `SELECT 0::bigint AS parent, o.id AS child, o.updated_at AS rank FROM organizations o`}
	if q.OrganizationID > 0 {
		e.SQL += " WHERE o.id = $2"
		e.Args = []any{q.OrganizationID}
	}
	return pgdb.QueryLinks(ctx, s.db, e, q)
}

func (s *store) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return pgdb.GraphNodes(ctx, s.db, `
		SELECT id, '', name, key, '', id FROM organizations WHERE id = ANY($1)`, ids)
}
