package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

type row struct {
	OrganizationID int64
	Name           string
	Hops           []Hop
	IsDefault      bool
	Strict         bool
	Expose         bool
	Status         string
	Remark         string
}

func insertTx(ctx context.Context, tx *journal.Tx, r row) (int64, error) {
	raw, err := json.Marshal(r.Hops)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO bridges (organization_id, name, hops, is_default, strict, expose, auth_token, status, remark)
		VALUES ($1, $2, $3::jsonb, $4, $5, $6, $7, $8, $9)
		RETURNING id`,
		r.OrganizationID, r.Name, string(raw), r.IsDefault, r.Strict, r.Expose, newAuthToken(), r.Status, r.Remark).Scan(&id)
	if pgdb.IsUniqueViolation(err) {
		return 0, ConflictError{Msg: fmt.Sprintf("bridge %q already exists in this organization", r.Name), Key: "bridge.nameExists"}
	}
	return id, err
}

func getTx(ctx context.Context, tx *journal.Tx, id int64) (Bridge, error) {
	b, err := scanBridge(tx.QueryRowContext(ctx, `SELECT `+bridgeCols+` FROM bridges b WHERE b.id = $1 AND b.deleted_at IS NULL`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Bridge{}, notFoundf("bridge %d not found", id)
	}
	return b, err
}

func lockTx(ctx context.Context, tx *journal.Tx, id int64) (Bridge, error) {
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM bridges WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id); err != nil {
		return Bridge{}, err
	}
	return getTx(ctx, tx, id)
}

func clearDefaultTx(ctx context.Context, tx *journal.Tx, orgID, exceptID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `
		UPDATE bridges SET is_default = FALSE, generation = generation + 1
		WHERE organization_id = $1 AND id <> $2 AND deleted_at IS NULL AND is_default
		RETURNING id`, orgID, exceptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// updateTx 更新已加锁网桥并递增 generation 供领取时校验路线变化.
func updateTx(ctx context.Context, tx *journal.Tx, cur, next Bridge) error {
	raw, err := json.Marshal(next.Hops)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE bridges SET name = $2, hops = $3::jsonb, is_default = $4, strict = $5, expose = $6,
			status = $7, remark = $8, generation = generation + 1
		WHERE id = $1 AND deleted_at IS NULL`,
		cur.ID, next.Name, string(raw), next.IsDefault, next.Strict, next.Expose, next.Status, next.Remark)
	if pgdb.IsUniqueViolation(err) {
		return ConflictError{Msg: fmt.Sprintf("bridge %q already exists in this organization", next.Name), Key: "bridge.nameExists"}
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return notFoundf("bridge %d not found", cur.ID)
	}
	return nil
}

func sameHops(a, b []Hop) bool {
	x, _ := json.Marshal(cloneHops(a))
	y, _ := json.Marshal(cloneHops(b))
	return string(x) == string(y)
}

func softDeleteTx(ctx context.Context, tx *journal.Tx, id int64) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE bridges SET deleted_at = now(), is_default = FALSE, expose = FALSE, status = 'disabled'
		WHERE id = $1 AND deleted_at IS NULL`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return notFoundf("bridge %d not found", id)
	}
	return nil
}

func uniqueNameTx(ctx context.Context, tx *journal.Tx, orgID int64, preferred string) (string, error) {
	for attempt := 0; attempt < 50; attempt++ {
		cand := preferred
		if attempt > 0 {
			suffix := fmt.Sprintf("-%d", attempt+1)
			cand = strings.TrimRight(preferred[:min(len(preferred), 63-len(suffix))], "-_") + suffix
		}
		var taken bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM bridges WHERE organization_id = $1 AND lower(name) = lower($2) AND deleted_at IS NULL)`,
			orgID, cand).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return cand, nil
		}
	}
	return strings.TrimRight(preferred[:min(len(preferred), 40)], "-_") + "-" + newAuthToken()[4:12], nil
}

func int64s(rows *sql.Rows, err error) ([]int64, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
