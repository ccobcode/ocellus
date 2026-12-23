package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	maxCertificateSANs = 256
	maxASN             = 4294967295
	detailListLimit    = 200
	detailRelatedLimit = 20
	statsTopN          = 8
)

var (
	md5HexRE    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hostLabelRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)
	transports  = map[string]bool{"tcp": true, "udp": true}
	securities  = map[string]bool{"plain": true, "tls": true}
	statuses    = map[string]bool{"alive": true, "dead": true, "unknown": true}
)

type store struct {
	db  *sql.DB
	CDN func(netip.Addr) (kind, provider string)

	rulesMu  sync.Mutex
	rulesSet *rule.Set
	rulesRaw []rule.Rule
	rulesGen uint64 // 每次作废递增, 避免读库期间被作废的规则写入缓存
}

func newStore(db *sql.DB) *store { return &store{db: db, CDN: CheckCDN} }

func parseAddr(raw string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return netip.Addr{}, invalidf("%q is not a valid IP address", raw)
	}
	if a.Zone() != "" {
		return netip.Addr{}, invalidf("%q must not carry an IPv6 zone", raw)
	}
	return a, nil
}

func canonicalIP(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if p, err := netip.ParsePrefix(s); err == nil {
		if !p.IsSingleIP() {
			return "", invalidf("ip %q must be a single address, not a network (drop the /prefix)", raw)
		}
		s = p.Addr().String()
	}
	a, err := parseAddr(s)
	if err != nil {
		return "", err
	}
	return a.Unmap().String(), nil
}

func normalizeHostname(raw string) (string, error) {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if s == "" || len(s) > 253 {
		return "", invalidf("hostname %q must be 1 to 253 characters", raw)
	}
	for _, label := range strings.Split(s, ".") {
		if !hostLabelRE.MatchString(label) {
			return "", invalidf("hostname %q has an invalid label %q", raw, label)
		}
	}
	return s, nil
}

func normalizeDomain(raw string) (string, error) {
	if _, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil {
		return "", invalidf("%q is an IP address, not a domain", raw)
	}
	h, err := normalizeHostname(raw)
	if err != nil {
		return "", err
	}
	labels := strings.Split(h, ".")
	if last := labels[len(labels)-1]; strings.Trim(last, "0123456789") == "" {
		return "", invalidf("hostname %q looks like an IPv4 address but is not canonical", raw)
	}
	return h, nil
}

// SplitHostKey 拆分可能带平面前缀 (<netKey>/<addr>) 的主机键; public 前缀规整为空 netKey.
func SplitHostKey(raw string) (netKey string, addr string, isIP bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false, invalidf("host cannot be empty")
	}
	if pfx, tail, ok := strings.Cut(s, "/"); ok && (pfx == PublicNetworkKey || strings.Contains(pfx, ":")) && !strings.HasPrefix(s, "[") {
		if _, perr := netip.ParsePrefix(s); perr != nil {
			a, ipOK, aerr := ParseHost(tail)
			if aerr != nil {
				return "", "", false, aerr
			}
			if pfx == PublicNetworkKey {
				return "", a, ipOK, nil
			}
			return pfx, a, ipOK, nil
		}
	}
	a, ipOK, aerr := ParseHost(s)
	return "", a, ipOK, aerr
}

func ParseHost(raw string) (key string, isIP bool, err error) {
	s := strings.Trim(strings.TrimSpace(raw), "[]")
	if s == "" {
		return "", false, invalidf("host cannot be empty")
	}
	if strings.Contains(s, "/") {
		if _, perr := netip.ParsePrefix(s); perr == nil {
			ip, err := canonicalIP(s)
			return ip, err == nil, err
		}
		return "", false, invalidf("%q is not an IP address or a domain", raw)
	}
	if a, perr := netip.ParseAddr(s); perr == nil {
		if a.Zone() != "" {
			return "", false, invalidf("%q must not carry an IPv6 zone", raw)
		}
		return a.Unmap().String(), true, nil
	}
	d, err := normalizeDomain(s)
	return d, false, err
}

func normalizeCountry(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c != "" && !countryCodeRE.MatchString(c) {
		return "", invalidf("country %q must be an ISO 3166-1 alpha-2 code", raw)
	}
	return c, nil
}

func normalizeOS(raw string) (string, error) {
	os := strings.TrimSpace(raw)
	if utf8.RuneCountInString(os) > 64 {
		return "", invalidf("os must be at most 64 characters")
	}
	return os, nil
}

func validateASN(asn *int) error {
	if asn != nil && (*asn < 1 || *asn > maxASN) {
		return invalidf("asn %d must be between 1 and %d", *asn, maxASN)
	}
	return nil
}

func normalizeObservation(o *Observation) error {
	o.Normalize()
	if o.Port < 1 || o.Port > 65535 {
		return invalidf("port %d must be between 1 and 65535", o.Port)
	}
	if o.IP != nil {
		trimmed := strings.TrimSpace(*o.IP)
		if trimmed == "" {
			o.IP = nil
		} else {
			ip, err := canonicalIP(trimmed)
			if err != nil {
				return err
			}
			o.IP = &ip
		}
	}
	if !o.HasIP() && o.Hostname == "" {
		return invalidf("either ip or hostname is required")
	}
	if o.Hostname != "" {
		h, err := normalizeDomain(o.Hostname)
		if err != nil {
			return invalidf("hostname names a site and must be a domain (an IP:port is an endpoint: give ip): %v", err)
		}
		o.Hostname = h
		if o.Transport != "" && o.Transport != "tcp" {
			return invalidf("a site is served over tcp")
		}
	}
	if o.Transport != "" && !transports[o.Transport] {
		return invalidf("transport %q is not supported (want tcp or udp)", o.Transport)
	}
	if o.Security != "" && !securities[o.Security] {
		return invalidf("security %q is not supported (want plain or tls)", o.Security)
	}
	if o.Status != "" && !statuses[o.Status] {
		return invalidf("status %q is not supported (want alive, dead or unknown)", o.Status)
	}
	if utf8.RuneCountInString(o.Protocol) > 32 {
		return invalidf("protocol must be at most 32 characters")
	}
	if o.HTTPStatusCode != nil && (*o.HTTPStatusCode < 100 || *o.HTTPStatusCode > 599) {
		return invalidf("http_status_code %d must be between 100 and 599", *o.HTTPStatusCode)
	}
	for _, f := range []struct {
		name, val string
		re        *regexp.Regexp
		want      string
	}{
		{"icon_md5", o.IconMD5, md5HexRE, "32"},
		{"icon_sha256", o.IconSHA256, sha256HexRE, "64"},
	} {
		if f.val != "" && !f.re.MatchString(f.val) {
			return invalidf("%s %q must be %s lowercase hex characters", f.name, f.val, f.want)
		}
	}
	if strings.TrimSpace(o.TLSVersion) != "" {
		v, ok := NormalizeTLSVersion(o.TLSVersion)
		if !ok {
			return invalidf("tls_version %q is not a known TLS version", o.TLSVersion)
		}
		o.TLSVersion = v
	} else {
		o.TLSVersion = ""
	}
	o.TLSCipher = strings.TrimSpace(o.TLSCipher)
	if utf8.RuneCountInString(o.TLSCipher) > 64 {
		return invalidf("tls_cipher must be at most 64 characters")
	}
	var err error
	if o.OS, err = normalizeOS(o.OS); err != nil {
		return err
	}
	if o.Country, err = normalizeCountry(o.Country); err != nil {
		return err
	}
	if err := validateASN(o.ASN); err != nil {
		return err
	}
	if (o.Country != "" || o.ASN != nil || strings.TrimSpace(o.ASNName) != "" || o.OS != "") && !o.HasIP() {
		return invalidf("country, asn, asn_name and os describe the host and require ip")
	}

	o.CertificateSHA256 = strings.ToLower(strings.TrimSpace(o.CertificateSHA256))
	if o.CertificateSHA256 != "" && !sha256HexRE.MatchString(o.CertificateSHA256) {
		return invalidf("certificate_sha256 must be 64 hexadecimal characters")
	}
	o.CertificateSubject = strings.TrimSpace(o.CertificateSubject)
	o.CertificateIssuer = strings.TrimSpace(o.CertificateIssuer)
	if o.CertificateSHA256 == "" {
		if o.CertificateSubject != "" || o.CertificateIssuer != "" || o.CertificateNotBefore != nil || o.CertificateNotAfter != nil ||
			len(o.CertificateSANs) > 0 || strings.TrimSpace(o.CertificateSerial) != "" {
			return invalidf("certificate_sha256 is required when certificate fields are given")
		}
		return nil
	}
	if o.CertificateNotBefore != nil && o.CertificateNotAfter != nil && o.CertificateNotAfter.Before(*o.CertificateNotBefore) {
		return invalidf("certificate_not_after must not be earlier than certificate_not_before")
	}
	if strings.TrimSpace(o.CertificateSerial) != "" {
		serial, ok := NormalizeCertSerial(o.CertificateSerial)
		if !ok {
			return invalidf("certificate_serial %q must be hexadecimal of at most 20 bytes", o.CertificateSerial)
		}
		o.CertificateSerial = serial
	} else {
		o.CertificateSerial = ""
	}
	var sans []string
	seen := map[string]bool{}
	for _, raw := range o.CertificateSANs {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		sans = append(sans, v)
	}
	if len(sans) > maxCertificateSANs {
		return invalidf("certificate_sans has %d entries, limit is %d", len(sans), maxCertificateSANs)
	}
	o.CertificateSANs = sans
	return nil
}

// cleanStrings 去空白并去重; 恒返回非 nil 切片, 避免写入 NOT NULL TEXT[] 时变为 NULL.
func cleanStrings(items []string) []string {
	clean := []string{}
	for _, s := range items {
		if v := strings.TrimSpace(s); v != "" && !slices.Contains(clean, v) {
			clean = append(clean, v)
		}
	}
	return clean
}

// textArray 扫描 TEXT[] 列; pgtype.Map 非并发安全, 每次调用独立创建.
func textArray(dst *[]string) sql.Scanner { return pgtype.NewMap().SQLScanner(dst) }

// autoTagAssetTx 用缓存规则集匹配资产, 仅产生新标签时执行单行 UPDATE.
func (s *store) autoTagAssetTx(ctx context.Context, tx dbtx, table string, row *Asset, httpBody string) error {
	set, _, err := s.loadRules(ctx, tx)
	if err != nil || set.Len() == 0 {
		return err
	}
	ip := ""
	if row.IP != nil {
		ip = *row.IP
	}
	sub := &rule.Subject{
		Kind:               row.Kind,
		NetworkID:          row.NetworkID,
		NetworkKey:         row.NetworkKey,
		IP:                 ip,
		Hostname:           row.Hostname,
		Port:               row.Port,
		Transport:          row.Transport,
		Protocol:           row.Protocol,
		Security:           row.Security,
		Status:             row.Status,
		RawBanner:          row.RawBanner,
		BannerSHA256:       row.BannerSHA256,
		HTTPStatusCode:     row.HTTPStatusCode,
		HTTPTitle:          row.HTTPTitle,
		HTTPHeaders:        row.HTTPHeaders,
		HeadersSHA256:      row.HeadersSHA256,
		HTTPBody:           httpBody,
		BodySHA256:         row.BodySHA256,
		IconHash:           row.IconHash,
		IconMD5:            row.IconMD5,
		IconSHA256:         row.IconSHA256,
		TLSVersion:         row.TLSVersion,
		TLSCipher:          row.TLSCipher,
		CertificateSHA256:  row.CertificateSHA256,
		CertificateSubject: row.CertificateSubject,
		CertificateIssuer:  row.CertificateIssuer,
		CertificateSerial:  row.CertificateSerial,
		CertificateSANs:    row.CertificateSANs,
		Technologies:       slices.Clone(row.Technologies),
		Country:            row.Country,
		ASN:                row.ASN,
		ASNName:            row.ASNName,
		OS:                 row.OS,
		LastSeenAt:         row.LastSeenAt,
	}
	set.Match(sub)
	if len(sub.Technologies) == len(row.Technologies) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET technologies = $1 WHERE id = $2`, sub.Technologies, row.ID); err != nil {
		return err
	}
	row.Technologies = sub.Technologies
	return nil
}

// observedCols 为端点与站点共用的观测列; nullIfEmpty 中的列遇空串写 NULL.
var (
	observedCols = []string{
		"protocol", "security", "status", "raw_banner", "http_status_code", "http_title", "http_headers", "http_body",
		"icon_hash", "icon_md5", "icon_sha256", "certificate_sha256", "tls_version", "tls_cipher", "technologies", "last_seen_at",
	}
	nullIfEmpty = map[string]bool{
		"protocol": true, "raw_banner": true, "http_title": true, "http_headers": true, "http_body": true,
		"icon_md5": true, "icon_sha256": true, "certificate_sha256": true, "tls_version": true, "tls_cipher": true,
	}
)

// observedSQL 生成观测列的 VALUES 与 ON CONFLICT SET 片段; 占位符从 start 起依次为观测列及 security/status 是否显式传入两个布尔值.
func observedSQL(start int) (cols, values, set string) {
	n := len(observedCols)
	secArg, statusArg := start+n, start+n+1
	vals := make([]string, n)
	sets := make([]string, n)
	for i, c := range observedCols {
		ph := fmt.Sprintf("$%d", start+i)
		if nullIfEmpty[c] {
			ph = "NULLIF(" + ph + ", '')"
		}
		vals[i] = ph
		switch {
		case c == "security":
			sets[i] = fmt.Sprintf("security = CASE WHEN $%d THEN EXCLUDED.security ELSE t.security END", secArg)
		case c == "status":
			sets[i] = fmt.Sprintf("status = CASE WHEN $%d THEN EXCLUDED.status ELSE t.status END", statusArg)
		case c == "technologies":
			sets[i] = "technologies = CASE WHEN cardinality(EXCLUDED.technologies) > 0 THEN EXCLUDED.technologies ELSE t.technologies END"
		case c == "last_seen_at":
			sets[i] = "last_seen_at = EXCLUDED.last_seen_at"
		default:
			sets[i] = fmt.Sprintf("%[1]s = COALESCE(EXCLUDED.%[1]s, t.%[1]s)", c)
		}
	}
	return strings.Join(observedCols, ", "), strings.Join(vals, ", "), strings.Join(sets, ",\n\t\t\t")
}

type observationWrite struct {
	kind, table string
	id          int64
	body        string
	newSiteIP   bool
}

func writeObservationTx(ctx context.Context, tx dbtx, o *Observation, ipHostID, domainHostID int64, securityGiven, statusGiven bool) (observationWrite, error) {
	if o.CertificateSHA256 != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO certificates (sha256, subject, issuer, not_before, not_after, sans, serial)
			VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), $4, $5, $6, NULLIF($7, ''))
			ON CONFLICT (sha256) DO UPDATE SET
				subject    = COALESCE(EXCLUDED.subject, certificates.subject),
				issuer     = COALESCE(EXCLUDED.issuer, certificates.issuer),
				not_before = COALESCE(EXCLUDED.not_before, certificates.not_before),
				not_after  = COALESCE(EXCLUDED.not_after, certificates.not_after),
				sans       = CASE WHEN cardinality(EXCLUDED.sans) > 0 THEN EXCLUDED.sans ELSE certificates.sans END,
				serial     = COALESCE(EXCLUDED.serial, certificates.serial),
				last_seen_at = now()`,
			o.CertificateSHA256, o.CertificateSubject, o.CertificateIssuer, o.CertificateNotBefore, o.CertificateNotAfter, cleanStrings(o.CertificateSANs), o.CertificateSerial,
		); err != nil {
			return observationWrite{}, err
		}
	}

	observed := []any{
		o.Protocol, o.Security, o.Status, o.RawBanner,
		o.HTTPStatusCode, o.HTTPTitle, o.HTTPHeaders, o.HTTPBody,
		o.IconHash, o.IconMD5, o.IconSHA256, o.CertificateSHA256, o.TLSVersion, o.TLSCipher, cleanStrings(o.Technologies), o.LastSeenAt,
		securityGiven, statusGiven,
	}
	var w observationWrite
	if o.Hostname != "" {
		w.kind, w.table = KindSite, "sites"
		cols, values, set := observedSQL(4)
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO sites AS t (host_id, hostname, port, `+cols+`)
			VALUES ($1, $2, $3, `+values+`)
			ON CONFLICT (host_id, port) DO UPDATE SET `+set+`
			RETURNING id, COALESCE(http_body, '')`,
			append([]any{domainHostID, o.Hostname, o.Port}, observed...)...,
		).Scan(&w.id, &w.body); err != nil {
			return observationWrite{}, err
		}
		if o.HasIP() {
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO site_ips (site_id, host_id, ip, first_seen_at, last_seen_at)
				VALUES ($1, $2, $3::inet, $4, $4)
				ON CONFLICT (site_id, host_id) DO UPDATE SET last_seen_at = GREATEST(site_ips.last_seen_at, EXCLUDED.last_seen_at)
				RETURNING xmax = 0`,
				w.id, ipHostID, *o.IP, o.LastSeenAt,
			).Scan(&w.newSiteIP); err != nil {
				return observationWrite{}, err
			}
		}
		return w, nil
	}
	w.kind, w.table = KindEndpoint, "endpoints"
	cols, values, set := observedSQL(5)
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO endpoints AS t (host_id, ip, port, transport, `+cols+`)
		VALUES ($1, $2::inet, $3, $4, `+values+`)
		ON CONFLICT (host_id, port, transport) DO UPDATE SET `+set+`
		RETURNING id, COALESCE(http_body, '')`,
		append([]any{ipHostID, *o.IP, o.Port, o.Transport}, observed...)...,
	).Scan(&w.id, &w.body); err != nil {
		return observationWrite{}, err
	}
	return w, nil
}

const assetsCols = `
	kind, id, host_id, network_id, network_key, host, host(ip), hostname, port, transport,
	COALESCE(protocol, ''), security, status,
	COALESCE(raw_banner, ''), COALESCE(banner_sha256, ''),
	http_status_code, COALESCE(http_title, ''), COALESCE(http_headers, ''),
	COALESCE(body_sha256, ''), COALESCE(headers_sha256, ''),
	icon_hash, COALESCE(icon_md5, ''), COALESCE(icon_sha256, ''),
	COALESCE(certificate_sha256, ''), COALESCE(certificate_subject, ''), COALESCE(certificate_issuer, ''),
	certificate_not_before, certificate_not_after, COALESCE(certificate_sans, '{}'), COALESCE(certificate_serial, ''),
	COALESCE(tls_version, ''), COALESCE(tls_cipher, ''),
	technologies,
	COALESCE(country, ''), asn, COALESCE(asn_name, ''), COALESCE(os, ''),
	first_seen_at, last_seen_at, created_at, updated_at`

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryAssets(ctx context.Context, q querier, suffix string, args ...any) ([]Asset, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+assetsCols+" FROM assets "+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Asset{}
	for rows.Next() {
		r, err := scanAsset(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanAsset(scan func(...any) error) (Asset, error) {
	var r Asset
	err := scan(
		&r.Kind, &r.ID, &r.HostID, &r.NetworkID, &r.NetworkKey, &r.Host, &r.IP, &r.Hostname, &r.Port, &r.Transport,
		&r.Protocol, &r.Security, &r.Status,
		&r.RawBanner, &r.BannerSHA256,
		&r.HTTPStatusCode, &r.HTTPTitle, &r.HTTPHeaders,
		&r.BodySHA256, &r.HeadersSHA256,
		&r.IconHash, &r.IconMD5, &r.IconSHA256,
		&r.CertificateSHA256, &r.CertificateSubject, &r.CertificateIssuer,
		&r.CertificateNotBefore, &r.CertificateNotAfter, textArray(&r.CertificateSANs), &r.CertificateSerial,
		&r.TLSVersion, &r.TLSCipher,
		textArray(&r.Technologies),
		&r.Country, &r.ASN, &r.ASNName, &r.OS,
		&r.FirstSeenAt, &r.LastSeenAt, &r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

const organizationHostSQL = "EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $%d AND oh.host_id = assets.host_id)"

func (s *store) SearchAssets(ctx context.Context, f AssetFilter) (httpx.Page[Asset], error) {
	if f.Kind != "" && f.Kind != KindEndpoint && f.Kind != KindSite {
		return httpx.Page[Asset]{}, invalidf("kind %q is not an asset kind (want endpoint or site)", f.Kind)
	}
	var w pgdb.Filter
	if f.NetworkID > 0 {
		w.Add("network_id = $%d", f.NetworkID)
	}
	if f.Kind != "" {
		w.Add("kind = $%d", f.Kind)
	}
	if f.Port > 0 {
		w.Add("port = $%d", f.Port)
	}
	if f.Transport != "" {
		w.Add("transport = $%d", strings.ToLower(strings.TrimSpace(f.Transport)))
	}
	if f.Protocol != "" {
		w.Add("protocol = $%d", strings.ToLower(strings.TrimSpace(f.Protocol)))
	}
	if f.Status != "" {
		w.Add("status = $%d", strings.ToLower(strings.TrimSpace(f.Status)))
	}
	if f.OrganizationID > 0 {
		w.Add(organizationHostSQL, f.OrganizationID)
	}
	if f.Host != "" {
		netKey, addr, _, err := SplitHostKey(f.Host)
		if err != nil {
			return httpx.Page[Asset]{}, err
		}
		key := addr
		if netKey != "" {
			key = netKey + "/" + addr
		}
		w.Add("host_id = (SELECT id FROM hosts WHERE key = $%d)", key)
	}
	if strings.TrimSpace(f.Query) != "" {
		clause, err := ParseDSL(f.Query)
		if err != nil {
			return httpx.Page[Asset]{}, err
		}
		if f.OrganizationID > 0 && dslUsesField(f.Query, "asset.organization_id") {
			// 组织作用域已限定归属, 再按他组织筛选只会探知主机的跨组织归属.
			return httpx.Page[Asset]{}, invalidf("asset.organization_id is fixed by the organization scope")
		}
		if clause != nil && clause.SQL != "" {
			w.Conds = append(w.Conds, "("+Rebind(clause.SQL, len(w.Args)+1)+")")
			w.Args = append(w.Args, clause.Args...)
		}
	}
	return pgdb.ListBranches(ctx, s.db, assetsCols, "assets", []string{"asset_endpoints", "asset_sites"}, w, pgdb.Order(f.Sort, map[string]string{"last_seen_at": "last_seen_at"}, "id"), f.Limit, f.Offset, scanAsset)
}

func (s *store) Asset(ctx context.Context, id int64) (Asset, error) {
	rows, err := queryAssets(ctx, s.db, `WHERE id = $1`, id)
	if err != nil {
		return Asset{}, err
	}
	if len(rows) == 0 {
		return Asset{}, notFoundf("asset %d not found", id)
	}
	return rows[0], nil
}

const detailSelectCols = `
	t.id, COALESCE(t.protocol, ''), t.security, t.status,
	COALESCE(t.raw_banner, ''), COALESCE(t.banner_sha256, ''),
	t.http_status_code, COALESCE(t.http_title, ''), COALESCE(t.http_headers, ''),
	COALESCE(t.http_body, ''), COALESCE(t.body_sha256, ''), COALESCE(t.headers_sha256, ''),
	t.icon_hash, COALESCE(t.icon_md5, ''), COALESCE(t.icon_sha256, ''),
	COALESCE(t.tls_version, ''), COALESCE(t.tls_cipher, ''),
	t.technologies,
	t.certificate_sha256, COALESCE(c.serial, ''), COALESCE(c.subject, ''), COALESCE(c.issuer, ''),
	c.not_before, c.not_after, COALESCE(c.sans, '{}'),
	t.first_seen_at, t.last_seen_at`

func scanObserved(scan func(...any) error, id *int64, d *Observed, extra ...any) (*string, error) {
	var certSHA *string
	var cert Certificate
	err := scan(append([]any{
		id, &d.Protocol, &d.Security, &d.Status,
		&d.RawBanner, &d.BannerSHA256,
		&d.HTTPStatusCode, &d.HTTPTitle, &d.HTTPHeaders,
		&d.HTTPBody, &d.BodySHA256, &d.HeadersSHA256,
		&d.IconHash, &d.IconMD5, &d.IconSHA256,
		&d.TLSVersion, &d.TLSCipher,
		textArray(&d.Technologies),
		&certSHA, &cert.Serial, &cert.Subject, &cert.Issuer,
		&cert.NotBefore, &cert.NotAfter, textArray(&cert.SANs),
		&d.FirstSeenAt, &d.LastSeenAt,
	}, extra...)...)
	if err != nil {
		return nil, err
	}
	if certSHA == nil || *certSHA == "" {
		return nil, nil
	}
	cert.SHA256 = *certSHA
	d.Certificate = &cert
	return certSHA, nil
}

func (s *store) GetAsset(ctx context.Context, id int64, organizationID int64) (*AssetDetail, error) {
	if id <= 0 {
		return nil, invalidf("invalid asset id")
	}
	a, err := s.Asset(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &AssetDetail{IPs: []SiteIP{}, Related: emptyRelated()}
	info := &d.Asset
	info.Kind, info.HostID, info.NetworkID, info.NetworkKey, info.Host, info.Port, info.Transport = a.Kind, a.HostID, a.NetworkID, a.NetworkKey, a.Host, a.Port, a.Transport
	info.Label = assetLabel(a.Host, a.Port, a.Transport)
	table := "endpoints"
	if a.Kind == KindSite {
		table = "sites"
		info.Hostname = a.Hostname
	} else if a.IP != nil {
		info.IP = *a.IP
	}
	certSHA, err := scanObserved(s.db.QueryRowContext(ctx, `
		SELECT `+detailSelectCols+`
		FROM `+table+` t
		LEFT JOIN certificates c ON c.sha256 = t.certificate_sha256
		WHERE t.id = $1`, id).Scan, &info.ID, &info.Observed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("asset %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.hostRows(ctx, `h.id = $1`, []any{a.HostID}, organizationID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 1 {
		d.Host = rows[0]
	}

	excludeSites, excludeEndpoint := []int64{}, int64(0)
	if a.Kind == KindSite {
		excludeSites = []int64{id}
		ipRows, err := s.db.QueryContext(ctx, `
			SELECT host(l.ip), h.asn, COALESCE(h.asn_name, ''), COALESCE(h.country, ''), COALESCE(h.cdn, ''), l.first_seen_at, l.last_seen_at
			FROM site_ips l JOIN hosts h ON h.id = l.host_id
			WHERE l.site_id = $1
			ORDER BY l.last_seen_at DESC, l.ip LIMIT $2`, id, detailListLimit)
		if err != nil {
			return nil, err
		}
		for ipRows.Next() {
			var sip SiteIP
			if err := ipRows.Scan(&sip.IP, &sip.ASN, &sip.ASNName, &sip.Country, &sip.CDN, &sip.FirstSeenAt, &sip.LastSeenAt); err != nil {
				ipRows.Close()
				return nil, err
			}
			d.IPs = append(d.IPs, sip)
		}
		ipRows.Close()
	} else {
		excludeEndpoint = id
	}

	var keys relatedKeys
	keys.add(certSHA, info.IconHash)
	if err := s.loadRelated(ctx, &d.Related, keys, "", excludeSites, excludeEndpoint); err != nil {
		return nil, err
	}
	return d, nil
}

func emptyRelated() Related {
	return Related{ByCertificate: []RelatedItem{}, ByIcon: []RelatedItem{}, ByASN: []RelatedHost{}}
}

type relatedKeys struct {
	certs []string
	icons []int64
}

func (k *relatedKeys) add(cert *string, icon *int64) {
	if cert != nil && *cert != "" && !slices.Contains(k.certs, *cert) {
		k.certs = append(k.certs, *cert)
	}
	if icon != nil && !slices.Contains(k.icons, *icon) {
		k.icons = append(k.icons, *icon)
	}
}

func (s *store) loadRelated(ctx context.Context, dst *Related, keys relatedKeys, excludeIP string, excludeSites []int64, excludeEndpoint int64) error {
	if excludeSites == nil {
		excludeSites = []int64{} // NULL 会让 NOT (id = ANY($3)) 恒为 NULL, 滤掉全部站点
	}
	run := func(col string, n int, vals any, target *[]RelatedItem) error {
		if n == 0 {
			return nil
		}
		q := fmt.Sprintf(`
			SELECT 'endpoint', id, host(ip), '', port
			FROM endpoints
			WHERE %[1]s = ANY($1)
			  AND ($2 = '' OR ip <> $2::inet)
			  AND id <> $5
			UNION ALL
			SELECT 'site', id, '', hostname, port
			FROM sites
			WHERE %[1]s = ANY($1)
			  AND NOT (id = ANY($3))
			LIMIT $4`, col)
		rows, err := s.db.QueryContext(ctx, q, vals, excludeIP, excludeSites, detailRelatedLimit, excludeEndpoint)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it RelatedItem
			if err := rows.Scan(&it.Kind, &it.ID, &it.IP, &it.Hostname, &it.Port); err != nil {
				return err
			}
			*target = append(*target, it)
		}
		return rows.Err()
	}
	if err := run("certificate_sha256", len(keys.certs), keys.certs, &dst.ByCertificate); err != nil {
		return err
	}
	return run("icon_hash", len(keys.icons), keys.icons, &dst.ByIcon)
}

func (s *store) Stats(ctx context.Context) (StatsOverview, error) {
	st := StatsOverview{
		TopPorts:        Distribution{Items: []CountItem{}},
		TopProtocols:    Distribution{Items: []CountItem{}},
		TopTechnologies: Distribution{Items: []CountItem{}},
		TopCountries:    Distribution{Items: []CountItem{}},
	}
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT count(*) FROM hosts),
			(SELECT count(*) FROM endpoints),
			(SELECT count(*) FROM sites),
			(SELECT count(*) FROM certificates),
			(SELECT count(*) FROM fingerprints),
			(SELECT count(*) FROM fingerprints WHERE enabled),
			(SELECT count(*) FROM endpoints WHERE last_seen_at >= now() - interval '24 hours')
			  + (SELECT count(*) FROM sites WHERE last_seen_at >= now() - interval '24 hours')`).
		Scan(&st.Hosts, &st.Endpoints, &st.Sites, &st.Certificates, &st.Fingerprints, &st.FingerprintsEnabled, &st.SeenLast24h)
	if err != nil {
		return st, err
	}
	st.TopPorts.Total = st.Endpoints
	st.TopProtocols.Total = st.Endpoints
	st.TopCountries.Total = st.Endpoints
	st.TopTechnologies.Total = st.Endpoints + st.Sites

	for _, d := range []struct {
		dst *[]CountItem
		sql string
	}{
		{&st.TopPorts.Items, `SELECT port::text, count(*) FROM endpoints GROUP BY port ORDER BY 2 DESC, port LIMIT $1`},
		{&st.TopProtocols.Items, `SELECT protocol, count(*) FROM endpoints WHERE protocol IS NOT NULL GROUP BY protocol ORDER BY 2 DESC, protocol LIMIT $1`},
		{&st.TopTechnologies.Items, `SELECT mode() WITHIN GROUP (ORDER BY t), count(DISTINCT (kind, id)) FROM (
			SELECT 'endpoint' AS kind, id, unnest(technologies) AS t FROM endpoints
			UNION ALL SELECT 'site', id, unnest(technologies) FROM sites) x
			GROUP BY lower(t) ORDER BY 2 DESC, 1 LIMIT $1`},
		{&st.TopCountries.Items, `SELECT h.country, count(*) FROM endpoints e JOIN hosts h ON h.id = e.host_id WHERE COALESCE(h.country, '') <> '' GROUP BY h.country ORDER BY 2 DESC, h.country LIMIT $1`},
	} {
		rows, err := s.db.QueryContext(ctx, d.sql, statsTopN)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var it CountItem
			if err := rows.Scan(&it.Key, &it.Count); err != nil {
				rows.Close()
				return st, err
			}
			*d.dst = append(*d.dst, it)
		}
		rows.Close()
	}
	return st, nil
}
