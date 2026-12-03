package pgdb

import (
	"context"
	"database/sql"
	"fmt"
)

// LinkQuery 描述图邻接查询: Out 为真查 parent->child, 否则查 child->parent.
// Limit<=0 仅按锚点计数; Limit>0 时, Each=true 为各锚点取首页并计数, Each=false 仅查 Anchors[0] 并支持 Offset.
type LinkQuery struct {
	OrganizationID int64
	Out            bool
	Anchors        []int64
	Offset, Limit  int
	Each           bool
}

// Edges 提供边来源只读子查询 (代码常量), 输出 (parent, child, rank); $1 为锚点数组 (bigint[]), Args 从 $2 起绑定.
type Edges struct {
	SQL  string
	Args []any
}

// Links 为邻接查询结果: 单锚点分页填 IDs/Total, 计数填 Counts, Each 模式填 Pages 与 Counts.
type Links struct {
	IDs    []int64
	Total  int
	Counts map[int64]int
	Pages  map[int64][]int64
}

func QueryLinks(ctx context.Context, db *sql.DB, e Edges, q LinkQuery) (Links, error) {
	anchor, other := "child", "parent"
	if q.Out {
		anchor, other = "parent", "child"
	}
	from := fmt.Sprintf("(%s) e WHERE e.%s = ANY($1)", e.SQL, anchor)
	args := append([]any{q.Anchors}, e.Args...)
	if q.Limit <= 0 {
		rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT e.%s, count(*) FROM %s GROUP BY 1", anchor, from), args...)
		if err != nil {
			return Links{}, err
		}
		defer rows.Close()
		out := Links{Counts: map[int64]int{}}
		for rows.Next() {
			var id int64
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return Links{}, err
			}
			out.Counts[id] = n
		}
		return out, rows.Err()
	}
	if len(q.Anchors) == 0 {
		return Links{IDs: []int64{}, Counts: map[int64]int{}, Pages: map[int64][]int64{}}, nil
	}
	if q.Each {
		return queryLinkPages(ctx, db, from, anchor, other, args, q.Limit)
	}
	args[0] = q.Anchors[:1]
	out := Links{IDs: []int64{}}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+from, args...).Scan(&out.Total); err != nil {
		return Links{}, err
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT e.%[1]s FROM %[2]s ORDER BY e.rank DESC, e.%[1]s DESC LIMIT $%[3]d OFFSET $%[4]d", other, from, len(args)+1, len(args)+2),
		append(args, min(q.Limit, 200), max(q.Offset, 0))...)
	if err != nil {
		return Links{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return Links{}, err
		}
		out.IDs = append(out.IDs, id)
	}
	return out, rows.Err()
}

func queryLinkPages(ctx context.Context, db *sql.DB, from, anchor, other string, args []any, limit int) (Links, error) {
	out := Links{IDs: []int64{}, Counts: map[int64]int{}, Pages: map[int64][]int64{}}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(
		"SELECT a, o, t FROM (SELECT e.%[1]s a, e.%[2]s o, count(*) OVER w t, row_number() OVER (w ORDER BY e.rank DESC, e.%[2]s DESC) n FROM %[3]s WINDOW w AS (PARTITION BY e.%[1]s)) s WHERE n <= $%[4]d ORDER BY a, n",
		anchor, other, from, len(args)+1), append(args, min(limit, 200))...)
	if err != nil {
		return Links{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var a, o int64
		var total int
		if err := rows.Scan(&a, &o, &total); err != nil {
			return Links{}, err
		}
		out.Pages[a] = append(out.Pages[a], o)
		out.Counts[a] = total
	}
	return out, rows.Err()
}

type GraphNode struct {
	ID             int64
	Type           string
	Label          string
	Detail         string
	Status         string
	OrganizationID int64
}

// GraphNodes 执行 query ($1 为编号数组), 按 (id, type, label, detail, status, organization_id) 顺序扫描结果.
func GraphNodes(ctx context.Context, db *sql.DB, query string, ids []int64) ([]GraphNode, error) {
	rows, err := db.QueryContext(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GraphNode{}
	for rows.Next() {
		var n GraphNode
		if err := rows.Scan(&n.ID, &n.Type, &n.Label, &n.Detail, &n.Status, &n.OrganizationID); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
