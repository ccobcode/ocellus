package resource

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// SecretExtraKeys 为 Extra 中的敏感键, 在常规读取, 图节点桩与流水中一律脱敏.
var SecretExtraKeys = []string{"passphrase", "session_token"}

var ErrConflict = errors.New("resource conflict")

type Error struct {
	Err    error
	Status int
	Key    string
	Args   map[string]any
	Msg    string
}

func (e Error) Error() string                      { return e.Msg }
func (e Error) Unwrap() error                      { return e.Err }
func (e Error) HTTPStatus() int                    { return e.Status }
func (e Error) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func keyedInvalid(key, format string, args ...any) error {
	return Error{Err: ErrInvalid, Status: http.StatusBadRequest, Key: key, Msg: fmt.Sprintf(format, args...)}
}

type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
}

type Hosts interface {
	IsMember(ctx context.Context, org, hostID int64) (bool, error)
	MemberByAddressTx(ctx context.Context, tx *journal.Tx, org, networkID int64, address string) (int64, error)
	// AdmitTx 在调用方事务内经入组织闸门解析主机引用; 被排除或平面不可入时返回 hostID=0 及跳过原因.
	AdmitTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, org, networkID int64, ref, origin string) (int64, string, error)
}

type NetworkQuery struct {
	OrganizationID     int64
	Address            string
	HostID             int64
	Public             bool
	NetworkID, Current int64
}

// Networks 推导资源地址所属网络平面 (0 表示无法确定); 本机地址会确保宿主机局部平面存在.
type Networks interface {
	ResolveTx(ctx context.Context, tx *journal.Tx, by journal.Actor, q NetworkQuery) (int64, error)
}

// MergeParticipant 在资源归并删除 fromID 前于同一事务内改写跨领域引用至 toID.
type MergeParticipant interface {
	MergingTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromID, toID int64) error
}

type Deps struct {
	Organizations     Organizations
	Hosts             Hosts
	Networks          Networks
	MergeParticipants []MergeParticipant
}

type Service struct {
	store *store
	w     *journal.Writer
	deps  Deps
}

func NewService(db *sql.DB, w *journal.Writer, deps Deps) *Service {
	if w == nil || deps.Organizations == nil || deps.Hosts == nil || deps.Networks == nil {
		panic("resource: NewService needs the journal writer and every port")
	}
	return &Service{store: newStore(db), w: w, deps: deps}
}

// Provenance 仅记录资源派生血缘, 独立于网络平面推导与选路.
type Provenance struct {
	Method     string
	HostID     int64
	ResourceID int64
}

// NewInput 为各入口共用的资源创建参数; HostID 与 Host 互斥, RespectTombstone 为 true 时命中软删墓碑则跳过写入.
type NewInput struct {
	OrganizationID   int64          `json:"organization_id"`
	Kind             string         `json:"kind"`
	Title            string         `json:"title"`
	Summary          string         `json:"summary"`
	Address          string         `json:"address"`
	Username         string         `json:"username"`
	Password         string         `json:"password"`
	Extra            map[string]any `json:"extra"`
	Source           string         `json:"source"`
	Remark           string         `json:"remark"`
	HostID           int64          `json:"host_id"`
	Host             string         `json:"host"`
	NetworkID        int64          `json:"network_id"`
	BasisRefs        []string       `json:"basis_refs"`
	Provenance       *Provenance    `json:"-"`
	RespectTombstone bool           `json:"-"`
}

type Skip struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

type Result struct {
	Resource  Resource `json:"resource"`
	Created   bool     `json:"created"`
	Tombstone bool     `json:"-"`
	Skipped   []Skip   `json:"skipped,omitempty"`
}

func normKind(kind string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if !slices.Contains(Kinds, k) {
		return "", invalidf("kind must be one of %s", strings.Join(Kinds, ", "))
	}
	return k, nil
}

func normStatus(status string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(status))
	if st != "valid" && st != "invalid" {
		return "", invalidf("unsupported status %q", status)
	}
	return st, nil
}

// normExtra 将 Extra 规范化为 JSON 解码类型以便深度比较, 并校验密钥键为字符串 (patch 模式下允许 nil 删除).
func normExtra(extra map[string]any, patch bool) (map[string]any, error) {
	if extra == nil {
		return nil, nil
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return nil, invalidf("encode extra: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, invalidf("decode extra: %v", err)
	}
	for _, k := range SecretExtraKeys {
		v, ok := out[k]
		if !ok || (patch && v == nil) {
			continue
		}
		if _, isStr := v.(string); !isStr {
			return nil, invalidf("extra.%s must be a string", k)
		}
	}
	return out, nil
}

// normalizeAddress 统一资源地址写法 (默认端口, 回环归并至 127.0.0.1, 标准 IP 与小写主机名) 供身份去重.
func normalizeAddress(kind, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	host, port, norm := dialer.ResourceAddress(kind, s, "")
	if norm == "" {
		return s
	}
	if strings.Contains(norm, "://") {
		return norm
	}
	switch ip, err := netip.ParseAddr(host); {
	case strings.EqualFold(host, "localhost"), err == nil && ip == netip.IPv6Loopback():
		host = "127.0.0.1"
	case err == nil && ip.Zone() == "":
		host = ip.Unmap().String()
	case err != nil && dialer.DefaultPort(kind) > 0:
		host = strings.ToLower(host)
	}
	if port == "" {
		return host
	}
	return net.JoinHostPort(host, port)
}

func anchorAddress(kind, address string) string {
	if dialer.ProviderAPIKind(kind) || kind == "s3" || kind == "other" {
		return ""
	}
	host := networkAddress(address)
	if host == "" || dialer.HostScopedAddress(host) {
		return ""
	}
	return host
}

func networkAddress(address string) string {
	s := strings.TrimSpace(address)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "unix://") {
		return s
	}
	host := s
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		host = u.Hostname()
	} else if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}

func (s *Service) networkTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, org int64, r Resource, explicit, current int64) (*int64, error) {
	endpoint, _ := r.Extra["endpoint"].(string)
	id, err := s.deps.Networks.ResolveTx(ctx, tx, actor, NetworkQuery{
		OrganizationID: org,
		Address:        networkAddress(r.Address),
		HostID:         idOf(r.HostID),
		Public:         dialer.ViaProviderAPI(r.Kind, r.Address, endpoint),
		NetworkID:      explicit,
		Current:        current,
	})
	if err != nil || id <= 0 {
		return nil, err
	}
	return &id, nil
}

func fingerprint(kind, address, username, secretSHA string, extra map[string]any) string {
	h := sha256.New()
	for _, part := range []string{kind, address, username, secretSHA} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	for _, k := range SecretExtraKeys {
		v, _ := extra[k].(string)
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func redact(c Resource) Resource {
	var fields []string
	if c.HasSecret {
		fields = append(fields, "password")
	}
	if len(c.Extra) > 0 {
		extra := maps.Clone(c.Extra)
		for _, k := range SecretExtraKeys {
			if _, ok := extra[k]; ok {
				fields = append(fields, k)
				delete(extra, k)
			}
		}
		c.Extra = extra
		if len(c.Extra) == 0 {
			c.Extra = nil
		}
	}
	c.SecretFields = fields
	c.HasSecret = len(fields) > 0
	return c
}

func intPtr(id int64) *int64 {
	if id <= 0 {
		return nil
	}
	return &id
}

func idOf(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// lockOrganization 获取组织级事务咨询锁以串行化资源身份判重与变更, 须在所有资源行锁之前获取.
func lockOrganization(ctx context.Context, tx *journal.Tx, org int64) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(9973, $1::int)`, int32(org))
	return err
}

type lockedRow struct {
	Resource
	secretSHA string
}

func (s *Service) lockRow(ctx context.Context, tx *journal.Tx, scope, id int64) (lockedRow, error) {
	var r lockedRow
	row := tx.QueryRowContext(ctx, `SELECT `+selectCols+`, c.secret_sha256 FROM resources c
		WHERE c.id = $1 AND c.deleted_at IS NULL AND ($2 = 0 OR c.organization_id = $2) FOR UPDATE`, id, scope)
	c, err := scanResource(func(dest ...any) error { return row.Scan(append(dest, &r.secretSHA)...) })
	if errors.Is(err, sql.ErrNoRows) {
		return lockedRow{}, ErrNotFound
	}
	r.Resource = c
	return r, err
}

func (s *Service) organizationOf(ctx context.Context, scope, id int64) (int64, error) {
	var org int64
	err := s.store.db.QueryRowContext(ctx, `SELECT organization_id FROM resources
		WHERE id = $1 AND deleted_at IS NULL AND ($2 = 0 OR organization_id = $2)`, id, scope).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return org, err
}

func (s *Service) checkMember(ctx context.Context, org, hostID int64) error {
	ok, err := s.deps.Hosts.IsMember(ctx, org, hostID)
	if err != nil {
		return err
	}
	if !ok {
		return keyedInvalid("resource.hostNotMember", "host %d is not a member of organization %d", hostID, org)
	}
	return nil
}

func (s *Service) anchorTx(ctx context.Context, tx *journal.Tx, org, networkID int64, kind, address string) (int64, error) {
	a := anchorAddress(kind, address)
	if a == "" {
		return 0, nil
	}
	return s.deps.Hosts.MemberByAddressTx(ctx, tx, org, networkID, a)
}

func identityHolder(ctx context.Context, tx *journal.Tx, org int64, kind string, networkID int64, address, username, secretSHA string, deleted bool, except int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT c.id FROM resources c
		WHERE c.organization_id = $1 AND c.kind = $2 AND COALESCE(c.network_id, 0) = $3 AND c.address = $4 AND c.username = $5
		  AND c.secret_sha256 = $6 AND (c.deleted_at IS NOT NULL) = $7 AND c.id <> $8
		ORDER BY c.id LIMIT 1`, org, kind, networkID, address, username, secretSHA, deleted, except).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// twinHolder 匹配除平面外身份完全一致且一端平面为空的既有资源 (仅当无歧义匹配单条时返回; deleted 模式下命中任意墓碑即返回).
func twinHolder(ctx context.Context, tx *journal.Tx, org int64, kind string, networkID *int64, address, username, secretSHA string, deleted bool) (int64, error) {
	cond, limit := "c.network_id IS NULL", 1
	if networkID == nil {
		cond, limit = "c.network_id IS NOT NULL", 2
	}
	if deleted {
		limit = 1
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.id FROM resources c
		WHERE c.organization_id = $1 AND c.kind = $2 AND c.address = $3 AND c.username = $4 AND c.secret_sha256 = $5
		  AND (c.deleted_at IS NOT NULL) = $7 AND `+cond+` ORDER BY c.id LIMIT $6`, org, kind, address, username, secretSHA, limit, deleted)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(ids) != 1 {
		return 0, nil
	}
	return ids[0], nil
}

// Create 在组织身份锁下按 (kind, network_id, address, username, secret_sha256) 去重创建资源.
// 命中既有存活资源 (含单侧缺省平面的 twinHolder) 时单调补齐空缺字段; RespectTombstone 为 true 且命中软删墓碑时跳过写入.
func (s *Service) Create(ctx context.Context, actor journal.Actor, in NewInput) (Result, error) {
	org := in.OrganizationID
	if org <= 0 {
		return Result{}, invalidf("organization_id is required")
	}
	kind, err := normKind(in.Kind)
	if err != nil {
		return Result{}, err
	}
	extra, err := normExtra(in.Extra, false)
	if err != nil {
		return Result{}, err
	}
	if extra == nil {
		extra = map[string]any{}
	}
	hostRef := strings.TrimSpace(in.Host)
	if in.HostID > 0 && hostRef != "" {
		return Result{}, invalidf("give host_id or host, not both")
	}
	if ok, err := s.deps.Organizations.Exists(ctx, org); err != nil {
		return Result{}, err
	} else if !ok {
		return Result{}, Error{Status: http.StatusNotFound, Key: "organization.notFound", Msg: fmt.Sprintf("organization %d not found", org)}
	}
	if in.HostID > 0 {
		if err := s.checkMember(ctx, org, in.HostID); err != nil {
			return Result{}, err
		}
	}
	var prov Provenance
	if in.Provenance != nil {
		prov = *in.Provenance
		prov.Method = strings.TrimSpace(prov.Method)
		if prov.HostID > 0 {
			if err := s.checkMember(ctx, org, prov.HostID); err != nil {
				return Result{}, err
			}
		}
		if prov.ResourceID > 0 {
			if _, err := s.organizationOf(ctx, org, prov.ResourceID); errors.Is(err, ErrNotFound) {
				return Result{}, invalidf("source resource %d is not a resource of organization %d", prov.ResourceID, org)
			} else if err != nil {
				return Result{}, err
			}
		}
	}
	address, username := normalizeAddress(kind, in.Address), strings.TrimSpace(in.Username)
	title, summary, source, remark := strings.TrimSpace(in.Title), strings.TrimSpace(in.Summary), strings.TrimSpace(in.Source), strings.TrimSpace(in.Remark)
	refs := cleanRefs(in.BasisRefs)
	secretSHA := secretHash(in.Password)
	extraJSON, err := json.Marshal(extra)
	if err != nil {
		return Result{}, invalidf("encode extra: %v", err)
	}

	var res Result
	err = s.w.InTx(ctx, func(tx *journal.Tx) error {
		res = Result{}
		var err error
		if err = lockOrganization(ctx, tx, org); err != nil {
			return err
		}
		explicitNet := max(in.NetworkID, 0)
		hostID := max(in.HostID, 0)
		switch {
		case hostRef != "":
			id, reason, err := s.deps.Hosts.AdmitTx(ctx, tx, actor, org, explicitNet, hostRef, "resource_ref")
			if err != nil {
				return err
			}
			if reason != "" {
				res.Skipped = append(res.Skipped, Skip{Ref: hostRef, Reason: reason})
			} else {
				hostID = id
			}
		case hostID == 0:
			if hostID, err = s.anchorTx(ctx, tx, org, explicitNet, kind, address); err != nil {
				return err
			}
		}
		networkID, err := s.networkTx(ctx, tx, actor, org, Resource{Kind: kind, Address: address, Extra: extra,
			HostID: intPtr(hostID)}, explicitNet, 0)
		if err != nil {
			return err
		}
		existing, err := identityHolder(ctx, tx, org, kind, idOf(networkID), address, username, secretSHA, false, 0)
		if err != nil {
			return err
		}
		if existing == 0 && in.RespectTombstone {
			tomb, err := identityHolder(ctx, tx, org, kind, idOf(networkID), address, username, secretSHA, true, 0)
			if err != nil {
				return err
			}
			if tomb > 0 {
				res.Tombstone = true
				return nil
			}
		}
		if existing == 0 {
			if existing, err = twinHolder(ctx, tx, org, kind, networkID, address, username, secretSHA, false); err != nil {
				return err
			}
		}
		if existing == 0 && in.RespectTombstone {
			tomb, err := twinHolder(ctx, tx, org, kind, networkID, address, username, secretSHA, true)
			if err != nil {
				return err
			}
			if tomb > 0 {
				res.Tombstone = true
				return nil
			}
		}
		if existing > 0 {
			cur, err := s.lockRow(ctx, tx, org, existing)
			if err != nil {
				return err
			}
			var set pgdb.Filter
			var fields []string
			if cur.NetworkID == nil && networkID != nil {
				set.Add("network_id = $%d", *networkID)
				fields = append(fields, "network_id")
				cur.NetworkID = networkID
			}
			if cur.HostID == nil && hostID > 0 {
				set.Add("host_id = $%d", hostID)
				fields = append(fields, "host_id")
				cur.HostID = intPtr(hostID)
			}
			if cur.SourceHostID == nil && prov.HostID > 0 {
				set.Add("source_host_id = $%d", prov.HostID)
				fields = append(fields, "source_host_id")
				cur.SourceHostID = intPtr(prov.HostID)
			}
			if cur.SourceResourceID == nil && prov.ResourceID > 0 && prov.ResourceID != existing {
				set.Add("source_resource_id = $%d", prov.ResourceID)
				fields = append(fields, "source_resource_id")
				cur.SourceResourceID = intPtr(prov.ResourceID)
			}
			if cur.SourceMethod == "" && prov.Method != "" {
				set.Add("source_method = $%d", prov.Method)
				fields = append(fields, "source_method")
				cur.SourceMethod = prov.Method
			}
			if cur.Source == "" && source != "" {
				set.Add("source = $%d", source)
				fields = append(fields, "source")
				cur.Source = source
			}
			if cur.Title == "" && title != "" {
				set.Add("title = $%d", title)
				fields = append(fields, "title")
				cur.Title = title
			}
			if cur.Summary == "" && summary != "" {
				set.Add("summary = $%d", summary)
				fields = append(fields, "summary")
				cur.Summary = summary
			}
			if len(fields) > 0 {
				if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE resources SET %s WHERE id = $%d`, strings.Join(set.Conds, ", "), len(set.Args)+1),
					append(set.Args, existing)...); err != nil {
					return err
				}
			}
			if len(fields) > 0 || len(refs) > 0 {
				detail := map[string]any{}
				if len(fields) > 0 {
					detail["fields"] = fields
				}
				if len(refs) > 0 {
					detail["refs"] = map[string]any{"basis": refs}
				}
				tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: journal.ID(existing), Op: journal.OpUpdated,
					Actor: actor, Detail: detail})
			}
			res.Resource = cur.Resource
			return nil
		}
		row := tx.QueryRowContext(ctx, `
			INSERT INTO resources AS c (
				organization_id, host_id, kind, title, summary, address, username, extra,
				source, source_method, source_host_id, source_resource_id, remark, password, secret_sha256, network_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10, $11, $12, $13, $14, $15, $16)
			RETURNING `+selectCols,
			org, intPtr(hostID), kind, title, summary,
			address, username, string(extraJSON), source, prov.Method,
			intPtr(prov.HostID), intPtr(prov.ResourceID), remark, in.Password, secretSHA, networkID)
		c, err := scanResource(row.Scan)
		if err != nil {
			return err
		}
		c.Key = fmt.Sprintf("resource:%d", c.ID)
		if _, err := tx.ExecContext(ctx, `UPDATE resources SET key = $2 WHERE id = $1`, c.ID, c.Key); err != nil {
			return err
		}
		detail := map[string]any{}
		if prov.Method != "" {
			detail["source_method"] = prov.Method
		}
		if hostID > 0 {
			detail["host_id"] = hostID
		}
		if networkID != nil {
			detail["network_id"] = *networkID
		}
		if prov.HostID > 0 {
			detail["source_host_id"] = prov.HostID
		}
		if prov.ResourceID > 0 {
			detail["source_resource_id"] = prov.ResourceID
		}
		if len(refs) > 0 {
			detail["refs"] = map[string]any{"basis": refs}
		}
		if len(res.Skipped) > 0 {
			detail["skipped"] = res.Skipped
		}
		tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: journal.ID(c.ID), Op: journal.OpCreated, Actor: actor, Detail: detail})
		res.Resource, res.Created = c, true
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	if !res.Tombstone {
		res.Resource = redact(res.Resource)
	}
	return res, nil
}

func cleanRefs(refs []string) []string {
	var out []string
	for _, r := range refs {
		if r = strings.TrimSpace(r); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// Patch 按字段补丁更新资源; Extra 按键合并 (nil 值删除键, 缺省键保留原密钥); 地址变更且未给主机时自动重推锚定主机.
type Patch struct {
	Kind      *string        `json:"kind"`
	Title     *string        `json:"title"`
	Summary   *string        `json:"summary"`
	Address   *string        `json:"address"`
	Username  *string        `json:"username"`
	Password  *string        `json:"password"`
	Extra     map[string]any `json:"extra"`
	Source    *string        `json:"source"`
	Status    *string        `json:"status"`
	Remark    *string        `json:"remark"`
	HostID    *int64         `json:"host_id"`
	Host      *string        `json:"host"`
	NetworkID *int64         `json:"network_id"`
}

// networkFields 变更后触发网络平面重新推导 (另有 extra.endpoint 变更亦触发).
var networkFields = []string{"kind", "address", "host_id"}

var identityFields = []string{"kind", "network_id", "address", "username", "secret"}

// Update 在组织身份锁下按补丁更新资源 (无变更时空操作, 身份冲突返回 409); 密钥类变更在流水中统一记作 secret.
func (s *Service) Update(ctx context.Context, actor journal.Actor, scope, id int64, p Patch) (Resource, []Skip, error) {
	var kind, status string
	var err error
	if p.Kind != nil {
		if kind, err = normKind(*p.Kind); err != nil {
			return Resource{}, nil, err
		}
	}
	if p.Status != nil {
		if status, err = normStatus(*p.Status); err != nil {
			return Resource{}, nil, err
		}
	}
	extraPatch, err := normExtra(p.Extra, true)
	if err != nil {
		return Resource{}, nil, err
	}
	if p.HostID != nil && p.Host != nil {
		return Resource{}, nil, invalidf("give host_id or host, not both")
	}
	org, err := s.organizationOf(ctx, scope, id)
	if err != nil {
		return Resource{}, nil, err
	}
	if p.HostID != nil && *p.HostID > 0 {
		if err := s.checkMember(ctx, org, *p.HostID); err != nil {
			return Resource{}, nil, err
		}
	}

	var out Resource
	var skipped []Skip
	err = s.w.InTx(ctx, func(tx *journal.Tx) error {
		skipped = nil
		if err := lockOrganization(ctx, tx, org); err != nil {
			return err
		}
		cur, err := s.lockRow(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		var set pgdb.Filter
		var fields []string
		mark := func(field, col string, v any) {
			set.Add(col+" = $%d", v)
			if !slices.Contains(fields, field) {
				fields = append(fields, field)
			}
		}
		next := cur
		if p.Kind != nil && kind != cur.Kind {
			next.Kind = kind
			mark("kind", "kind", kind)
		}
		text := func(name string, v *string, curVal string, dst *string) {
			if v == nil {
				return
			}
			if nv := strings.TrimSpace(*v); nv != curVal {
				*dst = nv
				mark(name, name, nv)
			}
		}
		text("title", p.Title, cur.Title, &next.Title)
		text("summary", p.Summary, cur.Summary, &next.Summary)
		if p.Address != nil || p.Kind != nil {
			rawAddr := cur.Address
			if p.Address != nil {
				rawAddr = *p.Address
			}
			if nv := normalizeAddress(next.Kind, rawAddr); nv != cur.Address {
				next.Address = nv
				mark("address", "address", nv)
			}
		}
		text("username", p.Username, cur.Username, &next.Username)
		text("source", p.Source, cur.Source, &next.Source)
		text("remark", p.Remark, cur.Remark, &next.Remark)
		if p.Status != nil && status != cur.Status {
			next.Status = status
			mark("status", "status", status)
		}
		nextSHA := cur.secretSHA
		if p.Password != nil {
			if sha := secretHash(*p.Password); sha != cur.secretSHA {
				nextSHA = sha
				mark("secret", "password", *p.Password)
				set.Add("secret_sha256 = $%d", sha)
			}
		}
		if extraPatch != nil {
			merged := maps.Clone(cur.Extra)
			if merged == nil {
				merged = map[string]any{}
			}
			changed := false
			for k, v := range extraPatch {
				old, had := merged[k]
				if v == nil {
					if !had {
						continue
					}
					delete(merged, k)
				} else {
					if had && reflect.DeepEqual(old, v) {
						continue
					}
					merged[k] = v
				}
				changed = true
				if slices.Contains(SecretExtraKeys, k) {
					if !slices.Contains(fields, "secret") {
						fields = append(fields, "secret")
					}
				} else if !slices.Contains(fields, "extra") {
					fields = append(fields, "extra")
				}
			}
			if changed {
				raw, err := json.Marshal(merged)
				if err != nil {
					return invalidf("encode extra: %v", err)
				}
				set.Add("extra = $%d::jsonb", string(raw))
				next.Extra = merged
			}
		}
		explicitNet := max(idOf(p.NetworkID), 0)
		hostID := idOf(cur.HostID)
		switch {
		case p.HostID != nil:
			hostID = max(*p.HostID, 0)
		case p.Host != nil:
			if ref := strings.TrimSpace(*p.Host); ref == "" {
				hostID = 0
			} else {
				admitted, reason, err := s.deps.Hosts.AdmitTx(ctx, tx, actor, org, explicitNet, ref, "resource_ref")
				if err != nil {
					return err
				}
				if reason != "" {
					skipped = append(skipped, Skip{Ref: ref, Reason: reason})
				} else {
					hostID = admitted
				}
			}
		case next.Address != cur.Address:
			if hostID, err = s.anchorTx(ctx, tx, org, explicitNet, next.Kind, next.Address); err != nil {
				return err
			}
		}
		if hostID != idOf(cur.HostID) {
			next.HostID = intPtr(hostID)
			mark("host_id", "host_id", next.HostID)
		}
		endpointChanged := !reflect.DeepEqual(cur.Extra["endpoint"], next.Extra["endpoint"])
		if p.NetworkID != nil || endpointChanged || slices.ContainsFunc(fields, func(f string) bool { return slices.Contains(networkFields, f) }) {
			networkID, err := s.networkTx(ctx, tx, actor, org, next.Resource, explicitNet, 0)
			if err != nil {
				return err
			}
			if idOf(networkID) != idOf(cur.NetworkID) {
				next.NetworkID = networkID
				mark("network_id", "network_id", networkID)
			}
		}
		if len(set.Conds) == 0 {
			out = cur.Resource
			return nil
		}
		if slices.ContainsFunc(fields, func(f string) bool { return slices.Contains(identityFields, f) }) {
			dup, err := identityHolder(ctx, tx, org, next.Kind, idOf(next.NetworkID), next.Address, next.Username, nextSHA, false, id)
			if err != nil {
				return err
			}
			if dup > 0 {
				return Error{Err: ErrConflict, Status: http.StatusConflict, Key: "resource.duplicate", Args: map[string]any{"id": dup},
					Msg: fmt.Sprintf("resource %d already has the same kind, network, address, username and secret", dup)}
			}
		}
		row := tx.QueryRowContext(ctx, fmt.Sprintf(`UPDATE resources AS c SET %s WHERE c.id = $%d RETURNING %s`,
			strings.Join(set.Conds, ", "), len(set.Args)+1, selectCols), append(set.Args, id)...)
		if out, err = scanResource(row.Scan); err != nil {
			return err
		}
		detail := map[string]any{"fields": fields}
		if next.Status != cur.Status {
			detail["status"] = map[string]any{"from": cur.Status, "to": next.Status}
		}
		tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: journal.ID(id), Op: journal.OpUpdated, Actor: actor, Detail: detail})
		return nil
	})
	if err != nil {
		return Resource{}, nil, err
	}
	return redact(out), skipped, nil
}

type Verification struct {
	OrganizationID int64
	Valid          bool
	Summary        string
	HostID         int64
	Fingerprint    string
}

// RecordVerification 校验资源存活且指纹与 v.Fingerprint 一致后写入探针验证结论 (失配返回 false).
// 若锚定主机引起平面变化并与同组织其他资源身份冲突, 则跳过锚定.
func (s *Service) RecordVerification(ctx context.Context, actor journal.Actor, id int64, v Verification) (bool, error) {
	org, err := s.organizationOf(ctx, 0, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if v.OrganizationID > 0 && v.OrganizationID != org {
		return false, ErrNotFound
	}
	anchorID := v.HostID
	if anchorID > 0 {
		if ok, err := s.deps.Hosts.IsMember(ctx, org, anchorID); err != nil {
			return false, err
		} else if !ok {
			anchorID = 0
		}
	}
	status := "invalid"
	if v.Valid {
		status = "valid"
	}
	summary := strings.TrimSpace(v.Summary)
	current := false
	err = s.w.InTx(ctx, func(tx *journal.Tx) error {
		current = false
		if err := lockOrganization(ctx, tx, org); err != nil {
			return err
		}
		cur, err := s.lockRow(ctx, tx, 0, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if fingerprint(cur.Kind, cur.Address, cur.Username, cur.secretSHA, cur.Extra) != v.Fingerprint {
			return nil
		}
		current = true
		var set pgdb.Filter
		var fields []string
		if status != cur.Status {
			set.Add("status = $%d", status)
			fields = append(fields, "status")
		}
		if summary != "" && cur.Summary == "" {
			set.Add("summary = $%d", summary)
			fields = append(fields, "summary")
		}
		if anchorID > 0 && cur.HostID == nil {
			anchored := cur.Resource
			anchored.HostID = &anchorID
			networkID, err := s.networkTx(ctx, tx, actor, org, anchored, 0, idOf(cur.NetworkID))
			if err != nil {
				return err
			}
			dup := int64(0)
			if idOf(networkID) != idOf(cur.NetworkID) {
				dup, err = identityHolder(ctx, tx, org, cur.Kind, idOf(networkID), cur.Address, cur.Username, cur.secretSHA, false, id)
				if err != nil {
					return err
				}
			}
			if dup == 0 {
				set.Add("host_id = $%d", anchorID)
				fields = append(fields, "host_id")
				if idOf(networkID) != idOf(cur.NetworkID) {
					set.Add("network_id = $%d", networkID)
					fields = append(fields, "network_id")
				}
			}
		}
		if len(fields) == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE resources SET %s WHERE id = $%d`, strings.Join(set.Conds, ", "), len(set.Args)+1),
			append(set.Args, id)...); err != nil {
			return err
		}
		detail := map[string]any{"fields": fields}
		if status != cur.Status {
			detail["status"] = map[string]any{"from": cur.Status, "to": status}
		}
		tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: journal.ID(id), Op: journal.OpUpdated, Actor: actor, Detail: detail})
		return nil
	})
	if err != nil {
		return false, err
	}
	return current, nil
}

// Delete 软删资源并清空明文口令与敏感 Extra 键, 保留 secret_sha256 作为防重入墓碑.
func (s *Service) Delete(ctx context.Context, actor journal.Actor, scope, id int64) error {
	return s.w.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.lockRow(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE resources SET password = '', extra = extra - $2::text[], deleted_at = now() WHERE id = $1`,
			id, SecretExtraKeys); err != nil {
			return err
		}
		tx.Record(journal.Entry{OrganizationID: cur.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(id), Op: journal.OpDeleted,
			Actor: actor, Detail: map[string]any{"label": cur.DisplayLabel()}})
		return nil
	})
}

const secretQuery = `SELECT ` + selectCols + `, c.password, c.secret_sha256 FROM resources c
	WHERE c.id = $1 AND c.deleted_at IS NULL AND ($2 = 0 OR c.organization_id = $2)`

func scanSecret(row *sql.Row) (SecretValue, error) {
	var v SecretValue
	var sha string
	c, err := scanResource(func(dest ...any) error { return row.Scan(append(dest, &v.Password, &sha)...) })
	if errors.Is(err, sql.ErrNoRows) {
		return SecretValue{}, ErrNotFound
	}
	if err != nil {
		return SecretValue{}, err
	}
	v.Resource = c
	v.Fingerprint = fingerprint(c.Kind, c.Address, c.Username, sha, c.Extra)
	return v, nil
}

// Reveal 在单事务内读取明文口令与完整 Extra 并记录 value_read 审计流水 (via 为 rest 或 tool), 提交后返回明文.
func (s *Service) Reveal(ctx context.Context, actor journal.Actor, scope, id int64, via string) (SecretValue, error) {
	if via != "rest" && via != "tool" {
		return SecretValue{}, invalidf("unsupported value read via %q", via)
	}
	var v SecretValue
	err := s.w.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		if v, err = scanSecret(tx.QueryRowContext(ctx, secretQuery, id, scope)); err != nil {
			return err
		}
		tx.Record(journal.Entry{OrganizationID: v.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(id), Op: journal.OpValueRead,
			Actor: actor, Detail: map[string]any{"via": via}})
		return nil
	})
	if err != nil {
		return SecretValue{}, err
	}
	return v, nil
}

// Secret 仅供进程内探测与网桥拨号读取明文与指纹, 跳过审计流水.
func (s *Service) Secret(ctx context.Context, id int64) (SecretValue, error) {
	return scanSecret(s.store.db.QueryRowContext(ctx, secretQuery, id, 0))
}

// AnchoredTx 在调用方事务内返回组织中锚定于 hostIDs 的全部资源编号 (含已删除行).
func (s *Service) AnchoredTx(ctx context.Context, tx *journal.Tx, org int64, hostIDs []int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM resources WHERE organization_id = $1 AND host_id = ANY($2) ORDER BY id`, org, hostIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// LockLiveTx 以 FOR SHARE 锁住未删除资源以与 Delete 互斥, 并在同一事务内返回该行; 已删除或不存在返回 ErrNotFound.
func (s *Service) LockLiveTx(ctx context.Context, tx *journal.Tx, id int64) (Resource, error) {
	c, err := scanResource(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM resources c WHERE c.id = $1 AND c.deleted_at IS NULL FOR SHARE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Resource{}, ErrNotFound
	}
	if err != nil {
		return Resource{}, err
	}
	return redact(c), nil
}

func recordRows(tx *journal.Tx, actor journal.Actor, rows map[int64]*touched, extra map[string]any) {
	ids := slices.Sorted(maps.Keys(rows))
	for _, id := range ids {
		r := rows[id]
		if !r.live {
			continue
		}
		detail := maps.Clone(extra)
		detail["fields"] = r.fields
		tx.Record(journal.Entry{OrganizationID: r.org, Kind: journal.KindResource, EntityID: journal.ID(id), Op: journal.OpUpdated, Actor: actor, Detail: detail})
	}
}

type touched struct {
	org    int64
	live   bool
	fields []string
}

func collectTouched(ctx context.Context, tx *journal.Tx, into map[int64]*touched, field, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, org int64
		var live bool
		if err := rows.Scan(&id, &org, &live); err != nil {
			return err
		}
		t := into[id]
		if t == nil {
			t = &touched{org: org, live: live}
			into[id] = t
		}
		t.fields = append(t.fields, field)
	}
	return rows.Err()
}

// RebindHostsTx 在主机归并事务内按组织升序加身份锁, 改写受影响资源的 host_id 与 source_host_id, 并重推存活资源平面与合并重复身份.
func (s *Service) RebindHostsTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, hosts map[int64]int64) error {
	froms := slices.DeleteFunc(slices.Sorted(maps.Keys(hosts)), func(from int64) bool { return from <= 0 || hosts[from] <= 0 || hosts[from] == from })
	if len(froms) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT organization_id FROM resources
		WHERE host_id = ANY($1) OR source_host_id = ANY($1) ORDER BY organization_id`, froms)
	if err != nil {
		return err
	}
	var orgs []int64
	for rows.Next() {
		var org int64
		if err := rows.Scan(&org); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, org)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, org := range orgs {
		if err := lockOrganization(ctx, tx, org); err != nil {
			return err
		}
	}
	var anchored []int64
	for _, from := range froms {
		touched := map[int64]*touched{}
		if err := collectTouched(ctx, tx, touched, "host_id",
			`UPDATE resources SET host_id = $2 WHERE host_id = $1 RETURNING id, organization_id, deleted_at IS NULL`, from, hosts[from]); err != nil {
			return err
		}
		if err := collectTouched(ctx, tx, touched, "source_host_id",
			`UPDATE resources SET source_host_id = $2 WHERE source_host_id = $1 RETURNING id, organization_id, deleted_at IS NULL`, from, hosts[from]); err != nil {
			return err
		}
		recordRows(tx, actor, touched, map[string]any{"merged_from": from})
		for id, r := range touched {
			if r.live && slices.Contains(r.fields, "host_id") {
				anchored = append(anchored, id)
			}
		}
	}
	slices.Sort(anchored)
	anchored = slices.Compact(anchored)
	dropped := map[int64]bool{}
	for _, id := range anchored {
		if dropped[id] {
			continue
		}
		dropID, err := s.renetworkTx(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if dropID > 0 {
			dropped[dropID] = true
		}
	}
	return nil
}

// moveNetworkTx 在已持有组织身份锁的事务内迁移资源平面, 若目标平面存在同身份存活资源则先归并至较小 ID.
func (s *Service) moveNetworkTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, cur lockedRow, toNetID *int64, extraDetail map[string]any) (int64, error) {
	dup, err := identityHolder(ctx, tx, cur.OrganizationID, cur.Kind, idOf(toNetID), cur.Address, cur.Username, cur.secretSHA, false, cur.ID)
	if err != nil {
		return 0, err
	}
	targetID := cur.ID
	var dropID int64
	if dup > 0 {
		keep, drop := min(cur.ID, dup), max(cur.ID, dup)
		if err := s.collapseTx(ctx, tx, actor, keep, drop); err != nil {
			return 0, err
		}
		dropID = drop
		if keep != cur.ID {
			return dropID, nil
		}
		targetID = keep
	}
	if _, err := tx.ExecContext(ctx, `UPDATE resources SET network_id = $2 WHERE id = $1`, targetID, toNetID); err != nil {
		return 0, err
	}
	detail := map[string]any{"fields": []string{"network_id"}}
	maps.Copy(detail, extraDetail)
	tx.Record(journal.Entry{OrganizationID: cur.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(targetID), Op: journal.OpUpdated,
		Actor: actor, Detail: detail})
	return dropID, nil
}

func (s *Service) renetworkTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, id int64) (int64, error) {
	cur, err := s.lockRow(ctx, tx, 0, id)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	networkID, err := s.networkTx(ctx, tx, actor, cur.OrganizationID, cur.Resource, 0, idOf(cur.NetworkID))
	if err != nil || idOf(networkID) == idOf(cur.NetworkID) {
		return 0, err
	}
	return s.moveNetworkTx(ctx, tx, actor, cur, networkID, nil)
}

// RebindNetworkTx 在平面归并事务内将 fromNetID 的资源迁移至 toNetID, 存活资源若触发身份冲突则归并至较小 ID.
func (s *Service) RebindNetworkTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromNetID, toNetID int64) error {
	if fromNetID <= 0 || toNetID <= 0 || fromNetID == toNetID {
		return nil
	}
	orgRows, err := tx.QueryContext(ctx, `SELECT DISTINCT organization_id FROM resources WHERE network_id = $1 ORDER BY organization_id`, fromNetID)
	if err != nil {
		return err
	}
	var orgs []int64
	for orgRows.Next() {
		var org int64
		if err := orgRows.Scan(&org); err != nil {
			orgRows.Close()
			return err
		}
		orgs = append(orgs, org)
	}
	if err := orgRows.Close(); err != nil {
		return err
	}
	for _, org := range orgs {
		if err := lockOrganization(ctx, tx, org); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE resources SET network_id = $2 WHERE network_id = $1 AND deleted_at IS NOT NULL`, fromNetID, toNetID); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM resources WHERE network_id = $1 AND deleted_at IS NULL ORDER BY id FOR UPDATE`, fromNetID)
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
	if err := rows.Close(); err != nil {
		return err
	}
	dropped := map[int64]bool{}
	extra := map[string]any{"merged_from_network": fromNetID}
	for _, id := range ids {
		if dropped[id] {
			continue
		}
		cur, err := s.lockRow(ctx, tx, 0, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		dropID, err := s.moveNetworkTx(ctx, tx, actor, cur, &toNetID, extra)
		if err != nil {
			return err
		}
		if dropID > 0 {
			dropped[dropID] = true
		}
	}
	return nil
}

// ReconcileNetworks 为 network_id 为空的存活资源重新推导网络平面 (冲突时自动归并).
func (s *Service) ReconcileNetworks(ctx context.Context, actor journal.Actor) (int, error) {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, organization_id FROM resources WHERE deleted_at IS NULL AND network_id IS NULL ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type item struct{ id, org int64 }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.org); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var n int
	var errs []error
	for _, it := range items {
		var set bool
		err := s.w.InTx(ctx, func(tx *journal.Tx) error {
			set = false
			if err := lockOrganization(ctx, tx, it.org); err != nil {
				return err
			}
			cur, err := s.lockRow(ctx, tx, 0, it.id)
			if errors.Is(err, ErrNotFound) || (err == nil && cur.NetworkID != nil) {
				return nil
			}
			if err != nil {
				return err
			}
			networkID, err := s.networkTx(ctx, tx, actor, cur.OrganizationID, cur.Resource, 0, 0)
			if err != nil || networkID == nil {
				return err
			}
			if _, err := s.moveNetworkTx(ctx, tx, actor, cur, networkID, nil); err != nil {
				return err
			}
			set = true
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			errs = append(errs, fmt.Errorf("resource %d: %w", it.id, err))
			continue
		}
		if set {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// ReconcileAddresses 将非规范地址改写为 normalizeAddress 形式; 存活行冲突时归并, 墓碑行直接规范化以保持去重匹配.
func (s *Service) ReconcileAddresses(ctx context.Context, actor journal.Actor) (int, error) {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, organization_id, kind, address FROM resources WHERE address <> '' ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type item struct{ id, org int64 }
	var items []item
	for rows.Next() {
		var it item
		var kind, address string
		if err := rows.Scan(&it.id, &it.org, &kind, &address); err != nil {
			rows.Close()
			return 0, err
		}
		if normalizeAddress(kind, address) != address {
			items = append(items, it)
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var n int
	var errs []error
	for _, it := range items {
		var set bool
		err := s.w.InTx(ctx, func(tx *journal.Tx) error {
			set = false
			if err := lockOrganization(ctx, tx, it.org); err != nil {
				return err
			}
			cur, err := s.lockRow(ctx, tx, 0, it.id)
			if errors.Is(err, ErrNotFound) {
				var kind, address string
				err := tx.QueryRowContext(ctx, `SELECT kind, address FROM resources WHERE id = $1 AND deleted_at IS NOT NULL FOR UPDATE`, it.id).Scan(&kind, &address)
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
				if norm := normalizeAddress(kind, address); norm != address {
					if _, err := tx.ExecContext(ctx, `UPDATE resources SET address = $2 WHERE id = $1`, it.id, norm); err != nil {
						return err
					}
					set = true
				}
				return nil
			}
			if err != nil {
				return err
			}
			norm := normalizeAddress(cur.Kind, cur.Address)
			if norm == cur.Address {
				return nil
			}
			set = true
			dup, err := identityHolder(ctx, tx, cur.OrganizationID, cur.Kind, idOf(cur.NetworkID), norm, cur.Username, cur.secretSHA, false, cur.ID)
			if err != nil {
				return err
			}
			if dup > 0 {
				keep, drop := min(cur.ID, dup), max(cur.ID, dup)
				if err := s.collapseTx(ctx, tx, actor, keep, drop); err != nil {
					return err
				}
				if keep != cur.ID {
					return nil
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE resources SET address = $2 WHERE id = $1`, cur.ID, norm); err != nil {
				return err
			}
			tx.Record(journal.Entry{OrganizationID: cur.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(cur.ID), Op: journal.OpUpdated,
				Actor: actor, Detail: map[string]any{"fields": []string{"address"}}})
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			errs = append(errs, fmt.Errorf("resource %d: %w", it.id, err))
			continue
		}
		if set {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// collapseTx 在已持有组织身份锁的事务内将 dropID 并入 keepID, 改写子资源与跨领域引用后物理删除 dropID (不留墓碑).
func (s *Service) collapseTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, keepID, dropID int64) error {
	keep, err := s.lockRow(ctx, tx, 0, keepID)
	if err != nil {
		return err
	}
	drop, err := s.lockRow(ctx, tx, 0, dropID)
	if err != nil {
		return err
	}
	var set pgdb.Filter
	var fields []string
	if keep.HostID == nil && drop.HostID != nil {
		set.Add("host_id = $%d", *drop.HostID)
		fields = append(fields, "host_id")
	}
	if keep.SourceHostID == nil && drop.SourceHostID != nil {
		set.Add("source_host_id = $%d", *drop.SourceHostID)
		fields = append(fields, "source_host_id")
	}
	switch {
	case idOf(keep.SourceResourceID) == dropID:
		var nextSrc *int64
		if drop.SourceResourceID != nil && *drop.SourceResourceID != keepID {
			nextSrc = drop.SourceResourceID
		}
		set.Add("source_resource_id = $%d", nextSrc)
		fields = append(fields, "source_resource_id")
	case keep.SourceResourceID == nil && drop.SourceResourceID != nil && *drop.SourceResourceID != keepID:
		set.Add("source_resource_id = $%d", *drop.SourceResourceID)
		fields = append(fields, "source_resource_id")
	}
	if keep.SourceMethod == "" && drop.SourceMethod != "" {
		set.Add("source_method = $%d", drop.SourceMethod)
		fields = append(fields, "source_method")
	}
	if keep.Source == "" && drop.Source != "" {
		set.Add("source = $%d", drop.Source)
		fields = append(fields, "source")
	}
	if keep.Title == "" && drop.Title != "" {
		set.Add("title = $%d", drop.Title)
		fields = append(fields, "title")
	}
	if keep.Summary == "" && drop.Summary != "" {
		set.Add("summary = $%d", drop.Summary)
		fields = append(fields, "summary")
	}
	if len(fields) > 0 {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE resources SET %s WHERE id = $%d`, strings.Join(set.Conds, ", "), len(set.Args)+1),
			append(set.Args, keepID)...); err != nil {
			return err
		}
		tx.Record(journal.Entry{OrganizationID: keep.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(keepID), Op: journal.OpUpdated,
			Actor: actor, Detail: map[string]any{"fields": fields, "merged_resource": dropID}})
	}
	children := map[int64]*touched{}
	if err := collectTouched(ctx, tx, children, "source_resource_id",
		`UPDATE resources SET source_resource_id = CASE WHEN id = $2 THEN NULL ELSE $2 END WHERE source_resource_id = $1 RETURNING id, organization_id, deleted_at IS NULL`, dropID, keepID); err != nil {
		return err
	}
	recordRows(tx, actor, children, map[string]any{"merged_resource": dropID})
	for _, mp := range s.deps.MergeParticipants {
		if err := mp.MergingTx(ctx, tx, actor, dropID, keepID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM resources WHERE id = $1`, dropID); err != nil {
		return err
	}
	tx.Record(journal.Entry{OrganizationID: drop.OrganizationID, Kind: journal.KindResource, EntityID: journal.ID(dropID), Op: journal.OpDeleted,
		Actor: actor, Detail: map[string]any{"merged_into": keepID, "label": drop.DisplayLabel()}})
	return nil
}

const orgResources = `organization_id = $1 AND deleted_at IS NULL`

func orgDeletionCounts(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, orgID int64) (map[string]int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM resources WHERE `+orgResources, orgID).Scan(&n)
	return map[string]int64{"resources": n}, err
}

// OrganizationDeletingTx 统计将随组织外键级联删除的存活资源数.
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, _ journal.Actor) (map[string]int64, error) {
	return orgDeletionCounts(ctx, tx, orgID)
}

func (s *Service) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	counts, err := orgDeletionCounts(ctx, s.store.db, orgID)
	return counts, nil, err
}

func (s *Service) List(ctx context.Context, scope int64, f Filter) (httpx.Page[Resource], error) {
	if scope > 0 {
		f.OrganizationID = scope
	}
	page, err := s.store.List(ctx, f)
	for i := range page.Items {
		page.Items[i] = redact(page.Items[i])
	}
	return page, err
}

func (s *Service) Get(ctx context.Context, scope, id int64) (Resource, error) {
	c, err := scanResource(s.store.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM resources c
		WHERE c.id = $1 AND c.deleted_at IS NULL AND ($2 = 0 OR c.organization_id = $2)`, id, scope).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Resource{}, ErrNotFound
	}
	if err != nil {
		return Resource{}, err
	}
	return redact(c), nil
}

func (s *Service) Tallies(ctx context.Context, scope int64, f Filter) ([]Tally, error) {
	if scope > 0 {
		f.OrganizationID = scope
	}
	return s.store.Tallies(ctx, f)
}

func (s *Service) Count(ctx context.Context) (int, error) { return s.store.Count(ctx) }

func (s *Service) CountByHostIDs(ctx context.Context, hostIDs []int64) (int, error) {
	return s.store.CountByHostIDs(ctx, hostIDs)
}

// Labels 批量返回资源展示名 (含已软删行).
func (s *Service) Labels(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT `+selectCols+` FROM resources c WHERE c.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanResource(rows.Scan)
		if err != nil {
			return nil, err
		}
		out[c.ID] = c.DisplayLabel()
	}
	return out, rows.Err()
}

func (s *Service) ByIDs(ctx context.Context, ids []int64) (map[int64]Resource, error) {
	out := map[int64]Resource{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT `+selectCols+` FROM resources c WHERE c.id = ANY($1) AND c.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanResource(rows.Scan)
		if err != nil {
			return nil, err
		}
		out[c.ID] = redact(c)
	}
	return out, rows.Err()
}

// Logins 返回组织内全部有效 SSH 跳板资源 (不分页, 按编号升序, 已脱敏).
func (s *Service) Logins(ctx context.Context, orgID int64) ([]Resource, error) {
	rows, err := s.store.db.QueryContext(ctx, `SELECT `+selectCols+` FROM resources c
		WHERE c.organization_id = $1 AND c.deleted_at IS NULL AND c.status = 'valid' AND c.kind = ANY($2) ORDER BY c.id`,
		orgID, dialer.HopResourceKinds[dialer.HopSSH])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Resource
	for rows.Next() {
		c, err := scanResource(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, redact(c))
	}
	return out, rows.Err()
}

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, ids)
}
