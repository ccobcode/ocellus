package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
)

// 成员条目的来源标识 (AdmitInput.Origin), 仅记录于流水.
const (
	OriginRegister        = "register"
	OriginSurvey          = "survey"
	OriginResolve         = "resolve"
	OriginDerive          = "derive"
	OriginFindingRef      = "finding_ref"
	OriginResourceRef     = "resource_ref"
	OriginAsset           = "asset"
	OriginProbeAnchor     = "probe_anchor"
	OriginProbeDiscovered = "probe_discovered"
	OriginProbeExtracted  = "probe_extracted"
	OriginNetworkAssign   = "network_assign"
)

// HostRef 定位一台主机: 按编号, 或按主机键 (<地址> 或 <平面键>/<地址>) 与可选平面编号 (缺省为公网).
type HostRef struct {
	ID        int64
	NetworkID int64
	Key       string
}

// AdmitInput 描述入组织请求: SourceHostID > 0 时按 derived 写入 (来源主机须已是成员); MemberOnly 仅放行已有成员.
type AdmitInput struct {
	OrganizationID int64
	Target         HostRef
	SourceHostID   int64
	MemberOnly     bool
	Method         string
	SourceSurveyID int64
	Origin         string
	Remark         string
}

// AdmitResult 为入组织结果: Joined 表示新加入, Sourced 表示新增来源条目; Refused 非空时未执行写入.
type AdmitResult struct {
	Host     Host
	Joined   bool
	Sourced  bool
	Upgraded bool
	Excluded *rule.Exclusion
	Refused  error
}

type plane struct {
	ID          int64
	Key, Kind   string
	Org         *int64
	OwnerHostID *int64
}

func lockPlaneTx(ctx context.Context, tx *journal.Tx, id int64, strength string) (plane, error) {
	var p plane
	err := tx.QueryRowContext(ctx, `SELECT id, key, kind, organization_id, owner_host_id FROM networks WHERE id = $1 FOR `+strength, id).
		Scan(&p.ID, &p.Key, &p.Kind, &p.Org, &p.OwnerHostID)
	if errors.Is(err, sql.ErrNoRows) {
		return plane{}, NotFoundError{Msg: fmt.Sprintf("network %d not found", id), Key: "network.gone", Args: map[string]any{"id": id}}
	}
	return p, err
}

func isMemberTx(ctx context.Context, q dbtx, orgID, hostID int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2)`, orgID, hostID).Scan(&ok)
	return ok, err
}

// lockMemberTx 检查主机是否为组织成员并以 FOR SHARE 锁定一条成员记录, 与并发移出事务串行.
func lockMemberTx(ctx context.Context, tx *journal.Tx, orgID, hostID int64) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM organization_hosts WHERE organization_id = $1 AND host_id = $2 LIMIT 1 FOR SHARE`, orgID, hostID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func notMemberRefused(orgID, hostID int64) error {
	return RefusedError{Msg: fmt.Sprintf("host %d is not a member of organization %d", hostID, orgID), Key: "host.notMember",
		Args: map[string]any{"host_id": hostID}}
}

func admissibleTx(ctx context.Context, tx *journal.Tx, orgID int64, p plane) error {
	var usable bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM networks n WHERE n.id = $2 AND `+fmt.Sprintf(visibleToOrganization, 1)+`)`,
		orgID, p.ID).Scan(&usable); err != nil || usable {
		return err
	}
	if p.Kind == NetworkKindLocal {
		return RefusedError{Msg: fmt.Sprintf("network %s is the local plane of a host that is not in organization %d: register that host first", p.Key, orgID),
			Key: "network.hostNotMember", Args: map[string]any{"network": p.Key}}
	}
	if p.Org == nil {
		return RefusedError{Msg: fmt.Sprintf("network %s has no owner: assign it to the organization first", p.Key),
			Key: "network.ownerless", Args: map[string]any{"network": p.Key, "network_id": p.ID}}
	}
	return RefusedError{Msg: fmt.Sprintf("network %s belongs to another organization", p.Key),
		Key: "network.foreign", Args: map[string]any{"network": p.Key, "organization_id": *p.Org}}
}

func excludedError(m *rule.Exclusion, addr string) error {
	return RefusedError{Cause: organization.Excluded(addr, *m)}
}

type target struct {
	networkID int64
	addr      string
	isIP      bool
	host      Host
}

func networkIDByKeyTx(ctx context.Context, q dbtx, key string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM networks WHERE key = $1`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, NotFoundError{Msg: fmt.Sprintf("network %q not found", key), Key: "network.notFound", Args: map[string]any{"network": key}}
	}
	return id, err
}

func hostByIDTx(ctx context.Context, q dbtx, id int64) (Host, error) {
	var h Host
	err := scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.id = $1`, id).Scan, &h)
	if errors.Is(err, sql.ErrNoRows) {
		return Host{}, NotFoundError{Msg: fmt.Sprintf("host %d not found", id), Key: "host.gone", Args: map[string]any{"id": id}}
	}
	return h, err
}

func hostAddr(h Host) (string, bool) {
	if h.IP != "" {
		return h.IP, true
	}
	return h.Domain, false
}

func resolveTargetTx(ctx context.Context, q dbtx, ref HostRef) (target, error) {
	if ref.ID > 0 {
		h, err := hostByIDTx(ctx, q, ref.ID)
		if err != nil {
			return target{}, err
		}
		addr, isIP := hostAddr(h)
		return target{networkID: h.NetworkID, addr: addr, isIP: isIP, host: h}, nil
	}
	netKey, addr, isIP, err := SplitHostKey(ref.Key)
	if err != nil {
		return target{}, err
	}
	t := target{networkID: max(ref.NetworkID, PublicNetworkID), addr: addr, isIP: isIP}
	if netKey != "" {
		id, err := networkIDByKeyTx(ctx, q, netKey)
		if err != nil {
			return target{}, err
		}
		if ref.NetworkID > 0 && ref.NetworkID != id {
			return target{}, invalidf("host %s is not in network %d", ref.Key, ref.NetworkID)
		}
		t.networkID = id
	}
	if t.networkID == PublicNetworkID {
		if err := publicAddress(addr, isIP); err != nil {
			return target{}, err
		}
	}
	var h Host
	cond := `h.network_id = $1 AND h.domain = $2`
	if isIP {
		cond = `h.network_id = $1 AND h.ip = $2::inet`
	}
	err = scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE `+cond, t.networkID, addr).Scan, &h)
	switch {
	case err == nil:
		t.host = h
	case !errors.Is(err, sql.ErrNoRows):
		return target{}, err
	}
	return t, nil
}

// lockMembership 对同组织同平面同地址加事务级咨询锁 (主机尚未创建时同样生效).
func lockMembership(ctx context.Context, tx *journal.Tx, orgID, networkID int64, addr string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("organization_host:%d:%d:%s", orgID, networkID, addr))
	return err
}

func (s *Service) recordHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, networkID int64, addr string, isIP bool, method string, srcHost, srcSurvey int64) (Host, bool, error) {
	h, created, err := registerHostTx(ctx, tx, s.store.CDN, networkID, addr, isIP, method, srcHost, srcSurvey)
	if err != nil {
		return Host{}, false, err
	}
	if created {
		detail := map[string]any{"network_id": networkID}
		if m := strings.TrimSpace(method); m != "" {
			detail["method"] = m
		}
		if srcHost > 0 {
			detail["source_host_id"] = srcHost
		}
		tx.Record(entry(0, journal.KindHost, h.ID, journal.OpCreated, by, detail))
	}
	return h, created, nil
}

func (s *Service) Admit(ctx context.Context, by journal.Actor, in AdmitInput) (AdmitResult, error) {
	var res AdmitResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		res, err = s.AdmitTx(ctx, tx, by, in)
		return err
	})
	return res, err
}

// AdmitTx 在调用方事务内校验排除规则与平面准入并幂等写入成员关系 (加锁顺序: 平面 -> 成员条目 -> 地址咨询锁).
func (s *Service) AdmitTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in AdmitInput) (AdmitResult, error) {
	if in.OrganizationID <= 0 {
		return AdmitResult{}, invalidf("admitting a host needs an organization")
	}
	t, err := resolveTargetTx(ctx, tx, in.Target)
	if in.MemberOnly {
		// 非成员统一返回 host.notMember, 避免暴露跨组织或全局存在性.
		member := false
		switch {
		case errors.As(err, new(NotFoundError)):
			err = nil
		case err == nil && t.host.ID > 0:
			member, err = isMemberTx(ctx, tx, in.OrganizationID, t.host.ID)
		}
		if err == nil && !member {
			return AdmitResult{Refused: notMemberRefused(in.OrganizationID, max(in.Target.ID, t.host.ID))}, nil
		}
	}
	if err != nil {
		return AdmitResult{}, err
	}
	m, err := s.ports.Exclusions.MatchExclusionTx(ctx, tx, in.OrganizationID, rule.ExclusionActionAll, t.addr)
	if err != nil {
		return AdmitResult{}, err
	}
	if m != nil {
		return AdmitResult{Host: t.host, Excluded: m, Refused: excludedError(m, t.addr)}, nil
	}
	p, err := lockPlaneTx(ctx, tx, t.networkID, "SHARE")
	if err != nil {
		return AdmitResult{}, err
	}
	if err := admissibleTx(ctx, tx, in.OrganizationID, p); err != nil {
		return AdmitResult{Host: t.host, Refused: err}, nil
	}
	if in.MemberOnly {
		if ok, err := lockMemberTx(ctx, tx, in.OrganizationID, t.host.ID); err != nil || !ok {
			return AdmitResult{Host: t.host, Refused: notMemberRefused(in.OrganizationID, t.host.ID)}, err
		}
	}
	if in.SourceHostID > 0 {
		ok, err := lockMemberTx(ctx, tx, in.OrganizationID, in.SourceHostID)
		switch {
		case err != nil:
			return AdmitResult{}, err
		case !ok:
			return AdmitResult{}, InvalidError{Msg: fmt.Sprintf("source host %d is not in organization %d", in.SourceHostID, in.OrganizationID),
				Key: "host.sourceNotMember", Args: map[string]any{"source_host_id": in.SourceHostID}}
		case in.SourceHostID == t.host.ID:
			return AdmitResult{Host: t.host}, nil
		}
	}
	if err := lockMembership(ctx, tx, in.OrganizationID, t.networkID, t.addr); err != nil {
		return AdmitResult{}, err
	}
	h := t.host
	if h.ID == 0 {
		if h, _, err = s.recordHostTx(ctx, tx, by, t.networkID, t.addr, t.isIP, in.Method, in.SourceHostID, in.SourceSurveyID); err != nil {
			return AdmitResult{}, err
		}
	}
	var before int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM organization_hosts WHERE organization_id = $1 AND host_id = $2`, in.OrganizationID, h.ID).Scan(&before); err != nil {
		return AdmitResult{}, err
	}
	source, sourceHost := SourceRegistered, sql.NullInt64{}
	if in.SourceHostID > 0 {
		source, sourceHost = SourceDerived, sql.NullInt64{Int64: in.SourceHostID, Valid: true}
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO organization_hosts (organization_id, host_id, source, source_host_id, created_by_kind, created_by_id, remark)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (organization_id, host_id, source_host_id) DO NOTHING`,
		in.OrganizationID, h.ID, source, sourceHost, string(by.Kind), by.ID, strings.TrimSpace(in.Remark))
	if foreignKeyViolation(err, "organization_hosts_organization_id_fkey") {
		return AdmitResult{}, organizationNotFound(in.OrganizationID)
	}
	if err != nil {
		return AdmitResult{}, err
	}
	out := AdmitResult{Host: h}
	if n, _ := res.RowsAffected(); n == 0 {
		return out, nil
	}
	added := map[string]any{"source": source}
	if in.SourceHostID > 0 {
		added["source_host_id"] = in.SourceHostID
	}
	if before == 0 {
		out.Joined = true
		detail := map[string]any{"source": source, "origin": in.Origin}
		if in.SourceHostID > 0 {
			detail["source_host_id"] = in.SourceHostID
		}
		tx.Record(entry(in.OrganizationID, journal.KindHost, h.ID, journal.OpJoined, by, detail))
		return out, nil
	}
	out.Sourced, out.Upgraded = true, source == SourceRegistered
	tx.Record(entry(in.OrganizationID, journal.KindHost, h.ID, journal.OpSourced, by, map[string]any{
		"added": []any{added}, "upgraded": out.Upgraded, "origin": in.Origin,
	}))
	return out, nil
}

func (s *Service) RecordHost(ctx context.Context, by journal.Actor, in HostRegisterInput) (Host, bool, error) {
	var h Host
	var created bool
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		h, created, err = s.RecordHostTx(ctx, tx, by, in)
		return err
	})
	return h, created, err
}

// RecordHostTx 在调用方事务内登记全局主机而不创建组织成员关系, 供独立测绘使用.
func (s *Service) RecordHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in HostRegisterInput) (Host, bool, error) {
	t, err := resolveTargetTx(ctx, tx, HostRef{NetworkID: in.NetworkID, Key: in.Key})
	if err != nil {
		return Host{}, false, err
	}
	if t.host.ID > 0 {
		return t.host, false, nil
	}
	if _, err := lockPlaneTx(ctx, tx, t.networkID, "KEY SHARE"); err != nil {
		return Host{}, false, err
	}
	return s.recordHostTx(ctx, tx, by, t.networkID, t.addr, t.isIP, in.SourceMethod, in.SourceHostID, in.SourceSurveyID)
}

func (s *Service) HostByID(ctx context.Context, id int64) (Host, error) {
	return hostByIDTx(ctx, s.store.db, id)
}

func (s *Service) HostByKey(ctx context.Context, raw string) (Host, error) {
	return s.store.HostByKey(ctx, raw)
}

func (s *Service) IsMember(ctx context.Context, orgID, hostID int64) (bool, error) {
	return isMemberTx(ctx, s.store.db, orgID, hostID)
}

// RemoveResult 中 Left 为全部条目被移除的主机, Pruned 为保留成员资格但来源条目减少的主机.
type RemoveResult struct {
	Left   []Host `json:"left"`
	Pruned []Host `json:"pruned"`
}

// RemoveHost 移除主机成员关系并迭代清理失主局部平面成员与不可达 derived 条目, 通知参与方并记录流水 (主机与资产本体保留).
func (s *Service) RemoveHost(ctx context.Context, by journal.Actor, orgID int64, hostKey string) (RemoveResult, error) {
	if orgID <= 0 {
		return RemoveResult{}, invalidf("removing a host needs an organization")
	}
	h, err := s.store.HostByKey(ctx, hostKey)
	if err != nil {
		return RemoveResult{}, err
	}
	var out RemoveResult
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		addr, _ := hostAddr(h)
		if err := lockMembership(ctx, tx, orgID, h.NetworkID, addr); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM organization_hosts WHERE organization_id = $1 AND host_id = $2`, orgID, h.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return NotFoundError{Msg: fmt.Sprintf("host %s does not belong to organization %d", h.Key, orgID), Key: "host.notMember", Args: map[string]any{"host": h.Key}}
		}
		left := []int64{h.ID}
		via := map[int64]string{h.ID: "removed"}
		removed := map[int64][]any{}
		var touched []int64
		for frontier := []int64{h.ID}; len(frontier) > 0; {
			onLocal, err := int64Rows(tx.QueryContext(ctx, `
				DELETE FROM organization_hosts oh USING hosts x, networks n
				WHERE oh.organization_id = $1 AND oh.host_id = x.id AND x.network_id = n.id AND n.kind = 'local' AND n.owner_host_id = ANY($2)
				RETURNING oh.host_id`, orgID, frontier))
			if err != nil {
				return err
			}
			rows, err := tx.QueryContext(ctx, `
				WITH RECURSIVE rooted(host_id) AS (
					SELECT host_id FROM organization_hosts WHERE organization_id = $1 AND source = 'registered'
					UNION
					SELECT oh.host_id FROM organization_hosts oh JOIN rooted r ON oh.source_host_id = r.host_id WHERE oh.organization_id = $1
				)
				DELETE FROM organization_hosts oh
				WHERE oh.organization_id = $1 AND oh.source = 'derived'
				  AND NOT EXISTS (SELECT 1 FROM rooted r WHERE r.host_id = oh.source_host_id)
				RETURNING oh.host_id, oh.source_host_id`, orgID)
			if err != nil {
				return err
			}
			var unrooted []int64
			for rows.Next() {
				var hostID, sourceID int64
				if err := rows.Scan(&hostID, &sourceID); err != nil {
					rows.Close()
					return err
				}
				if removed[hostID] == nil {
					touched = append(touched, hostID)
				}
				unrooted = append(unrooted, hostID)
				removed[hostID] = append(removed[hostID], map[string]any{"source": SourceDerived, "source_host_id": sourceID})
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			frontier = nil
			for _, group := range []struct {
				ids []int64
				via string
			}{{onLocal, "local_plane"}, {unrooted, "unrooted"}} {
				for _, id := range group.ids {
					if _, gone := via[id]; gone {
						continue
					}
					member, err := isMemberTx(ctx, tx, orgID, id)
					if err != nil {
						return err
					}
					if !member {
						via[id] = group.via
						left = append(left, id)
						frontier = append(frontier, id)
					}
				}
			}
		}
		var pruned []int64
		for _, id := range touched {
			if _, gone := via[id]; !gone {
				pruned = append(pruned, id)
			}
		}
		for _, p := range s.ports.HostLeaving {
			if err := p.HostsLeavingTx(ctx, tx, orgID, left, by); err != nil {
				return err
			}
		}
		for _, id := range left {
			tx.Record(entry(orgID, journal.KindHost, id, journal.OpLeft, by, map[string]any{"via": via[id]}))
		}
		for _, id := range pruned {
			tx.Record(entry(orgID, journal.KindHost, id, journal.OpSourced, by, map[string]any{"removed": removed[id]}))
		}
		if out.Left, err = hostsTx(ctx, tx, left); err != nil {
			return err
		}
		out.Pruned, err = hostsTx(ctx, tx, pruned)
		return err
	})
	return out, err
}

func int64Rows(rows *sql.Rows, err error) ([]int64, error) {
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
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func hostsTx(ctx context.Context, q dbtx, ids []int64) ([]Host, error) {
	out := []Host{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT `+hostCols+` FROM hosts h WHERE h.id = ANY($1)`, ids)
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
	for _, id := range ids {
		if h, ok := byID[id]; ok {
			out = append(out, h)
		}
	}
	return out, rows.Err()
}

// RelateTx 写入主机关系 (a/aaaa/origin/cname/cert): 新建记录 host.updated, 已存在仅刷新 last_seen_at.
func (s *Service) RelateTx(ctx context.Context, tx *journal.Tx, by journal.Actor, kind string, hostID, targetHostID int64) error {
	if !relationKinds[kind] {
		return invalidf("host relation %q is not supported (want a, aaaa, cname, cert or origin)", kind)
	}
	if hostID == targetHostID {
		return invalidf("a host relation needs two distinct hosts")
	}
	hosts, err := hostsTx(ctx, tx, []int64{hostID, targetHostID})
	if err != nil {
		return err
	}
	if len(hosts) != 2 {
		return notFoundf("host relation %s needs two existing, distinct hosts", kind)
	}
	from, to := hosts[0], hosts[1]
	if kind != RelationCert && from.Kind != HostKindDomain {
		return invalidf("host relation %s starts at a domain, not %s", kind, from.Key)
	}
	if wantDomain := kind == RelationCNAME || kind == RelationCert; (to.Kind == HostKindDomain) != wantDomain {
		if wantDomain {
			return invalidf("a %s relation points at a domain, not %s", kind, to.Key)
		}
		return invalidf("a %s relation points at an IP, not %s", kind, to.Key)
	}
	var inserted bool
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO host_relations (kind, host_id, target_host_id) VALUES ($1, $2, $3)
		ON CONFLICT (host_id, kind, target_host_id) DO UPDATE SET last_seen_at = now()
		RETURNING xmax = 0`, kind, hostID, targetHostID).Scan(&inserted); err != nil {
		return err
	}
	if inserted {
		tx.Record(entry(0, journal.KindHost, hostID, journal.OpUpdated, by, map[string]any{
			"relation": map[string]any{"kind": kind, "target_host_id": targetHostID},
		}))
	}
	return nil
}

func (s *Service) MarkScannedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET scanned_at = now() WHERE id = $1 AND ip IS NOT NULL`, hostID)
	return err
}

func (s *Service) MarkProbedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET probed_at = now() WHERE id = $1 AND domain IS NOT NULL`, hostID)
	return err
}
