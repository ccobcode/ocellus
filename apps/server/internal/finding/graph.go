package finding

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

// 资产 Graph 中漏洞包的边 (上级 -> 子级).
const (
	GraphAsset        = "asset_findings"
	GraphOrganization = "organization_findings"
)

const GraphKind = "finding"

func (s *store) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	args := []any{OpenStatuses, Severities}
	rank := "ROW(f.status = ANY($2), -COALESCE(array_position($3::text[], f.severity), 99), f.updated_at)"
	cond := "f.deleted_at IS NULL"
	if q.OrganizationID > 0 {
		args = append(args, q.OrganizationID)
		cond += " AND f.organization_id = $4"
	}
	var sql string
	switch edge {
	case GraphAsset:
		// 锚点在内层先筛 (资产一端走 asset_ids 的 GIN 索引)
		pre := "f.id = ANY($1)"
		if q.Out {
			pre = "f.asset_ids && $1::bigint[]"
		}
		sql = `SELECT a.id AS parent, f.id AS child, ` + rank + ` AS rank FROM findings f CROSS JOIN LATERAL unnest(f.asset_ids) AS a(id) WHERE ` + pre + ` AND ` + cond
	case GraphOrganization:
		sql = `SELECT f.organization_id AS parent, f.id AS child, ` + rank + ` AS rank FROM findings f WHERE ` + cond
	default:
		return pgdb.Links{}, fmt.Errorf("finding: no graph edge %q", edge)
	}
	return pgdb.QueryLinks(ctx, s.db, pgdb.Edges{SQL: sql, Args: args}, q)
}

func (s *store) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return pgdb.GraphNodes(ctx, s.db, `
		SELECT id, severity, title, category, status, organization_id FROM findings WHERE id = ANY($1) AND deleted_at IS NULL`, ids)
}
