package probe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

// backfill 协调探针结算时的跨领域幂等回填, 写入均以 system:probe:<id> 署名.
// 每次写入前校验并续期租约; 4xx 领域拒绝记入 skipped 继续执行, 5xx 或租约丢失则中止以供节点重试或放弃.
type backfill struct {
	s        *Service
	p        Probe
	resource ResourceMeta
	by       Attribution
	anchor   *HostNode
	executor int64
	stop     error

	netIDByKey  map[string]int64
	unavailable map[string]string
	primaryLAN  int64
	localPfx    []netip.Prefix

	networks, observations, hosts, resourcesAdded, resourcesSkipped int
	skipped                                                         []map[string]string
	skippedNetworks                                                 []map[string]string

	newResources []int64
	observed     []Observed
	joined       []Admission
	planeKeys    []string
}

func (b *backfill) fail(step, target string, err error) {
	var status interface{ HTTPStatus() int }
	if errors.As(err, &status) && status.HTTPStatus() < 500 {
		b.skip(target, step+": "+err.Error())
		return
	}
	slog.Warn("probe backfill step failed; the completion is retried", "probe_id", b.p.ID, "step", step, "target", target, "err", err)
	if b.stop == nil {
		b.stop = fmt.Errorf("probe %d backfill %s %s: %w", b.p.ID, step, target, err)
	}
}

func (b *backfill) live(ctx context.Context) bool {
	if b.stop != nil {
		return false
	}
	if _, err := b.s.store.hold(ctx, b.executor, b.p.ID, nil); err != nil {
		if !errors.As(err, new(LeaseLostError)) {
			err = fmt.Errorf("probe %d backfill: renew the lease: %w", b.p.ID, err)
		}
		b.stop = err
		return false
	}
	return true
}

func (b *backfill) skip(target, reason string) {
	b.skipped = append(b.skipped, map[string]string{"target": target, "reason": reason})
}

func (b *backfill) admitted(adm Admission) {
	if adm.Joined && adm.Host != nil && !slices.ContainsFunc(b.joined, func(x Admission) bool { return x.Host.ID == adm.Host.ID }) {
		b.joined = append(b.joined, adm)
	}
}

func (b *backfill) ensured(key string) {
	if !slices.Contains(b.planeKeys, key) {
		b.planeKeys = append(b.planeKeys, key)
	}
}

// reportItems 限制 probe.finished 流水 detail 中各类列表的条目上限, 超出部分记入 *_omitted.
const reportItems = 25

func (b *backfill) report(summary string, d map[string]any) {
	d["summary"] = summary
	if n := len(b.newResources); n > 0 {
		d["resources"] = b.newResources[:min(n, reportItems)]
		if n > reportItems {
			d["resources_omitted"] = n - reportItems
		}
	}
	if b.resourcesSkipped > 0 {
		d["known_resources"] = b.resourcesSkipped
	}
	var assets []map[string]any
	omitted := map[string]int{}
	shown := map[bool]int{}
	for _, a := range b.observed {
		if shown[a.Created] >= reportItems {
			if a.Created {
				omitted["created"]++
			} else {
				omitted["updated"]++
			}
			continue
		}
		shown[a.Created]++
		assets = append(assets, map[string]any{"asset_id": a.AssetID, "label": a.Label, "protocol": a.Protocol, "created": a.Created})
	}
	if len(assets) > 0 {
		d["assets"] = assets
	}
	if len(omitted) > 0 {
		d["assets_omitted"] = omitted
	}
	var hosts []map[string]any
	for _, h := range b.joined[:min(len(b.joined), reportItems)] {
		item := map[string]any{"host_id": h.Host.ID, "host": h.Host.Key}
		if h.SurveyID > 0 {
			item["survey_id"] = h.SurveyID
		}
		hosts = append(hosts, item)
	}
	if len(hosts) > 0 {
		d["hosts"] = hosts
	}
	if n := len(b.joined); n > reportItems {
		d["hosts_omitted"] = n - reportItems
	}
	if n := len(b.planeKeys); n > 0 {
		d["networks"] = b.planeKeys[:min(n, reportItems)]
		if n > reportItems {
			d["networks_omitted"] = n - reportItems
		}
	}
}

// Complete 结算探针并执行标准回填 (锚定主机 -> 写入资源结论 -> 物化平面 -> 发现主机 -> 端点观测 -> 次生资源 -> 结单).
// 回填步骤以 system:probe:<id> 署名, probe.finished 流水保留原发起人; 任意非领域错误中止结算以供节点重试.
func (s *Service) Complete(ctx context.Context, nodeID, probeID int64, res nodeapi.ProbeResult) error {
	p, err := s.store.hold(ctx, nodeID, probeID, nil)
	if err != nil {
		return err
	}
	resource, err := s.topo.GetResource(ctx, p.ResourceID)
	if err != nil {
		var nf NotFoundError
		if errors.As(err, &nf) {
			s.finishHeld(ctx, p.originator(), p, nodeID, "the resource was deleted")
			return LeaseLostError{ProbeID: probeID}
		}
		return err
	}
	b := &backfill{s: s, p: p, resource: resource, by: Attribution{Actor: BackfillActor(p.ID), Executor: journal.ID(nodeID)}, executor: nodeID,
		netIDByKey: map[string]int64{"": publicNetID, "public": publicNetID}, unavailable: map[string]string{}}
	// 预检指纹: 资源在领取后被修改时跳过锚定准入, RecordProbeOutcome 事务内会再次校验.
	stale := false
	if p.resourceFingerprint != "" {
		if fp, err := s.resources.Fingerprint(ctx, resource.ID); err == nil && fp != p.resourceFingerprint {
			stale = true
		}
	}
	if !stale {
		b.anchorHost(ctx, res.Valid)
	}

	var anchorID *int64
	if b.anchor != nil {
		id := b.anchor.ID
		anchorID = &id
		if b.anchor.NetworkID > 0 {
			b.netIDByKey["anchor"] = b.anchor.NetworkID
		}
	}
	if b.live(ctx) {
		applied, err := s.resources.RecordProbeOutcome(ctx, b.by, resource.ID, ProbeOutcome{Valid: res.Valid, Summary: res.Summary, HostID: anchorID,
			ExpectFingerprint: p.resourceFingerprint})
		if err != nil {
			b.fail("outcome", journal.ID(resource.ID), err)
		}
		stale = stale || (err == nil && !applied)
	}
	if res.Valid && !stale {
		b.planes(ctx, res.Networks)
		cfg, err := s.store.EffectiveSettings(ctx, p.OrganizationID)
		if err != nil {
			b.fail("settings", "", err)
		}
		b.discovered(ctx, res.Hosts, cfg.AutoSurveyScope)
		b.observe(ctx, res.Observations)
		b.extracted(ctx, res)
	}
	if b.stop != nil {
		return b.stop
	}

	stored := map[string]any{
		"valid": res.Valid, "summary": res.Summary,
		"collectors": nonNilSlice(res.Collectors), "db_tables": nonNilSlice(res.DBTables), "buckets": nonNilSlice(res.Buckets),
		"networks_ensured": b.networks, "assets_upserted": b.observations, "hosts_registered": b.hosts,
		"resources_added": b.resourcesAdded, "resources_skipped": b.resourcesSkipped,
	}
	counts := map[string]any{"networks": b.networks, "observations": b.observations, "hosts": b.hosts, "resources_added": b.resourcesAdded}
	if stale {
		stored["outcome_stale"] = true
	}
	if len(b.skipped) > 0 {
		stored["skipped"] = b.skipped
	}
	if len(b.skippedNetworks) > 0 {
		stored["skipped_networks"] = b.skippedNetworks
	}
	if res.InvalidError != "" {
		stored["invalid_error"] = res.InvalidError
	}
	if len(res.Identity) > 0 {
		stored["identity"] = res.Identity
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, nodeID, probeID)
		if err != nil {
			return err
		}
		if err := finishTx(ctx, tx, cur.ID, StatusSucceeded, stored, ""); err != nil {
			return err
		}
		detail := map[string]any{"status": StatusSucceeded, "valid": res.Valid, "counts": counts, "executor": b.by.Executor}
		if stale {
			detail["outcome_stale"] = true
		}
		b.report(res.Summary, detail)
		tx.Record(probeEntry(cur, journal.OpFinished, cur.originator(), detail))
		return nil
	})
}

// anchorHost 在探针计划的目标平面内解析待测资源的锚定主机 (私网地址禁止落入公网); 有效时准入组织, 无效时仅查找既有主机.
func (b *backfill) anchorHost(ctx context.Context, valid bool) {
	s, resource, p := b.s, b.resource, b.p
	if resource.HostID != nil && *resource.HostID > 0 {
		if h, err := s.topo.GetHost(ctx, *resource.HostID); err == nil {
			b.anchor = &h
		}
		return
	}
	if dialer.ProviderAPIKind(resource.Kind) {
		return
	}
	host, _, _ := dialer.ResourceAddress(resource.Kind, resource.Address, "")
	if host == "" || dialer.HostScopedAddress(host) {
		return
	}
	netID := int64(0)
	if p.TargetNetworkID != nil {
		netID = *p.TargetNetworkID
	}
	if p.TargetHostID != nil {
		if h, err := s.topo.GetHost(ctx, *p.TargetHostID); err == nil {
			netID = max(h.NetworkID, publicNetID)
		}
	}
	if netID <= 0 || (netID == publicNetID && dialer.PrivateAddress(host)) {
		return
	}
	if !valid {
		if h, err := s.topo.FindHostInNetwork(ctx, netID, host); err == nil && h != nil {
			b.anchor = h
		}
		return
	}
	if !b.live(ctx) {
		return
	}
	adm, err := s.assets.Admit(ctx, b.by, p.OrganizationID, AdmitInput{NetworkID: netID, Target: host, Source: SourceRegistered, Remark: "Probe anchor"})
	switch {
	case err != nil:
		b.fail("anchor", host, err)
	case adm.Host != nil:
		b.anchor = adm.Host
		b.admitted(adm)
	case adm.Skipped != "":
		b.skip(host, adm.Skipped)
	}
}

func (b *backfill) localPlane(ctx context.Context) int64 {
	if id, ok := b.netIDByKey["local"]; ok {
		return id
	}
	if b.anchor == nil || !b.live(ctx) {
		return 0
	}
	nn, err := b.s.assets.EnsureLocalPlane(ctx, b.by, b.p.OrganizationID, b.anchor.ID)
	if err != nil {
		b.fail("local network", b.anchor.Key, err)
		return 0
	}
	b.netIDByKey["local"], b.netIDByKey[nn.Key] = nn.ID, nn.ID
	b.networks++
	b.ensured(nn.Key)
	return nn.ID
}

func (b *backfill) privatePlane(ctx context.Context, key, name, cidr string) int64 {
	if id, ok := b.netIDByKey[key]; ok {
		return id
	}
	if _, gone := b.unavailable[key]; gone || !b.live(ctx) {
		return 0
	}
	nn, why, err := b.s.assets.EnsurePrivatePlane(ctx, b.by, b.p.OrganizationID, key, name, cidr)
	switch {
	case err != nil:
		b.fail("private network", key, err)
		return 0
	case why != "":
		b.unavailable[key] = why
		b.skippedNetworks = append(b.skippedNetworks, map[string]string{"key": key, "reason": why})
		return 0
	}
	b.netIDByKey[key] = nn.ID
	b.networks++
	b.ensured(nn.Key)
	return nn.ID
}

func (b *backfill) hostNetwork(ctx context.Context, hostID, networkID int64, localIP string) {
	if !b.live(ctx) {
		return
	}
	if err := b.s.assets.UpsertHostNetwork(ctx, b.by, b.p.OrganizationID, hostID, networkID, localIP); err != nil {
		b.fail("host network", fmt.Sprintf("host %d network %d", hostID, networkID), err)
	}
}

// planes 物化探测发现的局部平面, 宿主机私网 (优先复用已有 VPC) 及云 VPC.
func (b *backfill) planes(ctx context.Context, found []nodeapi.DiscoveredNetwork) {
	s, anchor := b.s, b.anchor
	if anchor != nil {
		if edges, err := s.topo.HostNetworks(ctx, b.p.OrganizationID, anchor.ID); err != nil {
			b.fail("host networks", anchor.Key, err)
		} else {
			for _, e := range edges {
				if strings.HasPrefix(e.NetworkKey, "vpc:") {
					b.primaryLAN = e.NetworkID
					b.netIDByKey["lan"], b.netIDByKey[e.NetworkKey] = e.NetworkID, e.NetworkID
					break
				}
			}
		}
	}
	for _, dn := range found {
		k := strings.TrimSpace(dn.Key)
		switch {
		case k == "local" && anchor != nil:
			if pfx, err := netip.ParsePrefix(strings.TrimSpace(dn.CIDR)); err == nil {
				b.localPfx = append(b.localPfx, pfx)
			}
			b.localPlane(ctx)
		case k == "lan" && anchor != nil:
			if b.primaryLAN > 0 {
				b.hostNetwork(ctx, anchor.ID, b.primaryLAN, dn.LocalIP)
				continue
			}
			name := dn.Name
			if name == "" {
				name = "LAN (" + anchor.Key + ")"
			}
			if id := b.privatePlane(ctx, fmt.Sprintf("lan:host:%d", anchor.ID), name, dn.CIDR); id > 0 {
				b.primaryLAN, b.netIDByKey["lan"] = id, id
				b.hostNetwork(ctx, anchor.ID, id, dn.LocalIP)
			}
		case strings.HasPrefix(k, "vpc:"):
			if id := b.privatePlane(ctx, k, dn.Name, dn.CIDR); id > 0 && anchor != nil && dn.LocalIP != "" {
				b.hostNetwork(ctx, anchor.ID, id, dn.LocalIP)
			}
		}
	}
}

func (b *backfill) netFor(ctx context.Context, rawKey, target string) int64 {
	rk := strings.TrimSpace(rawKey)
	anchor := b.anchor
	if id, ok := b.netIDByKey[rk]; ok && id > 0 {
		return id
	}
	if _, gone := b.unavailable[rk]; gone {
		return 0
	}
	if rk == "local" && anchor != nil {
		if id := b.localPlane(ctx); id > 0 {
			return id
		}
	}
	if strings.HasPrefix(rk, "vpc:") {
		return b.privatePlane(ctx, rk, rk, "")
	}
	if dialer.HostScopedAddress(target) && anchor != nil {
		if id := b.localPlane(ctx); id > 0 {
			return id
		}
	}
	if dialer.PrivateAddress(target) {
		if b.primaryLAN > 0 {
			return b.primaryLAN
		}
		if anchor != nil {
			if anchor.NetworkID > publicNetID {
				return anchor.NetworkID
			}
			id := b.privatePlane(ctx, fmt.Sprintf("lan:host:%d", anchor.ID), "LAN ("+anchor.Key+")", "")
			if id > 0 {
				b.primaryLAN, b.netIDByKey["lan"] = id, id
				b.hostNetwork(ctx, anchor.ID, id, "")
			}
			return id
		}
		return 0
	}
	if rk == "" && anchor != nil && anchor.NetworkID > publicNetID && !dialer.ProviderAPIKind(b.resource.Kind) {
		return anchor.NetworkID
	}
	return publicNetID
}

// discovered 按 auto_survey_scope 登记或触发测绘发现主机, 并在发现云 VPC 归属时将同主机的孤立 lan:host:<id> 归并进 VPC.
func (b *backfill) discovered(ctx context.Context, hosts []nodeapi.DiscoveredHost, scope string) {
	s, org := b.s, b.p.OrganizationID
	var srcHostID int64
	if b.anchor != nil {
		srcHostID = b.anchor.ID
	}
	for _, dh := range hosts {
		target := strings.TrimSpace(dh.Target)
		if target == "" {
			continue
		}
		netID := b.netFor(ctx, dh.NetworkKey, target)
		if !b.live(ctx) {
			return
		}
		if netID == 0 {
			b.skip(target, "network unavailable")
			continue
		}
		survey := scope == AutoSurveyAll || (scope == AutoSurveyPublic && netID == publicNetID && !dialer.PrivateAddress(target))
		var adm Admission
		var err error
		if survey {
			adm, err = s.surveys.Register(ctx, b.by, org, netID, dh, srcHostID)
		} else {
			adm, err = s.assets.Admit(ctx, b.by, org, AdmitInput{NetworkID: netID, Target: target, Source: SourceDerived, Method: dh.Method, SourceHostID: srcHostID})
		}
		if err != nil {
			b.fail("discovered host", target, err)
			continue
		}
		if adm.Host == nil {
			b.skip(target, adm.Skipped)
			continue
		}
		b.hosts++
		b.admitted(adm)
		if !strings.HasPrefix(dh.BridgeVPC, "vpc:") {
			continue
		}
		vpc := b.netFor(ctx, dh.BridgeVPC, dh.BridgeIP)
		if vpc <= publicNetID {
			continue
		}
		b.hostNetwork(ctx, adm.Host.ID, vpc, dh.BridgeIP)
		lanKey := fmt.Sprintf("lan:host:%d", adm.Host.ID)
		if lan, err := s.topo.NetworkByKey(ctx, lanKey); err == nil && lan != nil && lan.ID != vpc {
			if !b.live(ctx) {
				return
			}
			why, err := s.assets.MergeNetworks(ctx, b.by, org, lan.ID, vpc)
			switch {
			case err != nil:
				b.fail("merge networks", fmt.Sprintf("network %d into %d", lan.ID, vpc), err)
			case why != "":
				b.skippedNetworks = append(b.skippedNetworks, map[string]string{"key": lan.Key, "reason": why})
			}
		}
	}
}

func (b *backfill) observe(ctx context.Context, eps []nodeapi.DiscoveredEndpoint) {
	var source int64
	if b.anchor != nil {
		source = b.anchor.ID
	}
	for _, ep := range eps {
		if ep.Port < 1 || ep.Port > 65535 {
			continue
		}
		addr := ep.IP
		if addr == "" {
			addr = ep.Hostname
		}
		if addr == "" && b.anchor != nil {
			if b.anchor.IP != "" {
				ep.IP, addr = b.anchor.IP, b.anchor.IP
			} else {
				ep.Hostname, addr = b.anchor.Domain, b.anchor.Domain
			}
		}
		if addr == "" {
			continue
		}
		netID := b.netFor(ctx, ep.NetworkKey, addr)
		if !b.live(ctx) {
			return
		}
		if netID == 0 {
			b.skip(addr, "network unavailable")
			continue
		}
		a, why, err := b.s.assets.RecordObservation(ctx, b.by, b.p.OrganizationID, netID, source, ep)
		if err != nil {
			b.fail("observation", fmt.Sprintf("%s:%d", addr, ep.Port), err)
			continue
		}
		if why != "" {
			b.skip(addr, why)
			continue
		}
		b.observations++
		if a.Changed {
			b.observed = append(b.observed, a)
		}
	}
}

// extracted 写入次生资源并显式传递已确认的 (network_id, host_id); source_host_id/source_resource_id 仅记录派生血缘.
func (b *backfill) extracted(ctx context.Context, res nodeapi.ProbeResult) {
	s, p, resource, anchor := b.s, b.p, b.resource, b.anchor
	var srcHostID int64
	var anchorID *int64
	if anchor != nil {
		srcHostID = anchor.ID
		id := anchor.ID
		anchorID = &id
	}
	for _, ec := range res.Resources {
		if !b.live(ctx) {
			return
		}
		var hostID, netIDPtr *int64
		if dialer.ProviderAPIKind(ec.Kind) {
			pub := publicNetID
			netIDPtr = &pub
		} else if ec.Kind != "other" {
			host, _, _ := dialer.ResourceAddress(ec.Kind, ec.Address, "")
			hostScoped := (host == "" && ec.Kind == "ssh") || dialer.HostScopedAddress(host)
			switch {
			case hostScoped:
				// 本机地址仅在目标环境内读取 (含 source_path) 时锚定至被探测主机及其局部平面, 否则留空等待手动绑定.
				if anchor != nil && readInsideTarget(ec) {
					id := anchor.ID
					hostID = &id
					if nid := b.netFor(ctx, "local", host); nid > 0 {
						netIDPtr = &nid
					}
				}
			case host != "":
				nid, key := b.extractedNet(ctx, ec, host)
				if nid == 0 {
					if _, gone := b.unavailable[key]; key != "" && gone {
						b.skip(host, "network unavailable")
					}
					break
				}
				netIDPtr = &nid
				if !b.live(ctx) {
					return
				}
				adm, err := s.assets.Admit(ctx, b.by, p.OrganizationID, AdmitInput{NetworkID: nid, Target: host, Source: SourceDerived, Method: ec.SourceMethod, SourceHostID: srcHostID})
				switch {
				case err != nil:
					b.fail("extracted resource host", host, err)
				case adm.Host != nil:
					id := adm.Host.ID
					hostID = &id
					b.admitted(adm)
				default:
					b.skip(host, adm.Skipped)
				}
			}
		}
		if !b.live(ctx) {
			return
		}
		id, created, err := s.resources.Create(ctx, b.by, p.OrganizationID, ExtractedInput{HostID: hostID, NetworkID: netIDPtr,
			SourceHostID: anchorID, SourceResourceID: resource.ID, Resource: ec})
		switch {
		case err != nil:
			b.fail("extracted resource", ec.Kind+" "+ec.Address, err)
		case created:
			b.resourcesAdded++
			b.newResources = append(b.newResources, id)
		default:
			b.resourcesSkipped++
		}
	}
}

// extractedNet 推导次生资源地址所属平面: 目标环境内读取时按锚定主机网络翻译, 否则仅确定公网 IP (其余交由资源入口推算).
func (b *backfill) extractedNet(ctx context.Context, ec rule.ExtractedResource, host string) (int64, string) {
	ip, err := netip.ParseAddr(host)
	if !readInsideTarget(ec) {
		if err == nil && !dialer.PrivateAddress(host) {
			return publicNetID, ""
		}
		return 0, ""
	}
	key := ""
	if err == nil && ip.Unmap().IsPrivate() {
		key = "lan"
		if _, ok := b.netIDByKey["local"]; ok && addrInPrefixes(ip.Unmap(), b.localPfx) {
			key = "local"
		}
	}
	return b.netFor(ctx, key, host), key
}

// readInsideTarget 依据 SourcePath 非空判断次生资源是否提取自被探测目标的本机环境.
func readInsideTarget(ec rule.ExtractedResource) bool {
	return strings.TrimSpace(ec.SourcePath) != ""
}
