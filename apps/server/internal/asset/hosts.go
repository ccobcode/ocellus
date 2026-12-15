package asset

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	rowRelationLimit    = 20
	detailRelationLimit = 200
)

// publicAddress 拒绝公网平面上的本机作用域地址 (回环, 链路本地, 云元数据, localhost), 要求登记至宿主机局部平面.
func publicAddress(addr string, isIP bool) error {
	if !isIP {
		if dialer.HostScopedName(addr) {
			return invalidf("%s names a machine itself: register it in the local plane of its host, as local:host:<host id>/%s", addr, addr)
		}
		return nil
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return nil
	}
	if kind := dialer.HostScoped(ip); kind != "" {
		return invalidf("%s is a %s that only means something on one host: register it in the local plane of that host, as local:host:<host id>/%s", ip, kind, ip)
	}
	return nil
}

type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const hostCols = `h.id, h.network_id, COALESCE((SELECT nn.key FROM networks nn WHERE nn.id = h.network_id), 'public'),
	h.key, h.kind, COALESCE(host(h.ip), ''), COALESCE(h.domain, ''),
	h.source_method, h.source_host_id, COALESCE((SELECT sh.key FROM hosts sh WHERE sh.id = h.source_host_id), ''), h.source_survey_id,
	h.asn, COALESCE(h.asn_name, ''), COALESCE(h.country, ''), COALESCE(h.os, ''), COALESCE(h.cdn_kind, ''), COALESCE(h.cdn, ''),
	h.scanned_at, h.probed_at, h.created_at, h.updated_at`

func scanHost(scan func(...any) error, h *Host, extra ...any) error {
	return scan(append([]any{
		&h.ID, &h.NetworkID, &h.NetworkKey, &h.Key, &h.Kind, &h.IP, &h.Domain,
		&h.SourceMethod, &h.SourceHostID, &h.SourceHost, &h.SourceSurveyID,
		&h.ASN, &h.ASNName, &h.Country, &h.OS, &h.CDNKind, &h.CDN,
		&h.ScannedAt, &h.ProbedAt, &h.CreatedAt, &h.UpdatedAt,
	}, extra...)...)
}

func registerHostTx(ctx context.Context, q dbtx, cdnFn func(netip.Addr) (string, string), networkID int64, addrStr string, isIP bool, method string, srcHostID, srcSurveyID int64) (Host, bool, error) {
	networkID = max(networkID, PublicNetworkID)
	if networkID == PublicNetworkID {
		if err := publicAddress(addrStr, isIP); err != nil {
			return Host{}, false, err
		}
	}
	method = ScrubNUL(strings.TrimSpace(method))
	var srcHost, srcSurvey sql.NullInt64
	if srcHostID > 0 {
		srcHost = sql.NullInt64{Int64: srcHostID, Valid: true}
	}
	if srcSurveyID > 0 {
		srcSurvey = sql.NullInt64{Int64: srcSurveyID, Valid: true}
	}
	var insertedID int64
	var err error
	if isIP {
		addr, perr := netip.ParseAddr(addrStr)
		if perr != nil {
			return Host{}, false, invalidf("%q is not a valid IP address", addrStr)
		}
		var kind, provider string
		if networkID == PublicNetworkID && cdnFn != nil {
			kind, provider = cdnFn(addr)
		}
		err = q.QueryRowContext(ctx, `
			INSERT INTO hosts (network_id, ip, cdn_kind, cdn, source_method, source_host_id, source_survey_id)
			VALUES ($1, $2::inet, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7)
			ON CONFLICT (network_id, ip) DO NOTHING
			RETURNING id`, networkID, addrStr, kind, provider, method, srcHost, srcSurvey).Scan(&insertedID)
	} else {
		err = q.QueryRowContext(ctx, `
			INSERT INTO hosts (network_id, domain, source_method, source_host_id, source_survey_id)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (network_id, domain) DO NOTHING
			RETURNING id`, networkID, addrStr, method, srcHost, srcSurvey).Scan(&insertedID)
	}
	created := true
	if errors.Is(err, sql.ErrNoRows) {
		created = false
		err = nil
	}
	if err != nil {
		return Host{}, false, err
	}
	var h Host
	if isIP {
		err = scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.network_id = $1 AND h.ip = $2::inet`, networkID, addrStr).Scan, &h)
	} else {
		err = scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.network_id = $1 AND h.domain = $2`, networkID, addrStr).Scan, &h)
	}
	return h, created, err
}

func (s *store) HostByKey(ctx context.Context, raw string) (Host, error) {
	netKey, addr, _, err := SplitHostKey(raw)
	if err != nil {
		return Host{}, err
	}
	key := addr
	if netKey != "" {
		key = netKey + "/" + addr
	}
	var h Host
	err = scanHost(s.db.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.key = $1`, key).Scan, &h)
	if errors.Is(err, sql.ErrNoRows) {
		return Host{}, notFoundf("host %s not found", key)
	}
	return h, err
}

func (s *store) FindHostInNetwork(ctx context.Context, networkID int64, rawAddr string) (*Host, error) {
	return findHostInNetwork(ctx, s.db, networkID, rawAddr)
}

func findHostInNetwork(ctx context.Context, q dbtx, networkID int64, rawAddr string) (*Host, error) {
	_, addr, isIP, err := SplitHostKey(rawAddr)
	if err != nil {
		return nil, nil
	}
	netID := max(networkID, PublicNetworkID)
	var h Host
	if isIP {
		err = scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.network_id = $1 AND h.ip = $2::inet`, netID, addr).Scan, &h)
	} else {
		err = scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.network_id = $1 AND h.domain = $2`, netID, addr).Scan, &h)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (s *store) Hosts(ctx context.Context, ids []int64) ([]Host, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[int64]Host{}
	for rows.Next() {
		var h Host
		if err := scanHost(rows.Scan, &h); err != nil {
			return nil, err
		}
		byID[h.ID] = h
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Host, 0, len(ids))
	for _, id := range ids {
		if h, ok := byID[id]; ok {
			out = append(out, h)
		}
	}
	return out, nil
}

var relationKinds = map[string]bool{
	RelationA: true, RelationAAAA: true, RelationCNAME: true, RelationCert: true, RelationOrigin: true,
}

func resolvedHosts(ctx context.Context, q dbtx, domainID int64) ([]Host, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT `+hostCols+`
		FROM host_relations r JOIN hosts h ON h.id = r.target_host_id
		WHERE r.host_id = $1 AND r.kind IN ('a', 'aaaa')
		ORDER BY h.ip`, domainID)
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

func webPorts(ctx context.Context, q dbtx, hostID int64) ([]int, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT port FROM endpoints
		WHERE host_id = $1 AND transport = 'tcp'
		  AND (protocol IN ('http', 'https') OR security = 'tls')
		ORDER BY port`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func hasAsset(ctx context.Context, q dbtx, hostID int64, port int) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assets WHERE host_id = $1 AND port = $2 AND transport = 'tcp')`, hostID, port).Scan(&ok)
	return ok, err
}

func (s *store) CountAssets(ctx context.Context, hostIDs []int64) (int64, error) {
	return countAssets(ctx, s.db, hostIDs)
}

func countAssets(ctx context.Context, q dbtx, hostIDs []int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM assets WHERE host_id = ANY($1)`, hostIDs).Scan(&n)
	return n, err
}

func (s *store) HostAssets(ctx context.Context, hostID int64, limit int) ([]Asset, int64, error) {
	var max any
	if limit > 0 {
		max = limit
	}
	rows, err := queryAssets(ctx, s.db, `WHERE host_id = $1 ORDER BY port, transport LIMIT $2`, hostID, max)
	if err != nil {
		return nil, 0, err
	}
	n, err := s.CountAssets(ctx, []int64{hostID})
	return rows, n, err
}

// sitesInOrganization 返回 ids 中所在主机对组织可见的站点.
func (s *store) sitesInOrganization(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT w.id FROM sites w WHERE w.id = ANY($1) AND `+hostInOrganization("w.host_id", 2), ids, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *store) HostOrganizations(ctx context.Context, hostID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT organization_id FROM organization_hosts WHERE host_id = $1 ORDER BY organization_id`, hostID)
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

func (s *store) HostRow(ctx context.Context, hostID, organizationID int64) (HostRow, error) {
	rows, err := s.hostRows(ctx, `h.id = $1`, []any{hostID}, organizationID)
	if err != nil {
		return HostRow{}, err
	}
	if len(rows) == 0 {
		return HostRow{}, notFoundf("host %d not found", hostID)
	}
	return rows[0], nil
}

const hostAssetCountSQL = `CASE WHEN h.ip IS NOT NULL
		THEN (SELECT count(*) FROM endpoints e WHERE e.host_id = h.id)
		ELSE (SELECT count(*) FROM sites w WHERE w.host_id = h.id) END`

func scanHostRow(scan func(...any) error) (HostRow, error) {
	var r HostRow
	err := scanHost(scan, &r.Host, &r.Assets)
	return r, err
}

func (s *store) hostRows(ctx context.Context, cond string, args []any, organizationID int64) ([]HostRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+hostCols+`, `+hostAssetCountSQL+` FROM hosts h WHERE `+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostRow{}
	for rows.Next() {
		r, err := scanHostRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.decorate(ctx, out, organizationID, rowRelationLimit)
}

// loadRelations 批量加载主机关系 (每台至多 limit 条, 按最近看到倒序); OrganizationID > 0 时对端限组织视野内主机.
func (s *store) loadRelations(ctx context.Context, items []HostRow, limit int, organizationID int64) ([]int64, map[int64]int, error) {
	ids := make([]int64, len(items))
	index := make(map[int64]int, len(items))
	for i := range items {
		ids[i] = items[i].ID
		index[items[i].ID] = i
		items[i].Relations = []HostRelation{}
	}
	args, inOrg := []any{ids, limit}, ""
	if organizationID > 0 {
		args, inOrg = append(args, organizationID), " WHERE "+hostInOrganization("o.id", 3)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, x.dir, x.kind, x.other_id, o.key, x.first_seen_at, x.last_seen_at
		FROM unnest($1::bigint[]) AS l(id)
		CROSS JOIN LATERAL (
			SELECT u.* FROM (
				(SELECT r.id, r.kind, 'out' AS dir, r.target_host_id AS other_id, r.first_seen_at, r.last_seen_at
				 FROM host_relations r WHERE r.host_id = l.id
				 ORDER BY r.last_seen_at DESC, r.id LIMIT $2)
				UNION ALL
				(SELECT r.id, r.kind, 'in', r.host_id, r.first_seen_at, r.last_seen_at
				 FROM host_relations r WHERE r.target_host_id = l.id
				 ORDER BY r.last_seen_at DESC, r.id LIMIT $2)
			) u
			ORDER BY u.last_seen_at DESC, u.id
			LIMIT $2
		) x
		JOIN hosts o ON o.id = x.other_id`+inOrg+`
		ORDER BY l.id, x.last_seen_at DESC, x.id`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hostID, otherID int64
		var dir, kind, otherKey string
		var first, last time.Time
		if err := rows.Scan(&hostID, &dir, &kind, &otherID, &otherKey, &first, &last); err != nil {
			return nil, nil, err
		}
		r := &items[index[hostID]]
		r.Relations = append(r.Relations, HostRelation{Kind: kind, Direction: dir, HostID: otherID, Host: otherKey, FirstSeenAt: first, LastSeenAt: last})
	}
	return ids, index, rows.Err()
}

func (s *store) decorate(ctx context.Context, items []HostRow, organizationID int64, limit int) error {
	if len(items) == 0 {
		return nil
	}
	ids, index, err := s.loadRelations(ctx, items, limit, organizationID)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Organizations = []int64{}
	}
	orgRows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT host_id, organization_id FROM organization_hosts WHERE host_id = ANY($1) ORDER BY host_id, organization_id`, ids)
	if err != nil {
		return err
	}
	for orgRows.Next() {
		var hostID, orgID int64
		if err := orgRows.Scan(&hostID, &orgID); err != nil {
			orgRows.Close()
			return err
		}
		items[index[hostID]].Organizations = append(items[index[hostID]].Organizations, orgID)
	}
	orgRows.Close()
	if err := orgRows.Err(); err != nil {
		return err
	}
	if organizationID <= 0 {
		return nil
	}
	// registered 排在 derived 前 ('registered' > 'derived'), 首条决定登记方与创建时间.
	ohRows, err := s.db.QueryContext(ctx, `
		SELECT oh.host_id, oh.source, COALESCE(src.id, 0), COALESCE(src.key, ''), oh.created_by_kind, oh.created_by_id, oh.remark, oh.created_at
		FROM organization_hosts oh LEFT JOIN hosts src ON src.id = oh.source_host_id
		WHERE oh.organization_id = $1 AND oh.host_id = ANY($2)
		ORDER BY oh.source DESC, oh.id`, organizationID, ids)
	if err != nil {
		return err
	}
	defer ohRows.Close()
	for ohRows.Next() {
		var hostID, sourceID int64
		var membership, source, createdByKind, createdByID, remark string
		var created time.Time
		if err := ohRows.Scan(&hostID, &membership, &sourceID, &source, &createdByKind, &createdByID, &remark, &created); err != nil {
			return err
		}
		r := &items[index[hostID]]
		if r.Membership == nil {
			r.Membership = &HostMembership{Source: membership, Sources: []string{}, SourceIDs: []int64{}, CreatedBy: CreatedBy{Kind: createdByKind, ID: createdByID}, Remark: remark, CreatedAt: created}
		}
		if source != "" && !slices.Contains(r.Membership.Sources, source) {
			r.Membership.Sources = append(r.Membership.Sources, source)
			r.Membership.SourceIDs = append(r.Membership.SourceIDs, sourceID)
		}
	}
	return ohRows.Err()
}

func (f HostFilter) where() (pgdb.Filter, error) {
	var w pgdb.Filter
	if len(f.IDs) > 0 {
		w.Add("h.id = ANY($%d)", f.IDs)
	}
	if f.NetworkID > 0 {
		w.Add("h.network_id = $%d", f.NetworkID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		if p, err := netip.ParsePrefix(q); err == nil {
			w.Add("h.ip <<= $%d::cidr", p.Masked().String())
		} else {
			w.Add("h.key ILIKE $%d", pgdb.Contains(strings.ToLower(q)))
		}
	}
	switch f.Kind {
	case "":
	case HostKindIP, HostKindDomain:
		w.Add("h.kind = $%d", f.Kind)
	default:
		return w, invalidf("host kind %q is not ip or domain", f.Kind)
	}
	if f.Country != "" {
		c, err := normalizeCountry(f.Country)
		if err != nil {
			return w, err
		}
		w.Add("h.country = $%d", c)
	}
	if err := validateASN(f.ASN); err != nil {
		return w, err
	}
	if f.ASN != nil {
		w.Add("h.asn = $%d", *f.ASN)
	}
	if f.Source != "" && f.OrganizationID <= 0 {
		return w, invalidf("filtering by source needs an organization")
	}
	if f.OrganizationID > 0 {
		w.Add("EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $%d AND oh.host_id = h.id)", f.OrganizationID)
		registered := "EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $%d AND oh.host_id = h.id AND oh.source = 'registered')"
		switch f.Source {
		case "":
		case SourceRegistered:
			w.Add(registered, f.OrganizationID)
		case SourceDerived:
			w.Add("NOT "+registered, f.OrganizationID)
		default:
			return w, invalidf("host source %q is not registered or derived", f.Source)
		}
	}
	return w, nil
}

func (s *store) ListHosts(ctx context.Context, f HostFilter) (httpx.Page[HostRow], error) {
	if f.Apex != "" {
		return s.listHostGroup(ctx, f)
	}
	w, err := f.where()
	if err != nil {
		return httpx.Page[HostRow]{}, err
	}
	page, err := pgdb.List(ctx, s.db, hostCols+", "+hostAssetCountSQL, "hosts h", w, pgdb.Order(f.Sort, map[string]string{"updated_at": "h.updated_at"}, "h.id"), f.Limit, f.Offset, scanHostRow)
	if err != nil {
		return page, err
	}
	return page, s.decorate(ctx, page.Items, f.OrganizationID, rowRelationLimit)
}

func (s *store) GetHost(ctx context.Context, raw string, organizationID int64) (*HostDetail, error) {
	h, err := s.HostByKey(ctx, raw)
	if err != nil {
		return nil, err
	}
	rows, err := s.hostRows(ctx, `h.id = $1`, []any{h.ID}, organizationID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, notFoundf("host %s not found", h.Key)
	}
	nets, err := s.HostNetworksOf(ctx, h.ID)
	if err != nil {
		return nil, err
	}
	d := &HostDetail{
		Host:         rows[0],
		Networks:     nets,
		LocalAssets:  []Asset{},
		DerivedHosts: []HostBrief{},
		Endpoints:    []EndpointDetail{},
		Sites:        []SiteRef{},
		Related:      emptyRelated(),
	}
	if ln, err := s.LocalNetworkOfHost(ctx, h.ID); err != nil {
		return nil, err
	} else if ln != nil {
		d.LocalNetwork = ln
		localAssets, err := queryAssets(ctx, s.db, `WHERE network_id = $1 ORDER BY assets.host, port, transport LIMIT $2`, ln.ID, detailListLimit)
		if err != nil {
			return nil, err
		}
		d.LocalAssets = localAssets
	}
	derivedArgs, derivedInOrg := []any{h.ID, detailListLimit}, ""
	if organizationID > 0 {
		derivedArgs, derivedInOrg = append(derivedArgs, organizationID), " AND "+hostInOrganization("h.id", 3)
	}
	derivedRows, err := s.db.QueryContext(ctx, `
		SELECT id, key, kind, source_method
		FROM hosts h
		WHERE source_host_id = $1`+derivedInOrg+`
		ORDER BY id
		LIMIT $2`, derivedArgs...)
	if err != nil {
		return nil, err
	}
	for derivedRows.Next() {
		var hb HostBrief
		if err := derivedRows.Scan(&hb.ID, &hb.Key, &hb.Kind, &hb.SourceMethod); err != nil {
			derivedRows.Close()
			return nil, err
		}
		d.DerivedHosts = append(d.DerivedHosts, hb)
	}
	if err := derivedRows.Err(); err != nil {
		derivedRows.Close()
		return nil, err
	}
	derivedRows.Close()
	full := []HostRow{{Host: h}}
	if _, _, err := s.loadRelations(ctx, full, detailRelationLimit, organizationID); err != nil {
		return nil, err
	}
	d.Relations = full[0].Relations

	var keys relatedKeys
	if h.Kind == HostKindIP {
		epRows, err := s.db.QueryContext(ctx, `
			SELECT `+detailSelectCols+`, t.port, t.transport
			FROM endpoints t
			LEFT JOIN certificates c ON c.sha256 = t.certificate_sha256
			WHERE t.host_id = $1
			ORDER BY t.port, t.transport`, h.ID)
		if err != nil {
			return nil, err
		}
		for epRows.Next() {
			var ep EndpointDetail
			sha, err := scanObserved(epRows.Scan, &ep.ID, &ep.Observed, &ep.Port, &ep.Transport)
			if err != nil {
				epRows.Close()
				return nil, err
			}
			keys.add(sha, ep.IconHash)
			d.Endpoints = append(d.Endpoints, ep)
		}
		epRows.Close()
	}

	siteCond, siteArg := `w.host_id = $1`, any(h.ID)
	if h.Kind == HostKindIP {
		siteCond, siteArg = `EXISTS (SELECT 1 FROM site_ips l WHERE l.site_id = w.id AND l.host_id = $1)`, h.ID
	}
	siteIDs := []int64{}
	sRows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.hostname, w.port, COALESCE(w.protocol, ''), w.security, w.status,
			w.http_status_code, COALESCE(w.http_title, ''), w.technologies, w.certificate_sha256, w.icon_hash, w.first_seen_at, w.last_seen_at
		FROM sites w
		WHERE `+siteCond+`
		ORDER BY w.last_seen_at DESC, w.id DESC LIMIT $2`, siteArg, detailListLimit)
	if err != nil {
		return nil, err
	}
	for sRows.Next() {
		var sr SiteRef
		var certSHA *string
		var iconHash *int64
		if err := sRows.Scan(
			&sr.ID, &sr.Hostname, &sr.Port, &sr.Protocol, &sr.Security, &sr.Status,
			&sr.HTTPStatusCode, &sr.HTTPTitle, textArray(&sr.Technologies), &certSHA, &iconHash, &sr.FirstSeenAt, &sr.LastSeenAt,
		); err != nil {
			sRows.Close()
			return nil, err
		}
		keys.add(certSHA, iconHash)
		siteIDs = append(siteIDs, sr.ID)
		d.Sites = append(d.Sites, sr)
	}
	sRows.Close()

	if err := s.loadRelated(ctx, &d.Related, keys, h.IP, siteIDs, 0); err != nil {
		return nil, err
	}
	if h.ASN != nil {
		asnRows, err := s.db.QueryContext(ctx, `SELECT host(ip) FROM hosts WHERE asn = $1 AND ip <> $2::inet ORDER BY ip LIMIT $3`, *h.ASN, h.IP, detailRelatedLimit)
		if err != nil {
			return nil, err
		}
		for asnRows.Next() {
			var rh RelatedHost
			if err := asnRows.Scan(&rh.IP); err != nil {
				asnRows.Close()
				return nil, err
			}
			d.Related.ByASN = append(d.Related.ByASN, rh)
		}
		asnRows.Close()
	}
	return d, nil
}

type AssetTarget struct {
	ID        int64
	Host      string
	IsIP      bool
	Port      int
	Transport string
	Protocol  string
}

var schemePorts = map[string]int{"http": 80, "https": 443}

func ParseAssetRef(raw string) (AssetTarget, error) {
	s := strings.TrimSpace(raw)
	if id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimPrefix(s, "#"), "ocellus:asset:"), 10, 64); err == nil {
		if id <= 0 {
			return AssetTarget{}, invalidf("asset id %q must be positive", raw)
		}
		return AssetTarget{ID: id}, nil
	}
	t := AssetTarget{Transport: "tcp"}
	var host, port string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return AssetTarget{}, invalidf("asset %q is not a valid URL", raw)
		}
		host, port = u.Hostname(), u.Port()
		scheme := strings.ToLower(u.Scheme)
		if port == "" {
			p, ok := schemePorts[scheme]
			if !ok {
				return AssetTarget{}, invalidf("asset URL %q needs an explicit port", raw)
			}
			port = strconv.Itoa(p)
		}
		if _, ok := schemePorts[scheme]; ok {
			t.Protocol = scheme
		}
	} else {
		if rest, ok := strings.CutSuffix(strings.ToLower(s), "/udp"); ok {
			s, t.Transport = rest, "udp"
		} else if rest, ok := strings.CutSuffix(strings.ToLower(s), "/tcp"); ok {
			s = rest
		}
		h, p, err := net.SplitHostPort(s)
		if err != nil {
			return AssetTarget{}, invalidf("asset %q must be an asset ID, host:port or a URL", raw)
		}
		host, port = h, p
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return AssetTarget{}, invalidf("asset %q has an invalid port", raw)
	}
	key, isIP, err := ParseHost(host)
	if err != nil {
		return AssetTarget{}, err
	}
	if !isIP && t.Transport == "udp" {
		return AssetTarget{}, invalidf("asset %q: a site on a domain is served over tcp", raw)
	}
	t.Host, t.IsIP, t.Port = key, isIP, n
	return t, nil
}

func (s *store) AssetAt(ctx context.Context, t AssetTarget) (*Asset, error) {
	var rows []Asset
	var err error
	if t.ID > 0 {
		rows, err = queryAssets(ctx, s.db, `WHERE id = $1`, t.ID)
	} else {
		rows, err = queryAssets(ctx, s.db, `WHERE host = $1 AND port = $2 AND transport = $3`, t.Host, t.Port, t.Transport)
	}
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (s *store) AssetRefs(ctx context.Context, ids []int64) ([]Ref, error) {
	if len(ids) == 0 {
		return []Ref{}, nil
	}
	rows, err := queryAssets(ctx, s.db, `WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	byID := map[int64]Ref{}
	for _, a := range rows {
		byID[a.ID] = a.Ref()
	}
	out := make([]Ref, 0, len(ids))
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}
