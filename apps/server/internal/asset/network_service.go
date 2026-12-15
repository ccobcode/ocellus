package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// OwnerOwnerless 筛选无主私网平面.
const OwnerOwnerless = "ownerless"

func networkOrg(n Network) int64 {
	if n.OrganizationID == nil {
		return 0
	}
	return *n.OrganizationID
}

func networkByIDTx(ctx context.Context, q dbtx, id int64) (Network, error) {
	n, err := scanNetwork(q.QueryRowContext(ctx, `SELECT `+networkSelectCols+` FROM networks n WHERE n.id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Network{}, NotFoundError{Msg: fmt.Sprintf("network %d not found", id), Key: "network.notFound", Args: map[string]any{"id": id}}
	}
	return n, err
}

func networkByKeyTx(ctx context.Context, q dbtx, key string) (Network, error) {
	n, err := scanNetwork(q.QueryRowContext(ctx, `SELECT `+networkSelectCols+` FROM networks n WHERE n.key = $1`, key).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Network{}, NotFoundError{Msg: fmt.Sprintf("network %q not found", key), Key: "network.notFound", Args: map[string]any{"network": key}}
	}
	return n, err
}

func keyTaken(n Network) error {
	if n.OrganizationID == nil {
		return ConflictError{Msg: fmt.Sprintf("network %q exists and has no owner: assign it to the organization", n.Key),
			Key: "network.ownerless", Args: map[string]any{"network": n.Key, "network_id": n.ID}}
	}
	return ConflictError{Msg: fmt.Sprintf("network %q belongs to another organization", n.Key),
		Key: "network.keyTaken", Args: map[string]any{"network": n.Key, "organization_id": *n.OrganizationID}}
}

// CreateNetwork 为组织幂等创建私网平面 private:<slug>; 同键归属其余组织或无主时返回 409.
func (s *Service) CreateNetwork(ctx context.Context, by journal.Actor, in NetworkCreateInput) (Network, bool, error) {
	if in.OrganizationID <= 0 {
		return Network{}, false, invalidf("organization_id is required for a private network")
	}
	slug := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(in.Slug), "private:"))
	if slug == "" && strings.TrimSpace(in.Name) != "" {
		slug = slugFingerprintKey(in.Name)
	}
	if !privateSlugRE.MatchString(slug) {
		return Network{}, false, invalidf("network slug %q must be 1 to 63 lowercase letters, digits, '.', '_' or '-'", in.Slug)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = slug
	}
	cidr, err := normalizeCIDR(in.CIDR)
	if err != nil {
		return Network{}, false, err
	}
	key := "private:" + slug
	var n Network
	var created bool
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO networks (key, kind, name, organization_id, cidr, remark)
			VALUES ($1, 'private', $2, $3, $4, $5)
			ON CONFLICT (key) DO NOTHING
			RETURNING id`, key, name, in.OrganizationID, cidr, strings.TrimSpace(in.Remark)).Scan(&id)
		if foreignKeyViolation(err, "networks_organization_id_fkey") {
			return organizationNotFound(in.OrganizationID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			if n, err = networkByKeyTx(ctx, tx, key); err != nil {
				return err
			}
			if networkOrg(n) != in.OrganizationID {
				return keyTaken(n)
			}
			return nil
		}
		if err != nil {
			return err
		}
		created = true
		if n, err = networkByIDTx(ctx, tx, id); err != nil {
			return err
		}
		tx.Record(entry(in.OrganizationID, journal.KindNetwork, id, journal.OpCreated, by, map[string]any{"key": key, "kind": NetworkKindPrivate}))
		return nil
	})
	return n, created, err
}

type AssignResult struct {
	Network  Network `json:"network"`
	Assigned bool    `json:"assigned"`
	Admitted int     `json:"admitted"`
	Already  int     `json:"already"`
	Refused  int     `json:"refused"`
}

// AssignNetwork 将无主私网平面划归组织 (同组织幂等, 已有其余归属返回 409); admitHosts 为真时逐台过闸门登记主机.
func (s *Service) AssignNetwork(ctx context.Context, by journal.Actor, id, orgID int64, admitHosts bool) (AssignResult, error) {
	if orgID <= 0 {
		return AssignResult{}, invalidf("organization_id is required")
	}
	var out AssignResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		p, err := lockPlaneTx(ctx, tx, id, "UPDATE")
		if err != nil {
			return err
		}
		switch {
		case p.Kind == NetworkKindPublic:
			return InvalidError{Msg: "the public network has no owner", Key: "network.public"}
		case p.Kind == NetworkKindLocal:
			return InvalidError{Msg: fmt.Sprintf("network %s is the local plane of a host and follows its host", p.Key), Key: "network.local"}
		case p.Org != nil && *p.Org != orgID:
			return ConflictError{Msg: fmt.Sprintf("network %s already belongs to another organization", p.Key), Key: "network.owned",
				Args: map[string]any{"network": p.Key, "organization_id": *p.Org}}
		case p.Org == nil:
			_, err := tx.ExecContext(ctx, `UPDATE networks SET organization_id = $2 WHERE id = $1`, id, orgID)
			if foreignKeyViolation(err, "networks_organization_id_fkey") {
				return organizationNotFound(orgID)
			}
			if err != nil {
				return err
			}
			out.Assigned = true
			tx.Record(entry(orgID, journal.KindNetwork, id, journal.OpAssigned, by, map[string]any{"via": "operator"}))
		}
		if admitHosts {
			rows, err := tx.QueryContext(ctx, `SELECT id FROM hosts WHERE network_id = $1 ORDER BY id`, id)
			if err != nil {
				return err
			}
			var hostIDs []int64
			for rows.Next() {
				var hid int64
				if err := rows.Scan(&hid); err != nil {
					rows.Close()
					return err
				}
				hostIDs = append(hostIDs, hid)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, hid := range hostIDs {
				res, err := s.AdmitTx(ctx, tx, by, AdmitInput{OrganizationID: orgID, Target: HostRef{ID: hid}, Origin: OriginNetworkAssign})
				switch {
				case err != nil:
					return err
				case res.Refused != nil:
					out.Refused++
				case res.Joined || res.Sourced:
					out.Admitted++
				default:
					out.Already++
				}
			}
		}
		out.Network, err = networkByIDTx(ctx, tx, id)
		return err
	})
	return out, err
}

func localPlaneKey(hostID int64) string { return fmt.Sprintf("local:host:%d", hostID) }

func (s *Service) EnsureLocalPlane(ctx context.Context, by journal.Actor, orgID, hostID int64) (Network, error) {
	var n Network
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		n, err = s.EnsureLocalPlaneTx(ctx, tx, by, orgID, hostID)
		return err
	})
	return n, err
}

// EnsureLocalPlaneTx 幂等创建宿主机局部平面 local:host:<H> (要求宿主机为本组织成员, 局部平面无组织归属).
func (s *Service) EnsureLocalPlaneTx(ctx context.Context, tx *journal.Tx, by journal.Actor, orgID, hostID int64) (Network, error) {
	if orgID <= 0 {
		return Network{}, invalidf("a local plane is used on behalf of an organization")
	}
	h, err := hostByIDTx(ctx, tx, hostID)
	if err != nil {
		return Network{}, err
	}
	if ok, err := isMemberTx(ctx, tx, orgID, hostID); err != nil {
		return Network{}, err
	} else if !ok {
		return Network{}, InvalidError{Msg: fmt.Sprintf("host %s is not in organization %d", h.Key, orgID), Key: "host.notMember", Args: map[string]any{"host": h.Key}}
	}
	key := localPlaneKey(hostID)
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO networks (key, kind, name, owner_host_id) VALUES ($1, 'local', $2, $3)
		ON CONFLICT (key) DO NOTHING
		RETURNING id`, key, "Local ("+h.Key+")", hostID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return networkByKeyTx(ctx, tx, key)
	}
	if err != nil {
		return Network{}, err
	}
	tx.Record(entry(0, journal.KindNetwork, id, journal.OpCreated, by, map[string]any{"key": key, "kind": NetworkKindLocal, "owner_host_id": hostID}))
	return networkByIDTx(ctx, tx, id)
}

type PlaneResult struct {
	Network Network
	Created bool
	Warning string
}

func (s *Service) EnsurePrivatePlane(ctx context.Context, by journal.Actor, orgID int64, key, name, cidr string) (PlaneResult, error) {
	var res PlaneResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		res, err = s.EnsurePrivatePlaneTx(ctx, tx, by, orgID, key, name, cidr)
		return err
	})
	return res, err
}

// EnsurePrivatePlaneTx 幂等创建或补齐本组织私网平面; 归属其余组织或无主时返回 RefusedError.
func (s *Service) EnsurePrivatePlaneTx(ctx context.Context, tx *journal.Tx, by journal.Actor, orgID int64, key, name, cidr string) (PlaneResult, error) {
	if orgID <= 0 {
		return PlaneResult{}, invalidf("a private plane is reported on behalf of an organization")
	}
	key = strings.TrimSpace(key)
	if key == "" || key == PublicNetworkKey || strings.HasPrefix(key, "local:") {
		return PlaneResult{}, invalidf("invalid private network key %q", key)
	}
	if name = strings.TrimSpace(name); name == "" {
		name = key
	}
	var res PlaneResult
	normCIDR, err := normalizeCIDR(cidr)
	if err != nil {
		normCIDR, res.Warning = "", err.Error()
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO networks (key, kind, name, organization_id, cidr) VALUES ($1, 'private', $2, $3, $4)
		ON CONFLICT (key) DO NOTHING
		RETURNING id`, key, name, orgID, normCIDR).Scan(&id)
	if foreignKeyViolation(err, "networks_organization_id_fkey") {
		return PlaneResult{}, organizationNotFound(orgID)
	}
	if err == nil {
		res.Created = true
		tx.Record(entry(orgID, journal.KindNetwork, id, journal.OpCreated, by, map[string]any{"key": key, "kind": NetworkKindPrivate}))
		res.Network, err = networkByIDTx(ctx, tx, id)
		return res, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return PlaneResult{}, err
	}
	n, err := networkByKeyTx(ctx, tx, key)
	if err != nil {
		return PlaneResult{}, err
	}
	p, err := lockPlaneTx(ctx, tx, n.ID, "UPDATE")
	if err != nil {
		return PlaneResult{}, err
	}
	if p.Kind != NetworkKindPrivate {
		return PlaneResult{}, invalidf("network %s is not a private network", key)
	}
	if err := admissibleTx(ctx, tx, orgID, p); err != nil {
		return PlaneResult{}, err
	}
	var fields []string
	if n.CIDR == "" && normCIDR != "" {
		fields = append(fields, "cidr")
	}
	if n.Name == n.Key && name != key {
		fields = append(fields, "name")
	}
	if len(fields) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE networks SET
				cidr = CASE WHEN cidr = '' AND $2 <> '' THEN $2 ELSE cidr END,
				name = CASE WHEN name = key AND $3 <> key THEN $3 ELSE name END
			WHERE id = $1`, n.ID, normCIDR, name); err != nil {
			return PlaneResult{}, err
		}
		tx.Record(entry(orgID, journal.KindNetwork, n.ID, journal.OpUpdated, by, map[string]any{"fields": fields}))
		if n, err = networkByIDTx(ctx, tx, n.ID); err != nil {
			return PlaneResult{}, err
		}
	}
	res.Network = n
	return res, nil
}

func (s *Service) AttachHostNetwork(ctx context.Context, by journal.Actor, orgID, hostID, networkID int64, localIP string) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		return s.AttachHostNetworkTx(ctx, tx, by, orgID, hostID, networkID, localIP)
	})
}

// AttachHostNetworkTx 记录成员主机跨接的平面与接口 IP (平面须对组织可用), 新增或 IP 变更时记录流水.
func (s *Service) AttachHostNetworkTx(ctx context.Context, tx *journal.Tx, by journal.Actor, orgID, hostID, networkID int64, localIP string) error {
	if orgID <= 0 || hostID <= 0 || networkID <= 0 {
		return invalidf("organization_id, host_id and network_id are required")
	}
	var ipArg any
	if strings.TrimSpace(localIP) != "" {
		ip, err := canonicalIP(localIP)
		if err != nil {
			return err
		}
		ipArg = ip
	}
	h, err := hostByIDTx(ctx, tx, hostID)
	if err != nil {
		return err
	}
	if ok, err := isMemberTx(ctx, tx, orgID, hostID); err != nil {
		return err
	} else if !ok {
		return InvalidError{Msg: fmt.Sprintf("host %s is not in organization %d", h.Key, orgID), Key: "host.notMember", Args: map[string]any{"host": h.Key}}
	}
	p, err := lockPlaneTx(ctx, tx, networkID, "SHARE")
	if err != nil {
		return err
	}
	if err := admissibleTx(ctx, tx, orgID, p); err != nil {
		return err
	}
	var before sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT host(local_ip) FROM host_networks WHERE host_id = $1 AND network_id = $2 FOR UPDATE`, hostID, networkID).Scan(&before)
	existed := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var after sql.NullString
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO host_networks (host_id, network_id, local_ip) VALUES ($1, $2, $3::inet)
		ON CONFLICT (host_id, network_id) DO UPDATE SET local_ip = COALESCE(EXCLUDED.local_ip, host_networks.local_ip)
		RETURNING host(local_ip)`, hostID, networkID, ipArg).Scan(&after); err != nil {
		return err
	}
	if existed && before == after {
		return nil
	}
	tx.Record(entry(0, journal.KindHost, hostID, journal.OpUpdated, by, map[string]any{
		"network": map[string]any{"network_id": networkID, "local_ip": after.String},
	}))
	return nil
}

// DeleteNetwork 硬删空平面 (公网不可删, 仍有主机或存活节点返回 409), 同事务清理解绑记录与软删节点.
func (s *Service) DeleteNetwork(ctx context.Context, by journal.Actor, id int64) error {
	if id <= PublicNetworkID {
		return InvalidError{Msg: "the public network cannot be deleted", Key: "network.public"}
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		p, err := lockPlaneTx(ctx, tx, id, "UPDATE")
		if err != nil {
			return err
		}
		var hosts int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM hosts WHERE network_id = $1`, id).Scan(&hosts); err != nil {
			return err
		}
		if hosts > 0 {
			return ConflictError{Msg: fmt.Sprintf("network %s still contains %d hosts", p.Key, hosts), Key: "network.hasHosts", Args: map[string]any{"count": hosts}}
		}
		for _, part := range s.ports.NetworkDeletion {
			if err := part.NetworkDeletingTx(ctx, tx, id, by); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM host_networks WHERE network_id = $1`, id)
		if err != nil {
			return err
		}
		detached, _ := res.RowsAffected()
		if _, err := tx.ExecContext(ctx, `DELETE FROM networks WHERE id = $1`, id); err != nil {
			return err
		}
		org := int64(0)
		if p.Org != nil {
			org = *p.Org
		}
		tx.Record(entry(org, journal.KindNetwork, id, journal.OpDeleted, by, map[string]any{"key": p.Key, "detached_hosts": detached}))
		return nil
	})
}

// visibleToOrganization 定义组织可用平面谓词: 公网, 本组织平面与成员主机的局部平面 (组织 0 仅公网).
const visibleToOrganization = `(n.kind = 'public' OR n.organization_id = $%[1]d OR (n.kind = 'local' AND EXISTS (
	SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $%[1]d AND oh.host_id = n.owner_host_id)))`

// hostInOrganization 定义组织可见主机谓词: 本组织成员, 或位于组织可用非公网平面上的主机.
func hostInOrganization(col string, arg int) string {
	return fmt.Sprintf(`(EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $%[2]d AND oh.host_id = %[1]s)
		OR EXISTS (SELECT 1 FROM hosts vh JOIN networks n ON n.id = vh.network_id
			WHERE vh.id = %[1]s AND n.kind <> 'public' AND `+fmt.Sprintf(visibleToOrganization, arg)+`))`, col, arg)
}

func (s *Service) HostsInOrganization(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT h.id FROM hosts h WHERE h.id = ANY($1) AND `+hostInOrganization("h.id", 2), ids, orgID)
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

func (s *Service) UsableNetworks(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT n.id FROM networks n WHERE n.id = ANY($2) AND `+fmt.Sprintf(visibleToOrganization, 1), orgID, ids)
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

// ListNetworks 分页列出平面 (排序: public, private, local, 同类按 id 倒序); Owner=ownerless 仅列无主私网平面.
func (s *Service) ListNetworks(ctx context.Context, f NetworkFilter) (httpx.Page[Network], error) {
	var w pgdb.Filter
	if f.OrganizationID > 0 {
		w.Add(visibleToOrganization, f.OrganizationID)
	}
	switch f.Owner {
	case "":
	case OwnerOwnerless:
		w.Conds = append(w.Conds, "n.kind = 'private' AND n.organization_id IS NULL")
	default:
		return httpx.Page[Network]{}, invalidf("network owner filter %q is not ownerless", f.Owner)
	}
	if k := strings.ToLower(strings.TrimSpace(f.Kind)); k != "" && k != "all" {
		kinds := strings.Split(k, ",")
		for i, kind := range kinds {
			kinds[i] = strings.TrimSpace(kind)
			if kinds[i] != NetworkKindPublic && kinds[i] != NetworkKindLocal && kinds[i] != NetworkKindPrivate {
				return httpx.Page[Network]{}, invalidf("network kind %q is not public, local or private", f.Kind)
			}
		}
		w.Add("n.kind = ANY($%d)", kinds)
	}
	if len(f.IDs) > 0 {
		w.Add("n.id = ANY($%d)", f.IDs)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		w.Add("(n.key ILIKE $%[1]d OR n.name ILIKE $%[1]d OR n.cidr ILIKE $%[1]d OR EXISTS (SELECT 1 FROM hosts oh WHERE oh.id = n.owner_host_id AND oh.key ILIKE $%[1]d))", pgdb.Contains(q))
	}
	order := "n.id = 1 DESC, n.kind = 'private' DESC, n.id DESC"
	if f.Sort != "" {
		order = pgdb.Order(f.Sort, map[string]string{"updated_at": "n.updated_at"}, "n.id")
	}
	return pgdb.List(ctx, s.store.db, networkSelectCols, "networks n", w, order, f.Limit, f.Offset, scanNetwork)
}

func (s *Service) GetNetwork(ctx context.Context, id int64) (Network, error) {
	return s.store.GetNetwork(ctx, id)
}

func (s *Service) NetworkHostCounts(ctx context.Context, organizationID int64, networkIDs []int64) (map[int64]int64, error) {
	return s.store.NetworkHostCounts(ctx, organizationID, networkIDs)
}

const (
	orgNetworks    = `organization_id = $1`
	orgMemberships = `organization_id = $1`
	orgPaths       = `organization_id = $1`
)

func orgDeletionCounts(ctx context.Context, q dbtx, orgID int64) (map[string]int64, error) {
	var memberships, paths int64
	err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM organization_hosts WHERE `+orgMemberships+`),
		(SELECT count(*) FROM paths WHERE `+orgPaths+`)`, orgID).Scan(&memberships, &paths)
	return map[string]int64{"memberships": memberships, "paths": paths}, err
}

// OrganizationDeletingTx 在组织删除事务内将组织平面置为无主 (保留主机与资产), 返回随外键清理计数与释放平面数.
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, by journal.Actor) (map[string]int64, error) {
	counts, err := orgDeletionCounts(ctx, tx, orgID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE networks SET organization_id = NULL WHERE `+orgNetworks+` RETURNING id, key`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts["ownerless_networks"] = 0
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		counts["ownerless_networks"]++
		tx.Record(entry(0, journal.KindNetwork, id, journal.OpReleased, by, map[string]any{
			"from_organization": orgID, "via": "organization_deleted", "key": key,
		}))
	}
	return counts, rows.Err()
}

type OwnerlessNetwork struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Kind  string `json:"kind"`
	Hosts int64  `json:"hosts"`
}

func (s *Service) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	counts, err := orgDeletionCounts(ctx, s.store.db, orgID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.store.db.QueryContext(ctx, `
		SELECT id, key, kind, (SELECT count(*) FROM hosts h WHERE h.network_id = networks.id)
		FROM networks WHERE `+orgNetworks+` ORDER BY id`, orgID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ownerless := []OwnerlessNetwork{}
	for rows.Next() {
		var r OwnerlessNetwork
		if err := rows.Scan(&r.ID, &r.Key, &r.Kind, &r.Hosts); err != nil {
			return nil, nil, err
		}
		ownerless = append(ownerless, r)
	}
	counts["ownerless_networks"] = int64(len(ownerless))
	return counts, map[string]any{"ownerless_networks": ownerless}, rows.Err()
}
