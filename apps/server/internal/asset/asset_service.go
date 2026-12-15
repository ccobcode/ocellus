package asset

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// AssetWrite 描述资产写入: OrganizationID > 0 时在同一事务内先经入组织闸门登记主机, 观测按非空字段合并并忽略入参标签.
type AssetWrite struct {
	OrganizationID int64
	Observation    Observation
	SourceHostID   int64
	Origin         string
}

// AssetWriteResult 中 Changed 仅在新建或观测字段发生实质变化时为真.
type AssetWriteResult struct {
	Asset   Asset
	Created bool
	Changed bool
	Admit   AdmitResult
}

// UpsertAsset 在单事务内准入主机 (OrganizationID > 0 时) 并合并写入观测.
func (s *Service) UpsertAsset(ctx context.Context, by journal.Actor, in AssetWrite) (AssetWriteResult, error) {
	var out AssetWriteResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		out, err = s.UpsertAssetTx(ctx, tx, by, in)
		return err
	})
	return out, err
}

func (s *Service) UpsertAssetTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in AssetWrite) (AssetWriteResult, error) {
	o := in.Observation
	o.Technologies = nil // 技术栈标签仅由节点打标与中心指纹规则生成
	if err := normalizeObservation(&o); err != nil {
		return AssetWriteResult{}, err
	}
	var admit AdmitResult
	if in.OrganizationID > 0 {
		addr := o.Hostname
		if addr == "" {
			addr = *o.IP
		}
		var err error
		admit, err = s.AdmitTx(ctx, tx, by, AdmitInput{
			OrganizationID: in.OrganizationID, Target: HostRef{NetworkID: max(o.NetworkID, PublicNetworkID), Key: addr},
			SourceHostID: in.SourceHostID, Origin: cmp.Or(in.Origin, OriginAsset),
		})
		if err != nil {
			return AssetWriteResult{}, err
		}
		if admit.Refused != nil {
			return AssetWriteResult{Admit: admit}, admit.Refused
		}
	}
	out, err := s.recordObservationTx(ctx, tx, by, &o)
	out.Admit = admit
	return out, err
}

func (s *Service) RecordObservation(ctx context.Context, by journal.Actor, o Observation) (AssetWriteResult, error) {
	var out AssetWriteResult
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		out, err = s.RecordObservationTx(ctx, tx, by, o)
		return err
	})
	return out, err
}

// RecordObservationTx 在调用方事务内合并写入全局观测 (不创建组织成员关系) 并运行内存指纹打标.
func (s *Service) RecordObservationTx(ctx context.Context, tx *journal.Tx, by journal.Actor, o Observation) (AssetWriteResult, error) {
	if err := normalizeObservation(&o); err != nil {
		return AssetWriteResult{}, err
	}
	return s.recordObservationTx(ctx, tx, by, &o)
}

type hostAttrs struct {
	asn           *int
	asnName, ctry string
	os            string
}

func (s *Service) recordObservationTx(ctx context.Context, tx *journal.Tx, by journal.Actor, o *Observation) (AssetWriteResult, error) {
	securityGiven, statusGiven := o.Security != "", o.Status != ""
	o.Transport = cmp.Or(o.Transport, "tcp")
	o.Security = cmp.Or(o.Security, "plain")
	o.Status = cmp.Or(o.Status, "alive")
	o.LastSeenAt = time.Now().UTC()
	netID := max(o.NetworkID, PublicNetworkID)
	if _, err := lockPlaneTx(ctx, tx, netID, "KEY SHARE"); err != nil {
		return AssetWriteResult{}, err
	}
	var ipHostID, domainHostID int64
	if o.HasIP() {
		h, _, err := s.recordHostTx(ctx, tx, by, netID, *o.IP, true, "", 0, 0)
		if err != nil {
			return AssetWriteResult{}, err
		}
		ipHostID = h.ID
		if err := s.observeHostTx(ctx, tx, by, h.ID, hostAttrs{asn: o.ASN, asnName: strings.TrimSpace(o.ASNName), ctry: o.Country, os: o.OS}); err != nil {
			return AssetWriteResult{}, err
		}
	}
	if o.Hostname != "" {
		h, _, err := s.recordHostTx(ctx, tx, by, netID, o.Hostname, false, "", 0, 0)
		if err != nil {
			return AssetWriteResult{}, err
		}
		domainHostID = h.ID
	}
	var before *Asset
	var beforeID int64
	var err error
	if o.Hostname != "" {
		err = tx.QueryRowContext(ctx, `SELECT id FROM sites WHERE host_id = $1 AND port = $2 FOR UPDATE`, domainHostID, o.Port).Scan(&beforeID)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id FROM endpoints WHERE host_id = $1 AND port = $2 AND transport = $3 FOR UPDATE`, ipHostID, o.Port, o.Transport).Scan(&beforeID)
	}
	switch {
	case err == nil:
		rows, err := queryAssets(ctx, tx, `WHERE id = $1`, beforeID)
		if err != nil {
			return AssetWriteResult{}, err
		}
		if len(rows) == 1 {
			before = &rows[0]
		}
	case !errors.Is(err, sql.ErrNoRows):
		return AssetWriteResult{}, err
	}
	w, err := writeObservationTx(ctx, tx, o, ipHostID, domainHostID, securityGiven, statusGiven)
	if err != nil {
		return AssetWriteResult{}, err
	}
	rows, err := queryAssets(ctx, tx, `WHERE kind = $1 AND id = $2`, w.kind, w.id)
	if err != nil {
		return AssetWriteResult{}, err
	}
	if len(rows) != 1 {
		return AssetWriteResult{}, fmt.Errorf("asset %d not readable after upsert", w.id)
	}
	after := rows[0]
	if err := s.store.autoTagAssetTx(ctx, tx, w.table, &after, w.body); err != nil {
		return AssetWriteResult{}, err
	}
	out := AssetWriteResult{Asset: after}
	label := assetLabel(after.Host, after.Port, after.Transport)
	if before == nil {
		out.Created, out.Changed = true, true
		tx.Record(entry(0, journal.KindAsset, after.ID, journal.OpCreated, by, map[string]any{"host_id": after.HostID, "label": label}))
		return out, nil
	}
	fields := assetDiff(*before, after)
	if w.newSiteIP {
		fields = append(fields, "ips")
	}
	if len(fields) == 0 {
		return out, nil
	}
	out.Changed = true
	detail := map[string]any{"host_id": after.HostID, "fields": fields}
	var added []string
	for _, t := range after.Technologies {
		if !slices.Contains(before.Technologies, t) {
			added = append(added, t)
		}
	}
	if len(added) > 0 {
		detail["technologies_added"] = added
	}
	tx.Record(entry(0, journal.KindAsset, after.ID, journal.OpUpdated, by, detail))
	return out, nil
}

func (s *Service) observeHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, hostID int64, a hostAttrs) error {
	if a.asn == nil && a.asnName == "" && a.ctry == "" && a.os == "" {
		return nil
	}
	var cur hostAttrs
	if err := tx.QueryRowContext(ctx, `SELECT asn, COALESCE(asn_name, ''), COALESCE(country, ''), COALESCE(os, '') FROM hosts WHERE id = $1 FOR UPDATE`, hostID).
		Scan(&cur.asn, &cur.asnName, &cur.ctry, &cur.os); err != nil {
		return err
	}
	var fields []string
	if a.asn != nil && (cur.asn == nil || *cur.asn != *a.asn) {
		fields = append(fields, "asn")
	}
	for _, f := range []struct {
		name, next, cur string
	}{{"asn_name", a.asnName, cur.asnName}, {"country", a.ctry, cur.ctry}, {"os", a.os, cur.os}} {
		if f.next != "" && f.next != f.cur {
			fields = append(fields, f.name)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts SET
			asn      = COALESCE($2, asn),
			asn_name = COALESCE(NULLIF($3, ''), asn_name),
			country  = COALESCE(NULLIF($4, ''), country),
			os       = COALESCE(NULLIF($5, ''), os)
		WHERE id = $1`, hostID, a.asn, a.asnName, a.ctry, a.os); err != nil {
		return err
	}
	tx.Record(entry(0, journal.KindHost, hostID, journal.OpUpdated, by, map[string]any{"fields": fields}))
	return nil
}

func assetDiff(a, b Asset) []string {
	eqInt := func(x, y *int) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	eqInt64 := func(x, y *int64) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	var out []string
	for _, f := range []struct {
		name string
		same bool
	}{
		{"protocol", a.Protocol == b.Protocol},
		{"security", a.Security == b.Security},
		{"status", a.Status == b.Status},
		{"raw_banner", a.BannerSHA256 == b.BannerSHA256},
		{"http_status_code", eqInt(a.HTTPStatusCode, b.HTTPStatusCode)},
		{"http_title", a.HTTPTitle == b.HTTPTitle},
		{"http_headers", a.HeadersSHA256 == b.HeadersSHA256},
		{"http_body", a.BodySHA256 == b.BodySHA256},
		{"icon_hash", eqInt64(a.IconHash, b.IconHash)},
		{"icon_md5", a.IconMD5 == b.IconMD5},
		{"icon_sha256", a.IconSHA256 == b.IconSHA256},
		{"certificate_sha256", a.CertificateSHA256 == b.CertificateSHA256},
		{"tls_version", a.TLSVersion == b.TLSVersion},
		{"tls_cipher", a.TLSCipher == b.TLSCipher},
		{"technologies", slices.Equal(a.Technologies, b.Technologies)},
	} {
		if !f.same {
			out = append(out, f.name)
		}
	}
	return out
}

// DeleteAsset 硬删端点或站点 (保留证书), 在同事务内清理跨领域及指纹录入引用并记录流水.
func (s *Service) DeleteAsset(ctx context.Context, by journal.Actor, id int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		rows, err := queryAssets(ctx, tx, `WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return NotFoundError{Msg: fmt.Sprintf("asset %d not found", id), Key: "asset.notFound", Args: map[string]any{"id": id}}
		}
		a := rows[0]
		table := "endpoints"
		if a.Kind == KindSite {
			table = "sites"
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return NotFoundError{Msg: fmt.Sprintf("asset %d not found", id), Key: "asset.notFound", Args: map[string]any{"id": id}}
		}
		for _, p := range s.ports.AssetDeletion {
			if err := p.AssetsDeletedTx(ctx, tx, []int64{id}, by); err != nil {
				return err
			}
		}
		if err := rewriteIntakeAssetIDsTx(ctx, tx, by, []int64{id}, []int64{0}); err != nil {
			return err
		}
		tx.Record(entry(0, journal.KindAsset, id, journal.OpDeleted, by, map[string]any{"host_id": a.HostID, "label": assetLabel(a.Host, a.Port, a.Transport)}))
		return nil
	})
}

func (s *Service) SearchAssets(ctx context.Context, f AssetFilter) (httpx.Page[Asset], error) {
	return s.store.SearchAssets(ctx, f)
}

// ListAssets 是控制台资产台账: 检索结果带上资产所在主机的成员组织 (同主机台账的 HostRow.Organizations).
// 会话经 SearchAssets 检索本组织资产, 不带主机的跨组织归属.
func (s *Service) ListAssets(ctx context.Context, f AssetFilter) (httpx.Page[AssetRow], error) {
	page, err := s.store.SearchAssets(ctx, f)
	if err != nil {
		return httpx.Page[AssetRow]{}, err
	}
	hostIDs := make([]int64, len(page.Items))
	for i, a := range page.Items {
		hostIDs[i] = a.HostID
	}
	orgs, err := hostOrganizations(ctx, s.store.db, hostIDs)
	if err != nil {
		return httpx.Page[AssetRow]{}, err
	}
	rows := make([]AssetRow, len(page.Items))
	for i, a := range page.Items {
		rows[i] = AssetRow{Asset: a, Organizations: orgs[a.HostID]}
		if rows[i].Organizations == nil {
			rows[i].Organizations = []int64{}
		}
	}
	return httpx.Page[AssetRow]{Items: rows, Total: page.Total}, nil
}

func (s *Service) GetAsset(ctx context.Context, id, orgID int64) (*AssetDetail, error) {
	return s.store.GetAsset(ctx, id, orgID)
}

// GetMemberAsset 读取组织成员主机上的资产详情 (非成员返回 404), 关联结果过滤为本组织成员资产且清空 ByASN.
func (s *Service) GetMemberAsset(ctx context.Context, id, orgID int64) (*AssetDetail, error) {
	if orgID <= 0 {
		return nil, invalidf("a scoped read needs an organization")
	}
	d, err := s.store.GetAsset(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	if ok, err := s.IsMember(ctx, orgID, d.Asset.HostID); err != nil {
		return nil, err
	} else if !ok {
		return nil, NotFoundError{Msg: fmt.Sprintf("asset %d not found", id), Key: "asset.notInOrganization", Args: map[string]any{"id": id}}
	}
	for _, list := range []*[]RelatedItem{&d.Related.ByCertificate, &d.Related.ByIcon} {
		kept := []RelatedItem{}
		for _, it := range *list {
			if s.relatedInOrg(ctx, it, orgID) {
				kept = append(kept, it)
			}
		}
		*list = kept
	}
	d.Related.ByASN = []RelatedHost{}
	return d, nil
}

func (s *Service) relatedInOrg(ctx context.Context, it RelatedItem, orgID int64) bool {
	var ok bool
	_ = s.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assets a JOIN organization_hosts oh ON oh.host_id = a.host_id
		WHERE a.id = $1 AND oh.organization_id = $2)`, it.ID, orgID).Scan(&ok)
	return ok
}

func (s *Service) AssetRefs(ctx context.Context, ids []int64) ([]Ref, error) {
	return s.store.AssetRefs(ctx, ids)
}
