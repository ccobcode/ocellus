package asset

import (
	"context"
	"fmt"
	"slices"

	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// ListHosts 分页返回主机台账; OrganizationID > 0 时限定组织成员并标注当前排除规则命中状态.
func (s *Service) ListHosts(ctx context.Context, f HostFilter) (httpx.Page[HostRow], error) {
	page, err := s.store.ListHosts(ctx, f)
	if err != nil || f.OrganizationID <= 0 {
		return page, err
	}
	for i := range page.Items {
		addr, _ := hostAddr(page.Items[i].Host)
		m, err := s.ports.Exclusions.MatchExclusion(ctx, f.OrganizationID, rule.ExclusionActionAll, addr)
		if err != nil {
			return httpx.Page[HostRow]{}, err
		}
		page.Items[i].Excluded = m != nil
	}
	return page, nil
}

func (s *Service) HostGroups(ctx context.Context, f HostFilter) (httpx.Page[HostGroup], HostTotals, error) {
	groups, totals, err := s.store.HostGroups(ctx, f)
	if err != nil {
		return httpx.Page[HostGroup]{}, HostTotals{}, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	from := min(max(f.Offset, 0), len(groups))
	to := min(from+limit, len(groups))
	return httpx.Page[HostGroup]{Items: groups[from:to], Total: len(groups)}, totals, nil
}

func (s *Service) GetHost(ctx context.Context, raw string, orgID int64) (*HostDetail, error) {
	return s.store.GetHost(ctx, raw, orgID)
}

// GetMemberHost 读取组织成员主机详情, 非成员返回 404.
func (s *Service) GetMemberHost(ctx context.Context, raw string, orgID int64) (*HostDetail, error) {
	if orgID <= 0 {
		return nil, invalidf("a scoped read needs an organization")
	}
	h, err := s.store.HostByKey(ctx, raw)
	if err != nil {
		return nil, err
	}
	if ok, err := s.IsMember(ctx, orgID, h.ID); err != nil {
		return nil, err
	} else if !ok {
		return nil, NotFoundError{Msg: fmt.Sprintf("host %s is not in this organization; register it to add it", h.Key),
			Key: "host.notMember", Args: map[string]any{"host": h.Key}}
	}
	d, err := s.store.GetHost(ctx, h.Key, orgID)
	if err != nil {
		return nil, err
	}
	return d, s.scopeHostDetail(ctx, d, orgID)
}

// scopeHostDetail 将主机详情裁剪到组织视野: 归属只留本组织, 平面只留组织可用的, 站点只留所在主机对组织可见的;
// 跨主机关联 (同证书, 同图标, 同 ASN) 遍及全部组织, 整体不返回.
func (s *Service) scopeHostDetail(ctx context.Context, d *HostDetail, orgID int64) error {
	d.Host.Organizations = []int64{orgID}
	netIDs := make([]int64, len(d.Networks))
	for i, n := range d.Networks {
		netIDs[i] = n.NetworkID
	}
	usable, err := s.UsableNetworks(ctx, orgID, netIDs)
	if err != nil {
		return err
	}
	d.Networks = slices.DeleteFunc(d.Networks, func(n HostNetwork) bool { return !usable[n.NetworkID] })
	siteIDs := make([]int64, len(d.Sites))
	for i, sr := range d.Sites {
		siteIDs[i] = sr.ID
	}
	visible, err := s.store.sitesInOrganization(ctx, orgID, siteIDs)
	if err != nil {
		return err
	}
	d.Sites = slices.DeleteFunc(d.Sites, func(sr SiteRef) bool { return !visible[sr.ID] })
	d.Related = emptyRelated()
	return nil
}
