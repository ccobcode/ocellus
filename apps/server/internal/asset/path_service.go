package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// UpsertPath 按键幂等写入组织路径, 返回路径与是否新建. host 仅作文本记录, 跳过入组织闸门; 空的 description 与 remark 保持原值, 字段无变化时跳过落库与流水.
func (s *Service) UpsertPath(ctx context.Context, by journal.Actor, in PathInput) (Path, bool, error) {
	if in.OrganizationID == nil || *in.OrganizationID <= 0 {
		return Path{}, false, InvalidError{Msg: "a path belongs to an organization: organization_id is required", Key: "path.organizationRequired"}
	}
	org := *in.OrganizationID
	host, port, method, cleanPath, err := normalizePathInput(in)
	if err != nil {
		return Path{}, false, err
	}
	key := fmt.Sprintf("%d:%s:%d:%s:%s", org, host, port, method, cleanPath)
	desc, remark := strings.TrimSpace(in.Description), strings.TrimSpace(in.Remark)
	var p Path
	var created bool
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "path:"+key); err != nil {
			return err
		}
		cur, err := scanPath(tx.QueryRowContext(ctx, `SELECT `+pathCols+` FROM paths WHERE key = $1`, key).Scan)
		live := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var fields []string
		if live {
			if desc != "" && desc != cur.Description {
				fields = append(fields, "description")
			}
			if remark != "" && remark != cur.Remark {
				fields = append(fields, "remark")
			}
			if len(fields) == 0 {
				p = cur
				return nil
			}
		}
		p, err = scanPath(tx.QueryRowContext(ctx, `
			INSERT INTO paths (key, organization_id, host, port, method, path, description, remark)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (key) DO UPDATE SET
				description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE paths.description END,
				remark = CASE WHEN EXCLUDED.remark <> '' THEN EXCLUDED.remark ELSE paths.remark END
			RETURNING `+pathCols, key, org, host, port, method, cleanPath, desc, remark).Scan)
		if foreignKeyViolation(err, "paths_organization_id_fkey") {
			return organizationNotFound(org)
		}
		if err != nil {
			return err
		}
		if !live {
			created = true
			tx.Record(entry(org, journal.KindPath, p.ID, journal.OpCreated, by, map[string]any{"key": key}))
			return nil
		}
		tx.Record(entry(org, journal.KindPath, p.ID, journal.OpUpdated, by, map[string]any{"fields": fields}))
		return nil
	})
	return p, created, err
}

func (s *Service) DeletePath(ctx context.Context, by journal.Actor, id int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var key string
		var org sql.NullInt64
		err := tx.QueryRowContext(ctx, `DELETE FROM paths WHERE id = $1 RETURNING key, organization_id`, id).Scan(&key, &org)
		if errors.Is(err, sql.ErrNoRows) {
			return NotFoundError{Msg: fmt.Sprintf("path %d not found", id), Key: "path.notFound", Args: map[string]any{"id": id}}
		}
		if err != nil {
			return err
		}
		tx.Record(entry(org.Int64, journal.KindPath, id, journal.OpDeleted, by, map[string]any{"key": key}))
		return nil
	})
}

func (s *Service) SearchPaths(ctx context.Context, f PathFilter) (httpx.Page[Path], error) {
	return s.store.ListPaths(ctx, f)
}

// GetPath 读取单条路径; orgID > 0 时限制路径属于该组织, 否则返回 NotFoundError.
func (s *Service) GetPath(ctx context.Context, id, orgID int64) (Path, error) {
	p, err := s.store.GetPath(ctx, id)
	if err != nil {
		return Path{}, err
	}
	if orgID > 0 && (p.OrganizationID == nil || *p.OrganizationID != orgID) {
		return Path{}, NotFoundError{Msg: fmt.Sprintf("path %d not found", id), Key: "path.notFound", Args: map[string]any{"id": id}}
	}
	return p, nil
}
