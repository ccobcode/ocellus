package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

const (
	PublicNetworkID  int64 = 1
	PublicNetworkKey       = "public"

	NetworkKindPublic  = "public"
	NetworkKindLocal   = "local"
	NetworkKindPrivate = "private"
)

var privateSlugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// Network 表示独立路由平面: public (id=1) 全局唯一, private 可归属单个组织或无主, local 归属宿主机.
type Network struct {
	ID             int64     `json:"id"`
	Key            string    `json:"key"`
	Kind           string    `json:"kind"`
	Name           string    `json:"name"`
	OrganizationID *int64    `json:"organization_id,omitempty"`
	OwnerHostID    *int64    `json:"owner_host_id,omitempty"`
	OwnerHost      string    `json:"owner_host,omitempty"`
	CIDR           string    `json:"cidr,omitempty"`
	Remark         string    `json:"remark,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type HostNetwork struct {
	HostID         int64     `json:"host_id"`
	Host           string    `json:"host,omitempty"`
	HostNetworkID  int64     `json:"host_network_id,omitempty"`
	NetworkID      int64     `json:"network_id"`
	NetworkKey     string    `json:"network_key"`
	Kind           string    `json:"kind"`
	Name           string    `json:"name"`
	OrganizationID *int64    `json:"organization_id,omitempty"`
	LocalIP        string    `json:"local_ip,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// NetworkFilter 筛选网络平面; OrganizationID > 0 时按 visibleToOrganization 返回可见平面.
type NetworkFilter struct {
	OrganizationID int64
	Kind           string
	Query          string
	IDs            []int64
	// Owner 为 ownerless 时仅列无主私网平面.
	Owner  string
	Limit  int
	Offset int
	// Sort 为台账排序 (updated_at, 前缀 - 倒序); 缺省为全局公网, 私网, 其余, 各自新建的在前.
	Sort string
}

type NetworkCreateInput struct {
	OrganizationID int64  `json:"organization_id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	CIDR           string `json:"cidr"`
	Remark         string `json:"remark"`
}

const networkSelectCols = `
	n.id, n.key, n.kind, n.name, n.organization_id, n.owner_host_id,
	COALESCE((SELECT oh.key FROM hosts oh WHERE oh.id = n.owner_host_id), ''),
	n.cidr, n.remark, n.created_at, n.updated_at`

func scanNetwork(scan func(...any) error) (Network, error) {
	var n Network
	err := scan(
		&n.ID, &n.Key, &n.Kind, &n.Name, &n.OrganizationID, &n.OwnerHostID,
		&n.OwnerHost, &n.CIDR, &n.Remark, &n.CreatedAt, &n.UpdatedAt,
	)
	return n, err
}

func normalizeCIDR(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return "", invalidf("cidr %q is not a valid CIDR prefix", raw)
	}
	return p.Masked().String(), nil
}

// ListNetworks 按 public, private, local 顺序及 id 倒序返回网络平面.
func (s *store) ListNetworks(ctx context.Context, f NetworkFilter) ([]Network, error) {
	var conds []string
	args := []any{}
	if f.OrganizationID > 0 {
		args = append(args, f.OrganizationID)
		conds = append(conds, fmt.Sprintf(visibleToOrganization, len(args)))
	}
	if k := strings.ToLower(strings.TrimSpace(f.Kind)); k != "" && k != "all" {
		if k != NetworkKindPublic && k != NetworkKindLocal && k != NetworkKindPrivate {
			return nil, invalidf("network kind %q is not public, local or private", f.Kind)
		}
		args = append(args, k)
		conds = append(conds, fmt.Sprintf("n.kind = $%d", len(args)))
	}
	var hits []string
	for _, word := range pgdb.Words(f.Query) {
		args = append(args, pgdb.Contains(word))
		hits = append(hits, fmt.Sprintf("(n.key ILIKE $%[1]d OR n.name ILIKE $%[1]d OR n.cidr ILIKE $%[1]d)", len(args)))
	}
	if len(hits) > 0 {
		conds = append(conds, pgdb.AnyOf(hits))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+networkSelectCols+`
		FROM networks n
		`+where+`
		ORDER BY `+pgdb.ByHits(hits, "n.id = 1 DESC, n.kind = 'private' DESC, n.id DESC")+`
		LIMIT NULLIF($`+fmt.Sprint(len(args))+`, 0)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Network{}
	for rows.Next() {
		item, err := scanNetwork(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// NetworkHostCounts 统计各平面主机数; organizationID > 0 时 public 平面仅统计该组织成员主机.
func (s *store) NetworkHostCounts(ctx context.Context, organizationID int64, networkIDs []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(networkIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT h.network_id, count(*)
		FROM hosts h
		WHERE h.network_id = ANY($1)
		  AND ($2 = 0 OR h.network_id <> $3
		       OR EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $2 AND oh.host_id = h.id))
		GROUP BY h.network_id`, networkIDs, organizationID, PublicNetworkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func (s *store) GetNetwork(ctx context.Context, id int64) (Network, error) {
	n, err := scanNetwork(s.db.QueryRowContext(ctx, `
		SELECT `+networkSelectCols+`
		FROM networks n
		WHERE n.id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Network{}, notFoundf("network %d not found", id)
	}
	return n, err
}

func (s *store) NetworkByKey(ctx context.Context, key string) (Network, error) {
	n, err := scanNetwork(s.db.QueryRowContext(ctx, `
		SELECT `+networkSelectCols+`
		FROM networks n
		WHERE n.key = $1`, strings.TrimSpace(key)).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Network{}, notFoundf("network %q not found", key)
	}
	return n, err
}

func (s *store) HostNetworksOf(ctx context.Context, hostID int64) ([]HostNetwork, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT hn.host_id, h.key, h.network_id, hn.network_id, n.key, n.kind, n.name, n.organization_id, COALESCE(host(hn.local_ip), ''), hn.created_at, hn.updated_at
		FROM host_networks hn
		JOIN hosts h ON h.id = hn.host_id
		JOIN networks n ON n.id = hn.network_id
		WHERE hn.host_id = $1
		ORDER BY hn.network_id`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostNetwork{}
	for rows.Next() {
		var item HostNetwork
		if err := rows.Scan(&item.HostID, &item.Host, &item.HostNetworkID, &item.NetworkID, &item.NetworkKey, &item.Kind, &item.Name, &item.OrganizationID, &item.LocalIP, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *store) LocalNetworkOfHost(ctx context.Context, ownerHostID int64) (*Network, error) {
	if ownerHostID <= 0 {
		return nil, nil
	}
	n, err := scanNetwork(s.db.QueryRowContext(ctx, `
		SELECT `+networkSelectCols+`
		FROM networks n
		WHERE n.kind = 'local' AND n.owner_host_id = $1
		ORDER BY n.id
		LIMIT 1`, ownerHostID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (s *store) HostPlanes(ctx context.Context, hostIDs []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	if len(hostIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT h.id, p.network_id
		FROM hosts h
		JOIN LATERAL (
			SELECT h.network_id AS network_id
			UNION SELECT hn.network_id FROM host_networks hn WHERE hn.host_id = h.id
			UNION SELECT n.id FROM networks n WHERE n.kind = 'local' AND n.owner_host_id = h.id
		) p ON true
		WHERE h.id = ANY($1)
		ORDER BY h.id, p.network_id`, hostIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var host, plane int64
		if err := rows.Scan(&host, &plane); err != nil {
			return nil, err
		}
		out[host] = append(out[host], plane)
	}
	return out, rows.Err()
}

func (s *store) MultiPlaneHostIDs(ctx context.Context, networkIDs []int64) ([]int64, error) {
	if len(networkIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT host_id FROM host_networks WHERE network_id = ANY($1) ORDER BY host_id`, networkIDs)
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

// FindHostsAcrossNetworks 在公网及组织私网内按裸地址查找候选主机, 公网排最前.
func (s *store) FindHostsAcrossNetworks(ctx context.Context, organizationID int64, rawAddr string) ([]Host, error) {
	return findHostsAcrossNetworks(ctx, s.db, organizationID, rawAddr)
}

func findHostsAcrossNetworks(ctx context.Context, q dbtx, organizationID int64, rawAddr string) ([]Host, error) {
	_, addr, isIP, err := SplitHostKey(rawAddr)
	if err != nil || addr == "" {
		return []Host{}, nil
	}
	cond := `h.domain = $2`
	if isIP {
		cond = `h.ip = $2::inet`
	}
	rows, err := q.QueryContext(ctx, `
		SELECT `+hostCols+`
		FROM hosts h
		JOIN networks n ON n.id = h.network_id
		WHERE (n.kind = 'public' OR ($1 > 0 AND n.organization_id = $1 AND n.kind = 'private'))
		  AND `+cond+`
		ORDER BY n.id = 1 DESC, n.id`, organizationID, addr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Host{}
	for rows.Next() {
		var h Host
		if err := scanHost(rows.Scan, &h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

type KeyRewrite struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type MergeConflictHost struct {
	SourceHostID int64  `json:"source_host_id"`
	TargetHostID int64  `json:"target_host_id"`
	Address      string `json:"address"`
	SourceAssets int64  `json:"source_assets"`
	TargetAssets int64  `json:"target_assets"`
}

type NetworkMergePreview struct {
	Source           Network             `json:"source"`
	Target           Network             `json:"target"`
	DirectMoveCount  int                 `json:"direct_move_count"`
	RewriteExamples  []KeyRewrite        `json:"rewrite_examples"`
	Conflicts        []MergeConflictHost `json:"conflicts"`
	SourceHostIDs    []int64             `json:"-"`
	ResourcesRebound int                 `json:"resources_rebound"`
}

func (s *store) previewMerge(ctx context.Context, src, dst Network) (NetworkMergePreview, error) {
	sourceNetworkID, targetNetworkID := src.ID, dst.ID
	out := NetworkMergePreview{
		Source:          src,
		Target:          dst,
		RewriteExamples: []KeyRewrite{},
		Conflicts:       []MergeConflictHost{},
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT sh.id, sh.key, COALESCE(host(sh.ip), sh.domain, ''),
			COALESCE(th.id, 0),
			(SELECT count(*) FROM endpoints e WHERE e.host_id = sh.id) +
				(SELECT count(*) FROM sites w WHERE w.host_id = sh.id),
			CASE WHEN th.id IS NULL THEN 0 ELSE
				(SELECT count(*) FROM endpoints e WHERE e.host_id = th.id) +
				(SELECT count(*) FROM sites w WHERE w.host_id = th.id)
			END
		FROM hosts sh
		LEFT JOIN hosts th ON th.network_id = $2
			AND ((sh.ip IS NOT NULL AND th.ip = sh.ip) OR (sh.domain IS NOT NULL AND th.domain = sh.domain))
		WHERE sh.network_id = $1
		ORDER BY sh.id`, sourceNetworkID, targetNetworkID)
	if err != nil {
		return NetworkMergePreview{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var shID, thID, sAssets, tAssets int64
		var shKey, addr string
		if err := rows.Scan(&shID, &shKey, &addr, &thID, &sAssets, &tAssets); err != nil {
			return NetworkMergePreview{}, err
		}
		out.SourceHostIDs = append(out.SourceHostIDs, shID)
		if thID > 0 {
			out.Conflicts = append(out.Conflicts, MergeConflictHost{
				SourceHostID: shID,
				TargetHostID: thID,
				Address:      addr,
				SourceAssets: sAssets,
				TargetAssets: tAssets,
			})
		} else {
			out.DirectMoveCount++
			if len(out.RewriteExamples) < 5 && addr != "" {
				out.RewriteExamples = append(out.RewriteExamples, KeyRewrite{
					From: shKey,
					To:   dst.Key + "/" + addr,
				})
			}
		}
	}
	return out, rows.Err()
}
