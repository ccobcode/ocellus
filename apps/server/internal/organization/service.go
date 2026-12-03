package organization

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// DeletionParticipant 为组织删除参与方: OrganizationDeletingTx 在组织行删除前同事务完成本领域清理并返回计数字典;
// OrganizationDeletionPreview 只读返回同键计数及受影响的保留实体 (如置为无主的平面与节点).
type DeletionParticipant interface {
	OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, by journal.Actor) (map[string]int64, error)
	OrganizationDeletionPreview(ctx context.Context, orgID int64) (counts map[string]int64, items map[string]any, err error)
}

// 删除与预览共用的组织排除规则谓词.
const orgExclusions = `organization_id = $1`

// Service 为组织与排除规则读写入口, 写操作同事务记流水并在提交后作废排除规则缓存.
type Service struct {
	store        *store
	journal      *journal.Writer
	participants []DeletionParticipant
}

func NewService(db *sql.DB, w *journal.Writer, participants []DeletionParticipant) *Service {
	return &Service{store: newStore(db), journal: w, participants: participants}
}

type OrganizationPatch struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

type DeletionPreview struct {
	Organization Organization     `json:"organization"`
	Counts       map[string]int64 `json:"counts"`
	Items        map[string]any   `json:"items"`
}

func orgEntry(id int64, op journal.Op, by journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: id, Kind: journal.KindOrganization, EntityID: journal.ID(id), Op: op, Actor: by, Detail: detail}
}

// nameConflict 返回 409 并附已有组织 ID, 供幂等重试方直接定位.
func (s *Service) nameConflict(ctx context.Context, key string) error {
	var id int64
	_ = s.store.db.QueryRowContext(ctx, `SELECT id FROM organizations WHERE key = $1`, key).Scan(&id)
	return ConflictError{Msg: ErrNameConflict.Error(), Key: "organization.nameConflict", Args: map[string]any{"id": id}}
}

// Create 新建组织并同事务克隆全局排除规则 (仅记 organization.created, 不为克隆规则逐条记流水).
func (s *Service) Create(ctx context.Context, by journal.Actor, name, description string) (Organization, error) {
	name = strings.TrimSpace(name)
	key := normalizeKey(name)
	if key == "" {
		return Organization{}, ErrNameRequired
	}
	var item Organization
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		item, err = scanOrganization(tx.QueryRowContext(ctx, `
			INSERT INTO organizations (key, name, description) VALUES ($1, $2, $3)
			RETURNING `+organizationCols, key, name, strings.TrimSpace(description)).Scan)
		if err != nil {
			return err
		}
		n, err := cloneGlobalExclusions(ctx, tx, item.ID)
		if err != nil {
			return err
		}
		tx.Record(orgEntry(item.ID, journal.OpCreated, by, map[string]any{"exclusions_cloned": n}))
		return nil
	})
	if pgdb.IsUniqueViolation(err) {
		return Organization{}, s.nameConflict(ctx, key)
	}
	return item, err
}

// Update 按补丁更新组织 (无实质变更不写库不记流水).
func (s *Service) Update(ctx context.Context, by journal.Actor, id int64, p OrganizationPatch) (Organization, error) {
	var key string
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if key = normalizeKey(n); key == "" {
			return Organization{}, ErrNameRequired
		}
		p.Name = &n
	}
	if p.Description != nil {
		d := strings.TrimSpace(*p.Description)
		p.Description = &d
	}
	var item Organization
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := scanOrganization(tx.QueryRowContext(ctx, `SELECT `+organizationCols+` FROM organizations WHERE id = $1 FOR UPDATE`, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		item = cur
		var fields []string
		if p.Name != nil && *p.Name != cur.Name {
			fields = append(fields, "name")
		}
		if p.Description != nil && *p.Description != cur.Description {
			fields = append(fields, "description")
		}
		if len(fields) == 0 {
			return nil
		}
		if p.Name == nil {
			p.Name, key = &cur.Name, cur.Key
		}
		if p.Description == nil {
			p.Description = &cur.Description
		}
		item, err = scanOrganization(tx.QueryRowContext(ctx, `
			UPDATE organizations SET key = $2, name = $3, description = $4 WHERE id = $1
			RETURNING `+organizationCols, id, key, *p.Name, *p.Description).Scan)
		if err != nil {
			return err
		}
		tx.Record(orgEntry(id, journal.OpUpdated, by, map[string]any{"fields": fields}))
		return nil
	})
	if pgdb.IsUniqueViolation(err) {
		return Organization{}, s.nameConflict(ctx, key)
	}
	return item, err
}

// Delete 同事务执行参与方清理与组织删除 (保留全局主机/资产事实), 提交后作废缓存, 运行时与容器清理由领域反应完成.
func (s *Service) Delete(ctx context.Context, by journal.Actor, id int64) error {
	if id <= 0 || id == AuthorWorkspaceID {
		return ErrNotFound
	}
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id = $1 FOR UPDATE`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		counts := map[string]int64{}
		for _, p := range s.participants {
			c, err := p.OrganizationDeletingTx(ctx, tx, id, by)
			if err != nil {
				return err
			}
			maps.Copy(counts, c)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM exclusions WHERE `+orgExclusions, id)
		if err != nil {
			return err
		}
		counts["exclusions"], _ = res.RowsAffected()
		if _, err := tx.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, id); err != nil {
			return err
		}
		tx.Record(orgEntry(id, journal.OpDeleted, by, map[string]any{"name": name, "counts": counts}))
		return nil
	})
	if err != nil {
		return err
	}
	s.store.invalidateExclusions(id)
	return nil
}

func (s *Service) Get(ctx context.Context, id int64) (Organization, error) {
	return s.store.Get(ctx, id)
}

func (s *Service) List(ctx context.Context, query string, limit, offset int) (httpx.Page[Organization], error) {
	var w pgdb.Filter
	if q := strings.TrimSpace(query); q != "" {
		w.Add("(name ILIKE $%[1]d OR key ILIKE $%[1]d)", "%"+likeEscaper.Replace(q)+"%")
	}
	if limit <= 0 {
		limit = 200
	}
	return pgdb.List(ctx, s.store.db, organizationCols, "organizations", w, "id DESC", limit, offset, scanOrganization)
}

func (s *Service) Count(ctx context.Context) (int, error) { return s.store.Count(ctx) }

func (s *Service) Exists(ctx context.Context, id int64) (bool, error) { return s.store.Exists(ctx, id) }

func (s *Service) DeletePreview(ctx context.Context, id int64) (DeletionPreview, error) {
	org, err := s.store.Get(ctx, id)
	if err != nil {
		return DeletionPreview{}, err
	}
	out := DeletionPreview{Organization: org, Counts: map[string]int64{}, Items: map[string]any{}}
	var n int64
	if err := s.store.db.QueryRowContext(ctx, `SELECT count(*) FROM exclusions WHERE `+orgExclusions, id).Scan(&n); err != nil {
		return DeletionPreview{}, err
	}
	out.Counts["exclusions"] = n
	for _, p := range s.participants {
		counts, items, err := p.OrganizationDeletionPreview(ctx, id)
		if err != nil {
			return DeletionPreview{}, fmt.Errorf("preview the deletion of organization %d: %w", id, err)
		}
		maps.Copy(out.Counts, counts)
		maps.Copy(out.Items, items)
	}
	return out, nil
}

func (s *store) Exists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

func (s *Service) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, name FROM organizations WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func (s *Service) WorkspaceIDs(ctx context.Context) ([]int64, error) {
	return s.store.WorkspaceIDs(ctx)
}

// Issued 判断编号是否由本库序列分配过, 供运行时区分已删工作空间与外部工作空间.
func (s *Service) Issued(ctx context.Context, id int64) (bool, error) { return s.store.Issued(ctx, id) }

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, ids)
}
