package bridge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

type store struct {
	db *sql.DB
}

func (s *store) routedResources(ctx context.Context, organizationID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT resource_id FROM resource_routes WHERE $1 = 0 OR organization_id = $1 ORDER BY resource_id`, organizationID)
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

// resourceRoutesRaw 返回含原始代理口令的覆盖点链, 对外输出前须经 RedactHops 脱敏.
func (s *store) resourceRoutesRaw(ctx context.Context, ids []int64) (map[int64][]Hop, error) {
	out := map[int64][]Hop{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT resource_id, hops FROM resource_routes WHERE resource_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var hops []Hop
		if err := json.Unmarshal(raw, &hops); err != nil {
			return nil, fmt.Errorf("read the route of resource %d: %w", id, err)
		}
		if len(hops) > 0 {
			out[id] = hops
		}
	}
	return out, rows.Err()
}

func newStore(db *sql.DB) *store { return &store{db: db} }

const bridgeCols = `
	b.id, b.organization_id, b.name, b.hops,
	b.is_default, b.strict, b.expose, b.auth_token, b.generation, b.status,
	b.remark, b.created_at, b.updated_at`

func scanBridge(scan func(...any) error) (Bridge, error) {
	var b Bridge
	var hopsRaw []byte
	err := scan(
		&b.ID, &b.OrganizationID, &b.Name, &hopsRaw,
		&b.IsDefault, &b.Strict, &b.Expose, &b.authToken, &b.Generation, &b.Status,
		&b.Remark, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		return Bridge{}, err
	}
	if len(hopsRaw) > 0 {
		_ = json.Unmarshal(hopsRaw, &b.Hops)
	}
	if b.Hops == nil {
		b.Hops = []Hop{}
	}
	b.GatewayUser = b.ExternalUser()
	b.CreatedAt = b.CreatedAt.UTC()
	b.UpdatedAt = b.UpdatedAt.UTC()
	return b, nil
}

func newAuthToken() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	return "ocb_" + hex.EncodeToString(buf[:])
}

// GetRaw returns unredacted proxy URLs and auth_token for internal dialing and gateway auth.
func (s *store) GetRaw(ctx context.Context, id int64) (Bridge, error) {
	b, err := scanBridge(s.db.QueryRowContext(ctx, `
		SELECT `+bridgeCols+`
		FROM bridges b
		WHERE b.id = $1 AND b.deleted_at IS NULL`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Bridge{}, notFoundf("bridge %d not found", id)
	}
	return b, err
}

func (s *store) GetByNameRaw(ctx context.Context, orgID int64, name string) (Bridge, error) {
	b, err := scanBridge(s.db.QueryRowContext(ctx, `
		SELECT `+bridgeCols+`
		FROM bridges b
		WHERE b.organization_id = $1 AND lower(b.name) = lower($2) AND b.deleted_at IS NULL`,
		orgID, strings.TrimSpace(name)).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Bridge{}, notFoundf("bridge %q not found", name)
	}
	return b, err
}

func (s *store) Active(ctx context.Context, orgID int64) ([]Bridge, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+bridgeCols+`
		FROM bridges b
		WHERE b.deleted_at IS NULL AND b.status = $1 AND ($2 = 0 OR b.organization_id IN ($2, 0))
		ORDER BY b.id`, StatusActive, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bridge{}
	for rows.Next() {
		b, err := scanBridge(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// List returns raw paginated bridges; callers must redact hops before exposing them.
func (s *store) List(ctx context.Context, f Filter) (httpx.Page[Bridge], error) {
	w := pgdb.Filter{Conds: []string{"b.deleted_at IS NULL"}}
	switch {
	case f.GlobalOnly:
		w.Conds = append(w.Conds, "b.organization_id = 0")
	case f.OrganizationID > 0 && f.IncludeGlobal:
		w.Add("b.organization_id IN ($%d, 0)", f.OrganizationID)
	case f.OrganizationID > 0:
		w.Add("b.organization_id = $%d", f.OrganizationID)
	}
	if st := strings.ToLower(strings.TrimSpace(f.Status)); st != "" && st != "all" {
		w.Add("b.status = $%d", st)
	}
	if f.Expose != nil {
		w.Add("b.expose = $%d", *f.Expose)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		w.Add("(b.name ILIKE $%[1]d OR b.remark ILIKE $%[1]d)", "%"+likeEscaper.Replace(q)+"%")
	}
	return pgdb.List(ctx, s.db, bridgeCols, "bridges b", w, pgdb.Order(f.Sort, map[string]string{
		"name":       "b.name",
		"updated_at": "b.updated_at",
		"created_at": "b.created_at",
	}, "b.id"), f.Limit, f.Offset, scanBridge)
}

// preserveMaskedProxySecrets keeps an existing proxy hop's password if the caller submitted the redacted "*****" placeholder.
func preserveMaskedProxySecrets(oldHops, newHops []Hop) []Hop {
	out := cloneHops(newHops)
	for i := range out {
		if out[i].Kind != HopProxy || out[i].ProxyURL == "" {
			continue
		}
		nu, err := url.Parse(out[i].ProxyURL)
		if err != nil || nu.User == nil {
			continue
		}
		pass, hasPass := nu.User.Password()
		if !hasPass || pass != "*****" {
			continue
		}
		for _, oh := range oldHops {
			if oh.Kind != HopProxy || oh.ProxyURL == "" {
				continue
			}
			ou, oerr := url.Parse(oh.ProxyURL)
			if oerr != nil || ou.User == nil {
				continue
			}
			if strings.EqualFold(ou.Scheme, nu.Scheme) && strings.EqualFold(ou.Host, nu.Host) && ou.User.Username() == nu.User.Username() {
				if op, ok := ou.User.Password(); ok {
					nu.User = url.UserPassword(nu.User.Username(), op)
					out[i].ProxyURL = nu.String()
					break
				}
			}
		}
	}
	return out
}

func (s *store) Counts(ctx context.Context) (active int64, exposed int64, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT
			count(*) FILTER (WHERE status = 'active'),
			count(*) FILTER (WHERE status = 'active' AND expose)
		FROM bridges
		WHERE deleted_at IS NULL`).Scan(&active, &exposed)
	return active, exposed, err
}
