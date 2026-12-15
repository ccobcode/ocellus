package node

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

const (
	GraphKind     = "node"
	GraphResident = "resident"
)

func (st *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	if edge != GraphResident {
		return pgdb.Links{}, fmt.Errorf("node: no graph edge %q", edge)
	}
	return pgdb.QueryLinks(ctx, st.db, pgdb.Edges{
		SQL: `SELECT n.network_id AS parent, n.id AS child, n.updated_at AS rank
			FROM nodes n WHERE n.deleted_at IS NULL AND n.status = 'active'`,
	}, q)
}

func (st *store) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	if len(ids) == 0 {
		return []pgdb.GraphNode{}, nil
	}
	page, err := st.Search(ctx, Filter{IDs: ids, Limit: len(ids)})
	if err != nil {
		return nil, err
	}
	out := make([]pgdb.GraphNode, 0, len(page.Items))
	for _, n := range page.Items {
		status := "offline"
		if n.Status != Active {
			status = n.Status
		} else if n.Online {
			status = "online"
		}
		out = append(out, pgdb.GraphNode{
			ID:     n.ID,
			Type:   n.Status,
			Label:  n.Name,
			Detail: n.InstanceName,
			Status: status,
		})
	}
	return out, nil
}
