package asset

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

// RefResult 是资源与漏洞引用的解析结果. Refused 非空表示闸门拒绝关联, 调用方仅保留原始文本引用.
type RefResult struct {
	Ref     string
	Asset   *Asset
	HostID  int64
	Refused error
}

// ResolveRefTx 在事务内解析主机或资产引用: ID 引用 (ocellus:host:<id> 或资产 ID) 仅匹配当前组织成员范围, 未命中则置 Refused;
// 地址引用经入组织闸门接纳, 缺失的 host:port 或 URL 幂等建档. 闸门拒绝记入 Refused 并返回 nil error, 格式非法返回错误.
func (s *Service) ResolveRefTx(ctx context.Context, tx *journal.Tx, by journal.Actor, orgID, networkID int64, raw, origin string) (RefResult, error) {
	raw = strings.TrimSpace(raw)
	out := RefResult{Ref: raw}
	admit := func(ref HostRef, memberOnly bool) error {
		res, err := s.AdmitTx(ctx, tx, by, AdmitInput{OrganizationID: orgID, Target: ref, MemberOnly: memberOnly, Origin: origin})
		if err != nil {
			return err
		}
		out.Refused = res.Refused
		if res.Refused == nil {
			out.HostID = res.Host.ID
		}
		return nil
	}
	if rest, ok := strings.CutPrefix(raw, "ocellus:host:"); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id <= 0 {
			return out, invalidf("host reference %q must be ocellus:host:<id>", raw)
		}
		return out, admit(HostRef{ID: id}, true)
	}
	t, err := ParseAssetRef(raw)
	if err != nil {
		_, addr, isIP, herr := SplitHostKey(raw)
		if herr != nil {
			return out, err
		}
		ref := HostRef{NetworkID: networkID, Key: raw}
		// 单段主机名仅匹配已登记主机, 避免将短编号误建为新主机.
		if !isIP && !strings.Contains(addr, ".") {
			if tg, terr := resolveTargetTx(ctx, tx, ref); terr != nil || tg.host.ID == 0 {
				return out, err
			}
		}
		return out, admit(ref, false)
	}
	var rows []Asset
	switch {
	case t.ID > 0:
		rows, err = queryAssets(ctx, tx, `WHERE id = $1`, t.ID)
	case networkID > 0:
		rows, err = queryAssets(ctx, tx, `WHERE host = $1 AND port = $2 AND transport = $3 AND network_id = $4`, t.Host, t.Port, t.Transport, networkID)
	default:
		rows, err = queryAssets(ctx, tx, `WHERE host = $1 AND port = $2 AND transport = $3`, t.Host, t.Port, t.Transport)
	}
	if err != nil {
		return out, err
	}
	if len(rows) > 0 {
		if err := admit(HostRef{ID: rows[0].HostID}, t.ID > 0); err != nil || out.Refused != nil {
			return out, err
		}
		out.Asset = &rows[0]
		return out, nil
	}
	if t.ID > 0 {
		out.Refused = RefusedError{Msg: fmt.Sprintf("asset %d is not on a host of organization %d", t.ID, orgID), Key: "host.notMember",
			Args: map[string]any{"asset_id": t.ID}}
		return out, nil
	}
	o := Observation{NetworkID: networkID, Port: t.Port, Transport: t.Transport, Protocol: t.Protocol}
	if t.Protocol == "https" {
		o.Security = "tls"
	}
	if t.IsIP {
		ip := t.Host
		o.IP = &ip
	} else {
		o.Hostname = t.Host
	}
	res, err := s.UpsertAssetTx(ctx, tx, by, AssetWrite{OrganizationID: orgID, Observation: o, Origin: origin})
	var refused RefusedError
	if errors.As(err, &refused) {
		out.Refused = err
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Asset, out.HostID = &res.Asset, res.Asset.HostID
	return out, nil
}

func (s *Service) Hosts(ctx context.Context, ids []int64) ([]Host, error) {
	return s.store.Hosts(ctx, ids)
}

// HostPlanes 返回各主机所在平面, 经 host_networks 接入的平面与自身局部平面的去重升序集合.
func (s *Service) HostPlanes(ctx context.Context, hostIDs []int64) (map[int64][]int64, error) {
	return s.store.HostPlanes(ctx, hostIDs)
}

func (s *Service) MultiPlaneHostIDs(ctx context.Context, networkIDs []int64) ([]int64, error) {
	return s.store.MultiPlaneHostIDs(ctx, networkIDs)
}

func (s *Service) FindHostInNetwork(ctx context.Context, networkID int64, addr string) (*Host, error) {
	return s.store.FindHostInNetwork(ctx, networkID, addr)
}

func (s *Service) FindHostsAcrossNetworks(ctx context.Context, orgID int64, addr string) ([]Host, error) {
	return s.store.FindHostsAcrossNetworks(ctx, orgID, addr)
}

func (s *Service) CountAssets(ctx context.Context, hostIDs []int64) (int64, error) {
	return s.store.CountAssets(ctx, hostIDs)
}

func (s *Service) HostAssets(ctx context.Context, hostID int64, limit int) ([]Asset, int64, error) {
	return s.store.HostAssets(ctx, hostID, limit)
}

func (s *Service) HostOrganizations(ctx context.Context, hostID int64) ([]int64, error) {
	return s.store.HostOrganizations(ctx, hostID)
}

func (s *Service) HostRow(ctx context.Context, hostID, orgID int64) (HostRow, error) {
	return s.store.HostRow(ctx, hostID, orgID)
}

func (s *Service) HostNetworksOf(ctx context.Context, hostID int64) ([]HostNetwork, error) {
	return s.store.HostNetworksOf(ctx, hostID)
}

func (s *Service) LocalNetworkOfHost(ctx context.Context, hostID int64) (*Network, error) {
	return s.store.LocalNetworkOfHost(ctx, hostID)
}

func (s *Service) NetworkByKey(ctx context.Context, key string) (Network, error) {
	return s.store.NetworkByKey(ctx, key)
}

func (s *Service) AssetAt(ctx context.Context, t AssetTarget) (*Asset, error) {
	return s.store.AssetAt(ctx, t)
}

func (s *Service) Asset(ctx context.Context, id int64) (Asset, error) { return s.store.Asset(ctx, id) }

func (s *Service) Stats(ctx context.Context) (StatsOverview, error) { return s.store.Stats(ctx) }

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, kind string, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, kind, ids)
}
