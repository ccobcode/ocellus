package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
)

type MergeResult struct {
	Network           Network `json:"network"`
	HostsMoved        int     `json:"hosts_moved"`
	HostsMerged       int     `json:"hosts_merged"`
	AssetsMerged      int     `json:"assets_merged"`
	LocalPlanesMerged int     `json:"local_planes_merged"`
}

type merger struct {
	s    *Service
	tx   *journal.Tx
	by   journal.Actor
	m    MergeMap
	res  MergeResult
	dead struct{ hosts, networks []int64 }
}

// MergeNetworks 在单事务内将私网 src 并入 dst (需归属同一组织或同为无主; orgScope > 0 时须均归属该组织): 合并表内记录, 调用跨领域参与方重绑, 最终清理原行 (RESTRICT 外键兜底).
func (s *Service) MergeNetworks(ctx context.Context, by journal.Actor, src, dst, orgScope int64) (MergeResult, error) {
	if src <= PublicNetworkID || dst <= PublicNetworkID || src == dst {
		return MergeResult{}, invalidf("source and target must be two distinct private networks")
	}
	var out MergeResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, key, kind, organization_id FROM networks WHERE id IN ($1, $2) ORDER BY id FOR UPDATE`, src, dst)
		if err != nil {
			return err
		}
		planes := map[int64]plane{}
		for rows.Next() {
			var p plane
			if err := rows.Scan(&p.ID, &p.Key, &p.Kind, &p.Org); err != nil {
				rows.Close()
				return err
			}
			planes[p.ID] = p
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ps, okS := planes[src]
		pd, okD := planes[dst]
		if !okS || !okD {
			missing := src
			if okS {
				missing = dst
			}
			return NotFoundError{Msg: fmt.Sprintf("network %d not found", missing), Key: "network.notFound", Args: map[string]any{"id": missing}}
		}
		if ps.Kind != NetworkKindPrivate || pd.Kind != NetworkKindPrivate {
			return invalidf("only private networks can be merged")
		}
		if orgScope > 0 {
			for _, p := range []plane{ps, pd} {
				switch {
				case p.Org == nil:
					return RefusedError{Msg: fmt.Sprintf("network %s has no owner", p.Key), Key: "network.ownerless", Args: map[string]any{"network": p.Key, "network_id": p.ID}}
				case *p.Org != orgScope:
					return RefusedError{Msg: fmt.Sprintf("network %s belongs to another organization", p.Key), Key: "network.foreign",
						Args: map[string]any{"network": p.Key, "organization_id": *p.Org}}
				}
			}
		}
		owner := int64(0)
		switch {
		case ps.Org == nil && pd.Org == nil:
		case ps.Org != nil && pd.Org != nil && *ps.Org == *pd.Org:
			owner = *ps.Org
		default:
			return InvalidError{Msg: "networks must have the same owner", Key: "network.ownerMismatch"}
		}
		mg := &merger{s: s, tx: tx, by: by, m: MergeMap{Networks: map[int64]int64{}, Hosts: map[int64]int64{}, Assets: map[int64]int64{}}}
		if err := mg.network(ctx, src, dst); err != nil {
			return err
		}
		for _, p := range s.ports.Merge {
			if err := p.RebindTx(ctx, tx, mg.m, by); err != nil {
				return err
			}
		}
		if err := rewriteIntakeAssetsTx(ctx, tx, by, mg.m.Assets); err != nil {
			return err
		}
		if err := mg.purge(ctx); err != nil {
			return err
		}
		tx.Record(entry(owner, journal.KindNetwork, src, journal.OpMerged, by, map[string]any{
			"into": dst, "hosts_moved": mg.res.HostsMoved, "hosts_merged": mg.res.HostsMerged,
			"assets_merged": mg.res.AssetsMerged, "local_planes_merged": mg.res.LocalPlanesMerged,
		}))
		out = mg.res
		out.Network, err = networkByIDTx(ctx, tx, dst)
		return err
	})
	return out, err
}

func (mg *merger) network(ctx context.Context, src, dst int64) error {
	tx := mg.tx
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_networks (host_id, network_id, local_ip)
		SELECT host_id, $2, local_ip FROM host_networks WHERE network_id = $1
		ON CONFLICT (host_id, network_id) DO UPDATE SET local_ip = COALESCE(host_networks.local_ip, EXCLUDED.local_ip)`, src, dst); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_networks WHERE network_id = $1`, src); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT sh.id, th.id FROM hosts sh
		JOIN hosts th ON th.network_id = $2 AND ((sh.ip IS NOT NULL AND th.ip = sh.ip) OR (sh.domain IS NOT NULL AND th.domain = sh.domain))
		WHERE sh.network_id = $1 ORDER BY sh.id`, src, dst)
	if err != nil {
		return err
	}
	var pairs [][2]int64
	for rows.Next() {
		var p [2]int64
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			rows.Close()
			return err
		}
		pairs = append(pairs, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if err := mg.host(ctx, p[0], p[1]); err != nil {
			return err
		}
	}
	moved, err := mg.rekeyHosts(ctx, `UPDATE hosts h SET network_id = $2 FROM hosts old
		WHERE h.id = old.id AND h.network_id = $1 AND NOT (h.id = ANY(COALESCE($3::bigint[], '{}')))
		RETURNING h.id, old.key, h.key, h.network_id`, src, dst, mg.dead.hosts)
	if err != nil {
		return err
	}
	mg.res.HostsMoved += moved
	mg.m.Networks[src] = dst
	mg.dead.networks = append(mg.dead.networks, src)
	return nil
}

func (mg *merger) rekeyHosts(ctx context.Context, query string, args ...any) (int, error) {
	rows, err := mg.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	type rekey struct {
		id, network int64
		from, to    string
	}
	var got []rekey
	for rows.Next() {
		var r rekey
		if err := rows.Scan(&r.id, &r.from, &r.to, &r.network); err != nil {
			rows.Close()
			return 0, err
		}
		got = append(got, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, r := range got {
		mg.m.Rekeyed = append(mg.m.Rekeyed, r.id)
		mg.tx.Record(entry(0, journal.KindHost, r.id, journal.OpUpdated, mg.by, map[string]any{
			"key": map[string]any{"from": r.from, "to": r.to}, "network_id": r.network,
		}))
	}
	return len(got), nil
}

var observedMergeCols = []string{
	"protocol", "raw_banner", "http_status_code", "http_title", "http_headers", "http_body",
	"icon_hash", "icon_md5", "icon_sha256", "certificate_sha256", "tls_version", "tls_cipher",
}

func mergeAssetsSQL(table, match string) string {
	sets := make([]string, 0, len(observedMergeCols)+5)
	for _, c := range observedMergeCols {
		sets = append(sets, fmt.Sprintf("%[1]s = CASE WHEN f.last_seen_at > t.last_seen_at THEN COALESCE(f.%[1]s, t.%[1]s) ELSE t.%[1]s END", c))
	}
	for _, c := range []string{"security", "status"} {
		sets = append(sets, fmt.Sprintf("%[1]s = CASE WHEN f.last_seen_at > t.last_seen_at THEN f.%[1]s ELSE t.%[1]s END", c))
	}
	sets = append(sets,
		"technologies = ARRAY(SELECT x FROM unnest(t.technologies || f.technologies) WITH ORDINALITY u(x, n) GROUP BY x ORDER BY min(n))",
		"first_seen_at = LEAST(t.first_seen_at, f.first_seen_at)",
		"last_seen_at = GREATEST(t.last_seen_at, f.last_seen_at)")
	return `UPDATE ` + table + ` t SET ` + strings.Join(sets, ", ") + `
		FROM ` + table + ` f
		WHERE f.host_id = $1 AND t.host_id = $2 AND ` + match + `
		RETURNING f.id, t.id`
}

func scanPairs(rows *sql.Rows, err error) ([][2]int64, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]int64
	for rows.Next() {
		var p [2]int64
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (mg *merger) host(ctx context.Context, from, to int64) error {
	tx := mg.tx
	var assetPairs []any
	endpointPairs, err := scanPairs(tx.QueryContext(ctx, mergeAssetsSQL("endpoints", "t.port = f.port AND t.transport = f.transport"), from, to))
	if err != nil {
		return err
	}
	sitePairs, err := scanPairs(tx.QueryContext(ctx, mergeAssetsSQL("sites", "t.port = f.port"), from, to))
	if err != nil {
		return err
	}
	for _, p := range sitePairs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO site_ips (site_id, host_id, ip, first_seen_at, last_seen_at)
			SELECT $2, host_id, ip, first_seen_at, last_seen_at FROM site_ips WHERE site_id = $1
			ON CONFLICT (site_id, host_id) DO UPDATE SET
				first_seen_at = LEAST(site_ips.first_seen_at, EXCLUDED.first_seen_at),
				last_seen_at = GREATEST(site_ips.last_seen_at, EXCLUDED.last_seen_at)`, p[0], p[1]); err != nil {
			return err
		}
	}
	for table, pairs := range map[string][][2]int64{"endpoints": endpointPairs, "sites": sitePairs} {
		var ids []int64
		for _, p := range pairs {
			ids = append(ids, p[0])
			mg.m.Assets[p[0]] = p[1]
			assetPairs = append(assetPairs, []int64{p[0], p[1]})
		}
		if len(ids) > 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE id = ANY($1)`, ids); err != nil {
				return err
			}
		}
	}
	mg.res.AssetsMerged += len(assetPairs)
	for _, q := range []string{
		`UPDATE endpoints SET host_id = $2 WHERE host_id = $1`,
		`UPDATE sites SET host_id = $2 WHERE host_id = $1`,
		`INSERT INTO site_ips (site_id, host_id, ip, first_seen_at, last_seen_at)
			SELECT site_id, $2, ip, first_seen_at, last_seen_at FROM site_ips WHERE host_id = $1
			ON CONFLICT (site_id, host_id) DO UPDATE SET
				first_seen_at = LEAST(site_ips.first_seen_at, EXCLUDED.first_seen_at),
				last_seen_at = GREATEST(site_ips.last_seen_at, EXCLUDED.last_seen_at)`,
		`DELETE FROM site_ips WHERE host_id = $1`,
		`INSERT INTO host_relations (kind, host_id, target_host_id, first_seen_at, last_seen_at)
			SELECT kind, $2, target_host_id, first_seen_at, last_seen_at FROM host_relations WHERE host_id = $1 AND target_host_id <> $2
			ON CONFLICT (host_id, kind, target_host_id) DO UPDATE SET
				first_seen_at = LEAST(host_relations.first_seen_at, EXCLUDED.first_seen_at),
				last_seen_at = GREATEST(host_relations.last_seen_at, EXCLUDED.last_seen_at)`,
		`INSERT INTO host_relations (kind, host_id, target_host_id, first_seen_at, last_seen_at)
			SELECT kind, host_id, $2, first_seen_at, last_seen_at FROM host_relations WHERE target_host_id = $1 AND host_id <> $2
			ON CONFLICT (host_id, kind, target_host_id) DO UPDATE SET
				first_seen_at = LEAST(host_relations.first_seen_at, EXCLUDED.first_seen_at),
				last_seen_at = GREATEST(host_relations.last_seen_at, EXCLUDED.last_seen_at)`,
		`DELETE FROM host_relations WHERE host_id = $1 OR target_host_id = $1`,
		`INSERT INTO host_networks (host_id, network_id, local_ip)
			SELECT $2, network_id, local_ip FROM host_networks WHERE host_id = $1
			ON CONFLICT (host_id, network_id) DO UPDATE SET local_ip = COALESCE(host_networks.local_ip, EXCLUDED.local_ip)`,
		`DELETE FROM host_networks WHERE host_id = $1`,
	} {
		args := []any{from}
		if strings.Contains(q, "$2") {
			args = append(args, to)
		}
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	if err := mergeMembershipsTx(ctx, tx, from, to); err != nil {
		return err
	}
	// 重写其余主机的 source_host_id (避免自引用), 再用 from 补齐 to 缺失的来源与属性.
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET source_host_id = CASE WHEN id = $2 THEN NULL ELSE $2 END WHERE source_host_id = $1`, from, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts t SET
			source_method = CASE WHEN t.source_method = '' THEN f.source_method ELSE t.source_method END,
			source_host_id = CASE WHEN t.source_host_id IS NULL AND f.source_host_id IS DISTINCT FROM t.id THEN f.source_host_id ELSE t.source_host_id END,
			source_survey_id = COALESCE(t.source_survey_id, f.source_survey_id),
			asn = COALESCE(t.asn, f.asn), asn_name = COALESCE(t.asn_name, f.asn_name),
			country = COALESCE(t.country, f.country), os = COALESCE(t.os, f.os),
			cdn_kind = CASE WHEN t.cdn_kind IS NULL THEN f.cdn_kind ELSE t.cdn_kind END,
			cdn = CASE WHEN t.cdn_kind IS NULL THEN f.cdn ELSE t.cdn END,
			scanned_at = GREATEST(t.scanned_at, f.scanned_at), probed_at = GREATEST(t.probed_at, f.probed_at)
		FROM hosts f WHERE t.id = $2 AND f.id = $1`, from, to); err != nil {
		return err
	}
	if err := mg.localPlane(ctx, from, to); err != nil {
		return err
	}
	mg.m.Hosts[from] = to
	mg.dead.hosts = append(mg.dead.hosts, from)
	mg.res.HostsMerged++
	if assetPairs == nil {
		assetPairs = []any{}
	}
	tx.Record(entry(0, journal.KindHost, from, journal.OpMerged, mg.by, map[string]any{"into": to, "assets": assetPairs}))
	return nil
}

// mergeMembershipsTx 逐组织合并 from 与 to 的成员条目并消除自派生; 若删空后失根则补一条 registered.
func mergeMembershipsTx(ctx context.Context, tx *journal.Tx, from, to int64) error {
	type root struct {
		org            int64
		kind, id, note string
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT ON (organization_id) organization_id, created_by_kind, created_by_id, remark
		FROM organization_hosts WHERE host_id IN ($1, $2) ORDER BY organization_id, (source = 'registered') DESC, id`, from, to)
	if err != nil {
		return err
	}
	var roots []root
	for rows.Next() {
		var r root
		if err := rows.Scan(&r.org, &r.kind, &r.id, &r.note); err != nil {
			rows.Close()
			return err
		}
		roots = append(roots, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, q := range []string{
		`INSERT INTO organization_hosts (organization_id, host_id, source, source_host_id, created_by_kind, created_by_id, remark, created_at)
			SELECT organization_id, $2, source, source_host_id, created_by_kind, created_by_id, remark, created_at
			FROM organization_hosts WHERE host_id = $1 AND source_host_id IS DISTINCT FROM $2
			ON CONFLICT (organization_id, host_id, source_host_id) DO NOTHING`,
		`INSERT INTO organization_hosts (organization_id, host_id, source, source_host_id, created_by_kind, created_by_id, remark, created_at)
			SELECT organization_id, host_id, source, $2, created_by_kind, created_by_id, remark, created_at
			FROM organization_hosts WHERE source_host_id = $1 AND host_id NOT IN ($1, $2)
			ON CONFLICT (organization_id, host_id, source_host_id) DO NOTHING`,
		`DELETE FROM organization_hosts WHERE host_id = $1 OR source_host_id = $1 OR (host_id = $2 AND source_host_id = $2)`,
	} {
		if _, err := tx.ExecContext(ctx, q, from, to); err != nil {
			return err
		}
	}
	for _, r := range roots {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO organization_hosts (organization_id, host_id, source, created_by_kind, created_by_id, remark)
			SELECT $1, $2, 'registered', $3, $4, $5
			WHERE NOT EXISTS (SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2)`, r.org, to, r.kind, r.id, r.note); err != nil {
			return err
		}
	}
	return nil
}

// localPlane 迁移或递归合并被并主机的局部平面 (单方拥有则改键并触发主机重键, 双方拥有则递归合并).
func (mg *merger) localPlane(ctx context.Context, from, to int64) error {
	tx := mg.tx
	localOf := func(host int64) (plane, error) {
		var p plane
		err := tx.QueryRowContext(ctx, `SELECT id, key, organization_id FROM networks WHERE kind = 'local' AND owner_host_id = $1 FOR UPDATE`, host).Scan(&p.ID, &p.Key, &p.Org)
		if errors.Is(err, sql.ErrNoRows) {
			return plane{}, nil
		}
		return p, err
	}
	fl, err := localOf(from)
	if err != nil || fl.ID == 0 {
		return err
	}
	tl, err := localOf(to)
	if err != nil {
		return err
	}
	if tl.ID > 0 {
		if err := mg.network(ctx, fl.ID, tl.ID); err != nil {
			return err
		}
		mg.res.LocalPlanesMerged++
		tx.Record(entry(0, journal.KindNetwork, fl.ID, journal.OpMerged, mg.by, map[string]any{"into": tl.ID}))
		return nil
	}
	key := localPlaneKey(to)
	if _, err := tx.ExecContext(ctx, `UPDATE networks SET owner_host_id = $2, key = $3 WHERE id = $1`, fl.ID, to, key); err != nil {
		return err
	}
	tx.Record(entry(0, journal.KindNetwork, fl.ID, journal.OpUpdated, mg.by, map[string]any{
		"key": map[string]any{"from": fl.Key, "to": key}, "owner_host_id": to,
	}))
	_, err = mg.rekeyHosts(ctx, `UPDATE hosts h SET network_id = h.network_id FROM hosts old
		WHERE h.id = old.id AND h.network_id = $1
		RETURNING h.id, old.key, h.key, h.network_id`, fl.ID)
	return err
}

// purge 迭代删除已归并的主机与平面 (打破主机与局部平面的 RESTRICT 环依赖), 停滞时报错回滚.
func (mg *merger) purge(ctx context.Context) error {
	hosts, nets := mg.dead.hosts, mg.dead.networks
	for len(hosts)+len(nets) > 0 {
		var progressed int64
		res, err := mg.tx.ExecContext(ctx, `DELETE FROM hosts h WHERE h.id = ANY($1) AND NOT EXISTS (SELECT 1 FROM networks n WHERE n.owner_host_id = h.id)`, hosts)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		progressed += n
		res, err = mg.tx.ExecContext(ctx, `DELETE FROM networks n WHERE n.id = ANY($1) AND NOT EXISTS (SELECT 1 FROM hosts h WHERE h.network_id = n.id)`, nets)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		progressed += n
		var left int64
		if err := mg.tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM hosts WHERE id = ANY($1)) + (SELECT count(*) FROM networks WHERE id = ANY($2))`, hosts, nets).Scan(&left); err != nil {
			return err
		}
		if left == 0 {
			return nil
		}
		if progressed == 0 {
			return fmt.Errorf("merge: %d merged hosts or networks are still referenced", left)
		}
	}
	return nil
}

func rewriteIntakeAssetsTx(ctx context.Context, tx *journal.Tx, by journal.Actor, assets map[int64]int64) error {
	if len(assets) == 0 {
		return nil
	}
	var from, to []int64
	for f, t := range assets {
		from, to = append(from, f), append(to, t)
	}
	return rewriteIntakeAssetIDsTx(ctx, tx, by, from, to)
}

func rewriteIntakeAssetIDsTx(ctx context.Context, tx *journal.Tx, by journal.Actor, from, to []int64) error {
	rows, err := tx.QueryContext(ctx, `
		UPDATE fingerprint_intakes fi SET source_asset_ids = (
			SELECT COALESCE(array_agg(v ORDER BY o), '{}') FROM (
				SELECT COALESCE(NULLIF(m.t, 0), u.x) AS v, min(u.o) AS o
				FROM unnest(fi.source_asset_ids) WITH ORDINALITY u(x, o)
				LEFT JOIN unnest($1::bigint[], $2::bigint[]) m(f, t) ON m.f = u.x
				WHERE m.t IS DISTINCT FROM 0
				GROUP BY 1) d)
		WHERE fi.source_asset_ids && $1::bigint[]
		RETURNING fi.id`, from, to)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		tx.Record(entry(0, journal.KindFingerprintIntake, id, journal.OpUpdated, by, map[string]any{"fields": []string{"source_asset_ids"}}))
	}
	return rows.Err()
}

func (s *Service) PreviewMergeNetworks(ctx context.Context, src, dst int64) (NetworkMergePreview, error) {
	if src <= PublicNetworkID || dst <= PublicNetworkID || src == dst {
		return NetworkMergePreview{}, invalidf("source and target must be two distinct private networks")
	}
	ns, err := s.store.GetNetwork(ctx, src)
	if err != nil {
		return NetworkMergePreview{}, err
	}
	nd, err := s.store.GetNetwork(ctx, dst)
	if err != nil {
		return NetworkMergePreview{}, err
	}
	if ns.Kind != NetworkKindPrivate || nd.Kind != NetworkKindPrivate {
		return NetworkMergePreview{}, invalidf("only private networks can be merged")
	}
	if networkOrg(ns) != networkOrg(nd) {
		return NetworkMergePreview{}, InvalidError{Msg: "networks must have the same owner", Key: "network.ownerMismatch"}
	}
	return s.store.previewMerge(ctx, ns, nd)
}
