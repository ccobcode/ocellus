package browser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

func (s *store) insertTx(ctx context.Context, tx *journal.Tx, in OpenInput, bridgeID int64) (Session, error) {
	opts, err := json.Marshal(in.ContextOptions)
	if err != nil {
		return Session{}, err
	}
	var bridge any
	if bridgeID > 0 {
		bridge = bridgeID
	}
	sess, err := scanSession(tx.QueryRowContext(ctx, `
		INSERT INTO browser_sessions (
			key, organization_id, name, origin, bridge_id, context_options, cookie_names, current_url, ttl_sec, last_active_at, expires_at, status, remark
		) VALUES ($1, $2, $3, $4, $5, $6::jsonb, '[]'::jsonb, $4, $7::int, now(), now() + $7::int * interval '1 second', 'active', $8)
		RETURNING `+sessionCols,
		sessionKey(in.OrganizationID, in.Name), in.OrganizationID, in.Name, in.Origin, bridge, string(opts), in.TTLSec, in.Remark,
	).Scan)
	if pgdb.IsUniqueViolation(err) {
		return Session{}, errNameTaken
	}
	return sess, err
}

func (s *store) getForUpdate(ctx context.Context, tx *journal.Tx, id int64) (Session, error) {
	sess, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM browser_sessions WHERE id = $1 FOR UPDATE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sess, err
}

func (s *store) saveStateTx(ctx context.Context, tx *journal.Tx, id int64, raw json.RawMessage) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO browser_session_states (browser_session_id, storage_state)
		VALUES ($1, $2::jsonb)
		ON CONFLICT (browser_session_id) DO UPDATE SET storage_state = EXCLUDED.storage_state`,
		id, string(raw))
	return err
}

func (s *store) flipTx(ctx context.Context, tx *journal.Tx, id int64, set string, from ...string) (Session, bool, error) {
	sess, err := scanSession(tx.QueryRowContext(ctx, `
		UPDATE browser_sessions SET `+set+`
		WHERE id = $1 AND status = ANY($2)
		RETURNING `+sessionCols, id, from).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	return sess, err == nil, err
}

const (
	setActive     = `status = 'active', last_active_at = now(), expires_at = now() + make_interval(secs => ttl_sec)`
	setHibernated = `status = 'hibernated', expires_at = NULL, lease_holder = '', lease_expires_at = NULL`
	setClosed     = `status = 'closed', current_url = '', active_tab_id = '', cookie_names = '[]'::jsonb, expires_at = NULL,
		last_active_at = now(), lease_holder = '', lease_expires_at = NULL`
)

func (s *store) closeTx(ctx context.Context, tx *journal.Tx, id int64) (Session, bool, error) {
	sess, ok, err := s.flipTx(ctx, tx, id, setClosed, StatusActive, StatusHibernated)
	if err != nil || !ok {
		return sess, ok, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM browser_session_states WHERE browser_session_id = $1`, id)
	return sess, err == nil, err
}

func (s *store) syncTx(ctx context.Context, tx *journal.Tx, id int64, rt Runtime, opts *ContextOptions, touch bool) (Session, error) {
	var names, optsRaw any
	if rt.CookieNames != nil {
		raw, err := json.Marshal(dedupStrings(rt.CookieNames))
		if err != nil {
			return Session{}, err
		}
		names = string(raw)
	}
	if opts != nil {
		raw, err := json.Marshal(*opts)
		if err != nil {
			return Session{}, err
		}
		optsRaw = string(raw)
	}
	return scanSession(tx.QueryRowContext(ctx, `
		UPDATE browser_sessions
		SET current_url = CASE WHEN $2 <> '' THEN $2 ELSE current_url END,
		    active_tab_id = CASE WHEN $3 <> '' THEN $3 ELSE active_tab_id END,
		    cookie_names = COALESCE($4::jsonb, cookie_names),
		    context_options = COALESCE($5::jsonb, context_options),
		    last_active_at = CASE WHEN $6 AND status = 'active' THEN now() ELSE last_active_at END,
		    expires_at = CASE WHEN $6 AND status = 'active' THEN now() + make_interval(secs => ttl_sec) ELSE expires_at END
		WHERE id = $1 AND status <> 'closed'
		RETURNING `+sessionCols,
		id, strings.TrimSpace(rt.CurrentURL), strings.TrimSpace(rt.ActiveTabID), names, optsRaw, touch).Scan)
}

func (s *store) leaseTx(ctx context.Context, tx *journal.Tx, id int64, holder string, ttl time.Duration) (Session, error) {
	return scanSession(tx.QueryRowContext(ctx, `
		UPDATE browser_sessions
		SET lease_holder = $2, lease_expires_at = now() + make_interval(secs => $3),
		    last_active_at = now(), expires_at = now() + make_interval(secs => ttl_sec)
		WHERE id = $1
		RETURNING `+sessionCols, id, holder, ttl.Seconds()).Scan)
}

func (s *store) releaseTx(ctx context.Context, tx *journal.Tx, id int64, holder string) (Session, bool, error) {
	sess, err := scanSession(tx.QueryRowContext(ctx, `
		UPDATE browser_sessions SET lease_holder = '', lease_expires_at = NULL
		WHERE id = $1 AND lease_holder = $2
		RETURNING `+sessionCols, id, holder).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	return sess, err == nil, err
}
