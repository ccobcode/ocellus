package asset

import (
	"context"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
)

func (s *Service) FindHostTx(ctx context.Context, tx *journal.Tx, networkID int64, addr string) (Host, bool, error) {
	h, err := findHostInNetwork(ctx, tx, networkID, addr)
	if err != nil || h == nil {
		return Host{}, false, err
	}
	return *h, true, nil
}

func (s *Service) HostTx(ctx context.Context, tx *journal.Tx, id int64) (Host, error) {
	return hostByIDTx(ctx, tx, id)
}

func (s *Service) MemberTx(ctx context.Context, tx *journal.Tx, orgID, hostID int64) (bool, error) {
	return isMemberTx(ctx, tx, orgID, hostID)
}

// MemberByAddressTx 在事务内按地址定位唯一本组织成员主机: networkID > 0 时仅查该平面, 否则查公网与本组织私网, 多个成员匹配时返回 0.
func (s *Service) MemberByAddressTx(ctx context.Context, tx *journal.Tx, orgID, networkID int64, addr string) (int64, error) {
	var hosts []Host
	if networkID > 0 {
		h, err := findHostInNetwork(ctx, tx, networkID, addr)
		if err != nil || h == nil {
			return 0, err
		}
		hosts = []Host{*h}
	} else {
		var err error
		if hosts, err = findHostsAcrossNetworks(ctx, tx, orgID, addr); err != nil {
			return 0, err
		}
	}
	var found int64
	for _, h := range hosts {
		ok, err := isMemberTx(ctx, tx, orgID, h.ID)
		if err != nil {
			return 0, err
		}
		if ok {
			if found > 0 {
				return 0, nil
			}
			found = h.ID
		}
	}
	return found, nil
}

func (s *Service) ResolvedTx(ctx context.Context, tx *journal.Tx, domainID int64) ([]Host, error) {
	return resolvedHosts(ctx, tx, domainID)
}

// JoinedFromTx 在事务内查询 since 起由 sourceHostID 派生加入 orgID 的主机键 (按加入时间升序, 限 limit 条) 及总数.
func (s *Service) JoinedFromTx(ctx context.Context, tx *journal.Tx, orgID, sourceHostID int64, since time.Time, limit int) ([]string, int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT h.key, count(*) OVER () FROM organization_hosts oh JOIN hosts h ON h.id = oh.host_id
		WHERE oh.organization_id = $1 AND oh.source = 'derived' AND oh.source_host_id = $2 AND oh.created_at >= $3
		ORDER BY oh.created_at, oh.id LIMIT $4`, orgID, sourceHostID, since, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var keys []string
	total := 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key, &total); err != nil {
			return nil, 0, err
		}
		keys = append(keys, key)
	}
	return keys, total, rows.Err()
}

func (s *Service) WebPortsTx(ctx context.Context, tx *journal.Tx, hostID int64) ([]int, error) {
	return webPorts(ctx, tx, hostID)
}

func (s *Service) HasAssetTx(ctx context.Context, tx *journal.Tx, hostID int64, port int) (bool, error) {
	return hasAsset(ctx, tx, hostID, port)
}

func (s *Service) CountAssetsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (int64, error) {
	return countAssets(ctx, tx, hostIDs)
}

func (s *Service) OrganizationNetworksTx(ctx context.Context, tx *journal.Tx, orgID int64) ([]int64, error) {
	return organizationNetworks(ctx, tx, orgID)
}

func (s *Service) OrganizationNetworks(ctx context.Context, orgID int64) ([]int64, error) {
	return organizationNetworks(ctx, s.store.db, orgID)
}

func organizationNetworks(ctx context.Context, q querier, orgID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM networks WHERE `+orgNetworks+` ORDER BY id`, orgID)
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

// HostOrganizationsTx 在事务内查询各主机当前的成员组织; 作为包级函数提供, 供 Service 构造前初始化的 Motive 路由使用.
func HostOrganizationsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (map[int64][]int64, error) {
	return hostOrganizations(ctx, tx, hostIDs)
}

// hostOrganizations 查询各主机当前的成员组织 (组织 id 升序).
func hostOrganizations(ctx context.Context, q querier, hostIDs []int64) (map[int64][]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT host_id, organization_id FROM organization_hosts WHERE host_id = ANY($1)
		GROUP BY host_id, organization_id ORDER BY host_id, organization_id`, hostIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var host, org int64
		if err := rows.Scan(&host, &org); err != nil {
			return nil, err
		}
		out[host] = append(out[host], org)
	}
	return out, rows.Err()
}

func (s *Service) AssetsInOrg(ctx context.Context, orgID int64, ids []int64) ([]int64, error) {
	rows, err := s.store.db.QueryContext(ctx, `
		SELECT a.id FROM assets a WHERE a.id = ANY($2)
			AND EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $1 AND oh.host_id = a.host_id)
		ORDER BY a.id`, orgID, ids)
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

// NetworksByID 按 ID 批量读取网络平面, 跳过缺失项.
func (s *Service) NetworksByID(ctx context.Context, ids []int64) (map[int64]Network, error) {
	out := map[int64]Network{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT `+networkSelectCols+` FROM networks n WHERE n.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNetwork(rows.Scan)
		if err != nil {
			return nil, err
		}
		out[n.ID] = n
	}
	return out, rows.Err()
}

// VisibleNetworks 不分页返回组织可见的全部平面 (公网, 组织私网及成员主机的局部平面; orgID 为 0 时返回全部).
func (s *Service) VisibleNetworks(ctx context.Context, orgID int64) ([]Network, error) {
	return s.store.ListNetworks(ctx, NetworkFilter{OrganizationID: orgID})
}
