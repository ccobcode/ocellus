// Package organization 管理目标组织与排除规则; Organization.ID 与运行时 WorkspaceID 一致.
package organization

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
)

// AuthorWorkspaceID 为平台内置规则编写工作空间 (Rule Lab) 编号, 独立于任何组织.
const AuthorWorkspaceID int64 = 2147483647

// AuthorWorkspaceName 为规则编写工作空间的显示名 (专名, 不随界面语言翻译).
const AuthorWorkspaceName = "Rule Lab"

var (
	ErrNameRequired = errors.New("organization name is required")
	ErrNameConflict = errors.New("organization name already exists")
	ErrNotFound     = errors.New("organization not found")
)

type Organization struct {
	ID          int64     `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	WorkspaceID int64     `json:"workspace_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type store struct {
	db        *sql.DB
	exclMu    sync.RWMutex
	exclCache exclusionCache
}

func newStore(db *sql.DB) *store { return &store{db: db} }

func normalizeKey(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), " ")
}

const organizationCols = `id, key, name, description, created_at, updated_at`

func scanOrganization(scan func(...any) error) (Organization, error) {
	var item Organization
	if err := scan(
		&item.ID,
		&item.Key,
		&item.Name,
		&item.Description,
		&item.CreatedAt,
		&item.UpdatedAt,
	); err != nil {
		return Organization{}, err
	}
	item.WorkspaceID = item.ID
	return item, nil
}

func (s *store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM organizations`).Scan(&n)
	return n, err
}

func (s *store) Get(ctx context.Context, id int64) (Organization, error) {
	item, err := scanOrganization(s.db.QueryRowContext(ctx, `
		SELECT `+organizationCols+`
		FROM organizations
		WHERE id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Organization{}, ErrNotFound
	}
	return item, err
}

// Issued 判断 id 是否已由组织序列发放 (组织删除后其编号仍视为已发放).
func (s *store) Issued(ctx context.Context, id int64) (bool, error) {
	var last int64
	var called bool
	if err := s.db.QueryRowContext(ctx, `SELECT last_value, is_called FROM organizations_id_seq`).Scan(&last, &called); err != nil {
		return false, err
	}
	return id > 0 && (id < last || called && id == last), nil
}

func (s *store) WorkspaceIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM organizations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
