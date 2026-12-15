// Package resource 管理结构化身份资源 (resources 表).
// List 与 Get 省略明文 password 与 SecretExtraKeys; 明文读取仅经 Reveal (审计) 或 Secret (进程内探测与拨号).
package resource

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var (
	ErrInvalid  = errors.New("invalid resource input")
	ErrNotFound = errors.New("resource not found")
)

var Kinds = []string{
	"ssh",
	"mysql",
	"postgresql",
	"redis",
	"mongodb",
	"aws",
	"alibaba-cloud",
	"tencent-cloud",
	"s3",
	"openai",
	"anthropic",
	"other",
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

func secretHash(password string) string {
	if password == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(password))
	return hex.EncodeToString(sum[:])
}

// Resource 表示脱敏后的资源元数据 (不含 password 与 SecretExtraKeys, 以 SecretFields 列出已存密钥字段名).
type Resource struct {
	ID               int64          `json:"id"`
	Key              string         `json:"key,omitempty"`
	OrganizationID   int64          `json:"organization_id"`
	HostID           *int64         `json:"host_id,omitempty"`
	NetworkID        *int64         `json:"network_id,omitempty"`
	Kind             string         `json:"kind"`
	Title            string         `json:"title,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	Address          string         `json:"address,omitempty"`
	Username         string         `json:"username,omitempty"`
	Extra            map[string]any `json:"extra,omitempty"`
	Source           string         `json:"source,omitempty"`
	SourceMethod     string         `json:"source_method,omitempty"`
	SourceHostID     *int64         `json:"source_host_id,omitempty"`
	SourceResourceID *int64         `json:"source_resource_id,omitempty"`
	HasSecret        bool           `json:"has_secret"`
	SecretFields     []string       `json:"secret_fields,omitempty"`
	Status           string         `json:"status"`
	Remark           string         `json:"remark,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// SecretValue 包含明文口令及未脱敏 Extra; Fingerprint 用于探针回填时检测并发修改.
type SecretValue struct {
	Resource
	Password    string `json:"password"`
	Fingerprint string `json:"-"`
}

type Filter struct {
	OrganizationID   int64
	HostID           int64
	SourceHostID     int64
	SourceResourceID int64
	IDs              []int64
	Kind             string
	Unlocated        bool // 仅筛选有地址但 network_id 为空的资源
	Status           string
	Query            string
	Limit            int
	Offset           int
	Sort             string
}

type store struct {
	db *sql.DB
}

func newStore(db *sql.DB) *store { return &store{db: db} }

const selectCols = `
	c.id, c.key, c.organization_id, c.host_id, c.network_id, c.kind, c.title, c.summary, c.address, c.username,
	c.extra, c.source, c.source_method, c.source_host_id, c.source_resource_id,
	(c.password <> ''), c.status, c.remark, c.created_at, c.updated_at`

func scanResource(scan func(...any) error) (Resource, error) {
	var c Resource
	var extraRaw []byte
	err := scan(
		&c.ID, &c.Key, &c.OrganizationID, &c.HostID, &c.NetworkID, &c.Kind, &c.Title, &c.Summary, &c.Address, &c.Username,
		&extraRaw, &c.Source, &c.SourceMethod, &c.SourceHostID, &c.SourceResourceID,
		&c.HasSecret, &c.Status, &c.Remark, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return Resource{}, err
	}
	if len(extraRaw) > 0 {
		_ = json.Unmarshal(extraRaw, &c.Extra)
	}
	if len(c.Extra) == 0 {
		c.Extra = nil
	}
	return c, nil
}

func (c Resource) DisplayLabel() string {
	if s := strings.TrimSpace(c.Title); s != "" {
		return s
	}
	if c.Username != "" && c.Address != "" {
		return fmt.Sprintf("%s: %s@%s", c.Kind, c.Username, c.Address)
	}
	if c.Address != "" {
		return fmt.Sprintf("%s: %s", c.Kind, c.Address)
	}
	if c.Username != "" {
		return fmt.Sprintf("%s: %s", c.Kind, c.Username)
	}
	if c.Summary != "" {
		return c.Summary
	}
	return c.Kind
}

func (s *store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM resources WHERE deleted_at IS NULL`).Scan(&n)
	return n, err
}

func (f Filter) where() (pgdb.Filter, error) {
	w := pgdb.Filter{Conds: []string{"c.deleted_at IS NULL"}}
	if f.OrganizationID > 0 {
		w.Add("c.organization_id = $%d", f.OrganizationID)
	}
	if f.HostID > 0 {
		w.Add("c.host_id = $%d", f.HostID)
	}
	if f.SourceHostID > 0 {
		w.Add("c.source_host_id = $%d", f.SourceHostID)
	}
	if f.SourceResourceID > 0 {
		w.Add("c.source_resource_id = $%d", f.SourceResourceID)
	}
	if len(f.IDs) > 0 {
		w.Add("c.id = ANY($%d)", f.IDs)
	}
	if f.Unlocated {
		w.Conds = append(w.Conds, "c.network_id IS NULL", "c.address <> ''")
	}
	if tp := strings.ToLower(strings.TrimSpace(f.Kind)); tp != "" && tp != "all" {
		if !slices.Contains(Kinds, tp) {
			return w, invalidf("unsupported resource kind %q", tp)
		}
		w.Add("c.kind = $%d", tp)
	}
	if st := strings.ToLower(strings.TrimSpace(f.Status)); st != "" && st != "all" {
		if st != "valid" && st != "invalid" {
			return w, invalidf("unsupported status %q", st)
		}
		w.Add("c.status = $%d", st)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		w.Add("(c.title ILIKE $%[1]d OR c.summary ILIKE $%[1]d OR c.address ILIKE $%[1]d OR c.username ILIKE $%[1]d OR c.source ILIKE $%[1]d OR c.source_method ILIKE $%[1]d OR c.remark ILIKE $%[1]d)", pgdb.Contains(q))
	}
	return w, nil
}

func (s *store) List(ctx context.Context, f Filter) (httpx.Page[Resource], error) {
	w, err := f.where()
	if err != nil {
		return httpx.Page[Resource]{}, err
	}
	return pgdb.List(ctx, s.db, selectCols, "resources c", w, pgdb.Order(f.Sort, map[string]string{"updated_at": "c.updated_at"}, "c.id"), f.Limit, f.Offset, scanResource)
}

type Tally struct {
	Kind   string
	Status string
	N      int
}

func (s *store) Tallies(ctx context.Context, f Filter) ([]Tally, error) {
	w, err := f.where()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.kind, c.status, count(*) FROM resources c WHERE `+strings.Join(w.Conds, " AND ")+` GROUP BY 1, 2`, w.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tally{}
	for rows.Next() {
		var t Tally
		if err := rows.Scan(&t.Kind, &t.Status, &t.N); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *store) CountByHostIDs(ctx context.Context, hostIDs []int64) (int, error) {
	if len(hostIDs) == 0 {
		return 0, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*)
		FROM resources
		WHERE deleted_at IS NULL
		  AND (host_id = ANY($1) OR source_host_id = ANY($1))`, hostIDs).Scan(&n)
	return n, err
}
