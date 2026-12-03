package browser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

type store struct {
	db *sql.DB
}

func newStore(db *sql.DB) *store { return &store{db: db} }

const sessionCols = `id, key, organization_id, name, origin, bridge_id, context_options, cookie_names, current_url, active_tab_id, ttl_sec, last_active_at, expires_at, status, lease_holder, lease_expires_at, remark, created_at, updated_at`

const leaseLive = `(lease_holder <> '' AND lease_expires_at > now())`

func scanSession(scan func(dest ...any) error) (Session, error) {
	var s Session
	var ctxOptsRaw []byte
	var cookiesRaw []byte
	var expires, leaseExpires sql.NullTime
	var bridgeID sql.NullInt64
	err := scan(
		&s.ID,
		&s.Key,
		&s.OrganizationID,
		&s.Name,
		&s.Origin,
		&bridgeID,
		&ctxOptsRaw,
		&cookiesRaw,
		&s.CurrentURL,
		&s.ActiveTabID,
		&s.TTLSec,
		&s.LastActiveAt,
		&expires,
		&s.Status,
		&s.LeaseHolder,
		&leaseExpires,
		&s.Remark,
		&s.CreatedAt,
		&s.UpdatedAt,
	)
	if err != nil {
		return Session{}, err
	}
	s.BridgeID = bridgeID.Int64
	s.LastActiveAt = s.LastActiveAt.UTC()
	s.CreatedAt = s.CreatedAt.UTC()
	s.UpdatedAt = s.UpdatedAt.UTC()
	if expires.Valid {
		t := expires.Time.UTC()
		s.ExpiresAt = &t
	}
	s.Controller = ControllerSession
	if s.LeaseHolder != "" && leaseExpires.Valid && leaseExpires.Time.After(time.Now()) {
		t := leaseExpires.Time.UTC()
		s.Controller, s.LeaseExpiresAt = ControllerOperator, &t
	} else {
		s.LeaseHolder = ""
	}
	if len(ctxOptsRaw) > 0 {
		_ = json.Unmarshal(ctxOptsRaw, &s.ContextOptions)
	}
	if len(cookiesRaw) > 0 {
		_ = json.Unmarshal(cookiesRaw, &s.CookieNames)
	}
	if s.CookieNames == nil {
		s.CookieNames = []string{}
	}
	return s, nil
}

// errNameTaken 表示同名活会话唯一索引冲突, 调用方据此转为复用.
var errNameTaken = errors.New("browser session name is already live")

func sessionKey(orgID int64, name string) string {
	if name == "" {
		return ""
	}
	return fmt.Sprintf("%d:%s", orgID, strings.ToLower(name))
}

func (s *store) FindLiveByName(ctx context.Context, orgID int64, name string) (Session, bool, error) {
	name = strings.TrimSpace(name)
	if orgID <= 0 || name == "" {
		return Session{}, false, nil
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT `+sessionCols+`
		FROM browser_sessions
		WHERE key = $1 AND status IN ('active', 'hibernated')
		ORDER BY id
		LIMIT 1`, sessionKey(orgID, name))
	sess, err := scanSession(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	return sess, true, nil
}

func (s *store) Get(ctx context.Context, id int64) (Session, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+sessionCols+`
		FROM browser_sessions
		WHERE id = $1`, id)
	sess, err := scanSession(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sess, err
}

func (s *store) List(ctx context.Context, f Filter) (httpx.Page[Session], error) {
	var fl pgdb.Filter
	if f.OrganizationID > 0 {
		fl.Add("organization_id = $%d", f.OrganizationID)
	}
	if origin := strings.TrimSpace(f.Origin); origin != "" {
		fl.Add("origin = $%d", origin)
	}
	if status := strings.TrimSpace(f.Status); status != "" {
		if !ValidStatus(status) {
			return httpx.Page[Session]{}, invalidf("unsupported status %q", status)
		}
		fl.Add("status = $%d", status)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		fl.Add("(name ILIKE $%[1]d OR origin ILIKE $%[1]d OR current_url ILIKE $%[1]d)", "%"+likeEscaper.Replace(q)+"%")
	}
	return pgdb.List(ctx, s.db, sessionCols, "browser_sessions", fl, "last_active_at DESC, id DESC", f.Limit, f.Offset, scanSession)
}

type Runtime struct {
	CurrentURL  string
	ActiveTabID string
	CookieNames []string
}

const claimExpiredSQL = `
		UPDATE browser_sessions
		SET status = 'hibernated', expires_at = NULL, lease_holder = '', lease_expires_at = NULL
		WHERE status = 'active' AND expires_at < now() AND NOT ` + leaseLive + `
		RETURNING ` + sessionCols

const hibernateDroppedSQL = `
		UPDATE browser_sessions
		SET status = 'hibernated', expires_at = NULL, lease_holder = '', lease_expires_at = NULL
		WHERE status = 'active' AND id <> ALL($1) AND organization_id <> ALL($2) AND last_active_at < $3
		RETURNING ` + sessionCols

func (s *store) CountActive(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM browser_sessions WHERE status = 'active'`).Scan(&n)
	return n, err
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

func (s *store) ActiveIDs(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id FROM browser_sessions
		WHERE id = ANY($1) AND organization_id = $2 AND status = 'active'`, nonNil(ids), orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]bool, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func querySessionsOn(ctx context.Context, q querier, query string, args ...any) ([]Session, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *store) SaveState(ctx context.Context, sessionID int64, raw json.RawMessage) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO browser_session_states (browser_session_id, storage_state)
		VALUES ($1, $2::jsonb)
		ON CONFLICT (browser_session_id) DO UPDATE SET storage_state = EXCLUDED.storage_state`,
		sessionID, string(raw),
	)
	return err
}

func (s *store) LoadState(ctx context.Context, sessionID int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT storage_state FROM browser_session_states WHERE browser_session_id = $1`, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
