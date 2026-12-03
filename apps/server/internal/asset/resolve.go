package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
)

type NetworkQuery struct {
	OrganizationID int64
	// Address 为不含端口的主机部分 (IP, 域名或 unix:// 套接字).
	Address string
	HostID  int64
	// Public 为真时经服务商接口直达 (见 dialer.ViaProviderAPI), 固定解析为公网.
	Public bool
	// NetworkID 为显式指定的平面, 须对组织可见且与绑定主机兼容.
	NetworkID int64
	// Current 为资源当前平面, 满足 NetworkID 约束时沿用, 否则重新推导.
	Current int64
}

// ResolveNetworkTx 按优先级推导资源地址所在网络平面, 无法确定时返回 0:
//   - 显式 NetworkID 校验通过后直接使用; Current 满足约束时沿用;
//   - Public 为真时返回公网;
//   - 主机内作用域地址 (回环, unix 套接字, 链路本地等) 使用绑定主机的局部平面 (按需创建), 未绑定成员主机时返回 0;
//   - 绑定主机时使用该主机所在平面;
//   - 其余情况: 公网存在同址主机或非私网 IP 返回公网; 私网 IP 在组织私网内恰匹配单台主机时返回该私网, 否则返回 0.
func (s *Service) ResolveNetworkTx(ctx context.Context, tx *journal.Tx, by journal.Actor, q NetworkQuery) (int64, error) {
	if q.NetworkID > 0 {
		return s.checkNetworkTx(ctx, tx, q.NetworkID, q)
	}
	if q.Current > 0 {
		id, err := s.checkNetworkTx(ctx, tx, q.Current, q)
		var invalid InvalidError
		if err == nil || !errors.As(err, &invalid) {
			return id, err
		}
	}
	if q.Public {
		return PublicNetworkID, nil
	}
	addr := strings.Trim(strings.TrimSpace(q.Address), "[]")
	if dialer.HostScopedAddress(addr) {
		if q.HostID <= 0 {
			return 0, nil
		}
		h, err := hostByIDTx(ctx, tx, q.HostID)
		if err != nil {
			return 0, err
		}
		if n, err := networkByIDTx(ctx, tx, h.NetworkID); err != nil {
			return 0, err
		} else if n.Kind == NetworkKindLocal {
			return n.ID, nil
		}
		if ok, err := isMemberTx(ctx, tx, q.OrganizationID, q.HostID); err != nil || !ok {
			return 0, err
		}
		n, err := s.EnsureLocalPlaneTx(ctx, tx, by, q.OrganizationID, q.HostID)
		if err != nil {
			return 0, err
		}
		return n.ID, nil
	}
	if q.HostID > 0 {
		h, err := hostByIDTx(ctx, tx, q.HostID)
		if err != nil {
			return 0, err
		}
		return max(h.NetworkID, PublicNetworkID), nil
	}
	if addr == "" {
		return 0, nil
	}
	found, err := hostsAcrossNetworks(ctx, tx, q.OrganizationID, addr)
	if err != nil {
		return 0, err
	}
	ip, ipErr := netip.ParseAddr(addr)
	private := ipErr == nil && ip.Unmap().IsPrivate()
	if (len(found) > 0 && found[0].NetworkID == PublicNetworkID) || !private {
		return PublicNetworkID, nil
	}
	if len(found) == 1 {
		return found[0].NetworkID, nil
	}
	return 0, nil
}

func (s *Service) checkNetworkTx(ctx context.Context, tx *journal.Tx, id int64, q NetworkQuery) (int64, error) {
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM networks n WHERE n.id = $2 AND `+fmt.Sprintf(visibleToOrganization, 1)+`)`,
		q.OrganizationID, id).Scan(&ok); err != nil {
		return 0, err
	}
	if !ok {
		return 0, InvalidError{Msg: fmt.Sprintf("network %d is not a network of organization %d", id, q.OrganizationID),
			Key: "network.notUsable", Args: map[string]any{"network_id": id}}
	}
	if q.HostID <= 0 {
		return id, nil
	}
	h, err := hostByIDTx(ctx, tx, q.HostID)
	if err != nil {
		return 0, err
	}
	if h.NetworkID == id {
		return id, nil
	}
	var owner sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT owner_host_id FROM networks WHERE id = $1 AND kind = 'local'`, id).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if owner.Valid && owner.Int64 == q.HostID {
		return id, nil
	}
	return 0, InvalidError{Msg: fmt.Sprintf("network %d is neither the network of host %s nor its local plane", id, h.Key),
		Key: "network.hostMismatch", Args: map[string]any{"host": h.Key}}
}

func hostsAcrossNetworks(ctx context.Context, q dbtx, organizationID int64, rawAddr string) ([]Host, error) {
	_, addr, isIP, err := SplitHostKey(rawAddr)
	if err != nil || addr == "" {
		return nil, nil
	}
	cond := `h.domain = $2`
	if isIP {
		cond = `h.ip = $2::inet`
	}
	rows, err := q.QueryContext(ctx, `
		SELECT h.id, h.network_id FROM hosts h JOIN networks n ON n.id = h.network_id
		WHERE (n.kind = 'public' OR ($1 > 0 AND n.organization_id = $1 AND n.kind = 'private')) AND `+cond+`
		ORDER BY n.id = 1 DESC, n.id`, organizationID, addr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		var h Host
		if err := rows.Scan(&h.ID, &h.NetworkID); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
