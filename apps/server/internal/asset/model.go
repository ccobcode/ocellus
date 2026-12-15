// Package asset 维护全局网络平面, 主机, 组织成员关系, 资产, 路径, 证书与指纹规则库.
package asset

import (
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	KindEndpoint = "endpoint"
	KindSite     = "site"

	HostKindIP     = "ip"
	HostKindDomain = "domain"

	SourceRegistered = "registered"
	SourceDerived    = "derived"

	CDNKindCDN   = "cdn"
	CDNKindWAF   = "waf"
	CDNKindCloud = "cloud"

	RelationA      = "a"
	RelationAAAA   = "aaaa"
	RelationCNAME  = "cname"
	RelationCert   = "cert"
	RelationOrigin = "origin"
)

// InvalidError 表示输入参数或布尔 DSL 语法错误 (HTTP 400).
type InvalidError struct {
	Msg, Key string
	Args     map[string]any
}

func (e InvalidError) Error() string { return e.Msg }

func (InvalidError) HTTPStatus() int { return http.StatusBadRequest }

func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// NotFoundError 表示请求记录不存在 (HTTP 404).
type NotFoundError struct {
	Msg, Key string
	Args     map[string]any
}

func (e NotFoundError) Error() string { return e.Msg }

func (NotFoundError) HTTPStatus() int { return http.StatusNotFound }

func (e NotFoundError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func notFoundf(format string, args ...any) error {
	return NotFoundError{Msg: fmt.Sprintf(format, args...)}
}

// ConflictError 表示写入与既有记录冲突 (HTTP 409).
type ConflictError struct {
	Msg, Key string
	Args     map[string]any
}

func (e ConflictError) Error() string { return e.Msg }

func (ConflictError) HTTPStatus() int { return http.StatusConflict }

func (e ConflictError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func conflictf(format string, args ...any) error {
	return ConflictError{Msg: fmt.Sprintf(format, args...)}
}

// RefusedError 表示入组织或平面准入拒绝: 命中排除规则时包装 organization.ExcludedError, 否则携带平面或成员拒绝键 (HTTP 400).
type RefusedError struct {
	Msg, Key string
	Args     map[string]any
	Cause    error
}

func (e RefusedError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Msg
}

func (e RefusedError) Unwrap() error { return e.Cause }

func (e RefusedError) HTTPStatus() int {
	if s, ok := e.Cause.(interface{ HTTPStatus() int }); ok {
		return s.HTTPStatus()
	}
	return http.StatusBadRequest
}

func (e RefusedError) ErrorKey() (string, map[string]any) {
	if k, ok := e.Cause.(interface {
		ErrorKey() (string, map[string]any)
	}); ok {
		return k.ErrorKey()
	}
	return e.Key, e.Args
}

func NormalizeTLSVersion(raw string) (string, bool) { return rule.NormalizeTLSVersion(raw) }

func NormalizeCertSerial(raw string) (string, bool) { return rule.NormalizeCertSerial(raw) }

func ScrubNUL(s string) string { return rule.ScrubNUL(s) }

func ExtractHTMLTitle(raw string) string { return rule.ExtractHTMLTitle(raw) }

// Observation 为单次资产观测: 含 Hostname 为站点, 否则为端点.
type Observation struct {
	NetworkID int64   `json:"network_id,omitempty"`
	IP        *string `json:"ip,omitempty"`
	Port      int     `json:"port"`
	Transport string  `json:"transport,omitempty"`
	Hostname  string  `json:"hostname,omitempty"`
	Protocol  string  `json:"protocol,omitempty"`
	Security  string  `json:"security,omitempty"`
	Status    string  `json:"status,omitempty"`

	RawBanner      string `json:"raw_banner,omitempty"`
	HTTPStatusCode *int   `json:"http_status_code,omitempty"`
	HTTPTitle      string `json:"http_title,omitempty"`
	HTTPHeaders    string `json:"http_headers,omitempty"`
	HTTPBody       string `json:"http_body,omitempty"`
	IconHash       *int64 `json:"icon_hash,omitempty"`
	IconMD5        string `json:"icon_md5,omitempty"`
	IconSHA256     string `json:"icon_sha256,omitempty"`

	CertificateSHA256    string     `json:"certificate_sha256,omitempty"`
	CertificateSubject   string     `json:"certificate_subject,omitempty"`
	CertificateIssuer    string     `json:"certificate_issuer,omitempty"`
	CertificateNotBefore *time.Time `json:"certificate_not_before,omitempty"`
	CertificateNotAfter  *time.Time `json:"certificate_not_after,omitempty"`
	CertificateSANs      []string   `json:"certificate_sans,omitempty"`
	CertificateSerial    string     `json:"certificate_serial,omitempty"`

	TLSVersion string `json:"tls_version,omitempty"`
	TLSCipher  string `json:"tls_cipher,omitempty"`

	Technologies []string `json:"technologies,omitempty"`

	Country string `json:"country,omitempty"`
	ASN     *int   `json:"asn,omitempty"`
	ASNName string `json:"asn_name,omitempty"`
	OS      string `json:"os,omitempty"`

	LastSeenAt time.Time `json:"-"`
}

func (o *Observation) HasIP() bool { return o.IP != nil && strings.TrimSpace(*o.IP) != "" }

func (o *Observation) Normalize() {
	o.Hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o.Hostname)), ".")
	if a, err := netip.ParseAddr(o.Hostname); err == nil {
		o.Hostname = a.String()
	}
	o.Transport = strings.ToLower(strings.TrimSpace(o.Transport))
	o.Protocol = strings.ToLower(strings.TrimSpace(o.Protocol))
	o.Security = strings.ToLower(strings.TrimSpace(o.Security))
	o.Status = strings.ToLower(strings.TrimSpace(o.Status))
	o.CertificateSHA256 = strings.ToLower(strings.TrimSpace(o.CertificateSHA256))
	o.IconMD5 = strings.ToLower(strings.TrimSpace(o.IconMD5))
	o.IconSHA256 = strings.ToLower(strings.TrimSpace(o.IconSHA256))
	for _, f := range []*string{
		&o.RawBanner, &o.HTTPTitle, &o.HTTPHeaders, &o.HTTPBody, &o.Protocol, &o.TLSCipher,
		&o.CertificateSubject, &o.CertificateIssuer, &o.OS, &o.ASNName, &o.Hostname,
	} {
		*f = ScrubNUL(*f)
	}
	o.HTTPTitle = strings.TrimSpace(o.HTTPTitle)
	if o.HTTPTitle == "" && o.HTTPBody != "" {
		o.HTTPTitle = ExtractHTMLTitle(o.HTTPBody)
	}
	for i := range o.Technologies {
		o.Technologies[i] = ScrubNUL(strings.TrimSpace(o.Technologies[i]))
	}
	for i := range o.CertificateSANs {
		o.CertificateSANs[i] = ScrubNUL(strings.TrimSpace(o.CertificateSANs[i]))
	}
}

type Asset struct {
	Kind                 string     `json:"kind"`
	ID                   int64      `json:"id"`
	HostID               int64      `json:"host_id"`
	NetworkID            int64      `json:"network_id"`
	NetworkKey           string     `json:"network_key,omitempty"`
	Host                 string     `json:"host"`
	IP                   *string    `json:"ip,omitempty"`
	Hostname             string     `json:"hostname,omitempty"`
	Port                 int        `json:"port"`
	Transport            string     `json:"transport"`
	Protocol             string     `json:"protocol,omitempty"`
	Security             string     `json:"security"`
	Status               string     `json:"status"`
	RawBanner            string     `json:"raw_banner,omitempty"`
	BannerSHA256         string     `json:"banner_sha256,omitempty"`
	HTTPStatusCode       *int       `json:"http_status_code,omitempty"`
	HTTPTitle            string     `json:"http_title,omitempty"`
	HTTPHeaders          string     `json:"http_headers,omitempty"`
	BodySHA256           string     `json:"body_sha256,omitempty"`
	HeadersSHA256        string     `json:"headers_sha256,omitempty"`
	IconHash             *int64     `json:"icon_hash,omitempty"`
	IconMD5              string     `json:"icon_md5,omitempty"`
	IconSHA256           string     `json:"icon_sha256,omitempty"`
	CertificateSHA256    string     `json:"certificate_sha256,omitempty"`
	CertificateSubject   string     `json:"certificate_subject,omitempty"`
	CertificateIssuer    string     `json:"certificate_issuer,omitempty"`
	CertificateNotBefore *time.Time `json:"certificate_not_before,omitempty"`
	CertificateNotAfter  *time.Time `json:"certificate_not_after,omitempty"`
	CertificateSANs      []string   `json:"certificate_sans,omitempty"`
	CertificateSerial    string     `json:"certificate_serial,omitempty"`
	TLSVersion           string     `json:"tls_version,omitempty"`
	TLSCipher            string     `json:"tls_cipher,omitempty"`
	Technologies         []string   `json:"technologies"`
	Country              string     `json:"country,omitempty"`
	ASN                  *int       `json:"asn,omitempty"`
	ASNName              string     `json:"asn_name,omitempty"`
	OS                   string     `json:"os,omitempty"`
	FirstSeenAt          time.Time  `json:"first_seen_at"`
	LastSeenAt           time.Time  `json:"last_seen_at"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// AssetRow 是资产台账的一行: 资产与其主机的成员组织.
type AssetRow struct {
	Asset
	Organizations []int64 `json:"organizations"`
}

func (a Asset) Ref() Ref {
	return newRef(a.ID, a.Kind, a.Host, a.Port, a.Transport)
}

type AssetFilter struct {
	Query          string
	Host           string
	NetworkID      int64
	Kind           string
	Port           int
	Transport      string
	Protocol       string
	Status         string
	OrganizationID int64
	Limit          int
	Offset         int
	Sort           string
}

type Ref struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Transport string `json:"transport"`
	Label     string `json:"label"`
}

func newRef(id int64, kind, host string, port int, transport string) Ref {
	return Ref{ID: id, Kind: kind, Host: host, Port: port, Transport: transport, Label: assetLabel(host, port, transport)}
}

func assetLabel(host string, port int, transport string) string {
	h := host
	if !strings.Contains(h, "/") && strings.Count(h, ":") >= 2 {
		h = "[" + h + "]"
	}
	label := h + ":" + strconv.Itoa(port)
	if transport == "udp" {
		label += "/udp"
	}
	return label
}

// Host 为全局主机行 (IP 或域名); 地理, ASN, CDN 与 scanned_at 仅用于 IP, probed_at 仅用于域名.
type Host struct {
	ID             int64      `json:"id"`
	NetworkID      int64      `json:"network_id"`
	NetworkKey     string     `json:"network_key,omitempty"`
	Key            string     `json:"key"`
	Kind           string     `json:"kind"`
	IP             string     `json:"ip,omitempty"`
	Domain         string     `json:"domain,omitempty"`
	SourceMethod   string     `json:"source_method,omitempty"`
	SourceHostID   *int64     `json:"source_host_id,omitempty"`
	SourceHost     string     `json:"source_host,omitempty"`
	SourceSurveyID *int64     `json:"source_survey_id,omitempty"`
	ASN            *int       `json:"asn,omitempty"`
	ASNName        string     `json:"asn_name,omitempty"`
	Country        string     `json:"country,omitempty"`
	OS             string     `json:"os,omitempty"`
	CDNKind        string     `json:"cdn_kind,omitempty"`
	CDN            string     `json:"cdn,omitempty"`
	ScannedAt      *time.Time `json:"scanned_at,omitempty"`
	ProbedAt       *time.Time `json:"probed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type HostRegisterInput struct {
	NetworkID      int64
	Key            string
	SourceMethod   string
	SourceHostID   int64
	SourceSurveyID int64
}

// Edge 报告主机是否为 CDN 或 WAF 边缘节点 (cloud 不算).
func (h Host) Edge() bool { return h.CDNKind == CDNKindCDN || h.CDNKind == CDNKindWAF }

type CreatedBy struct {
	Kind string `json:"created_by_kind"`
	ID   string `json:"created_by_id"`
}

// HostMembership 汇总主机在组织内的成员归属: 存在 registered 条目时为 registered, 否则为 derived.
type HostMembership struct {
	Source    string   `json:"source"`
	Sources   []string `json:"sources"`
	SourceIDs []int64  `json:"-"`
	CreatedBy
	Remark    string    `json:"remark,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type HostRelation struct {
	Kind        string    `json:"kind"`
	Direction   string    `json:"direction"`
	HostID      int64     `json:"host_id"`
	Host        string    `json:"host"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

type HostRow struct {
	Host
	Assets        int64           `json:"assets"`
	Relations     []HostRelation  `json:"relations"`
	Organizations []int64         `json:"organizations"`
	Membership    *HostMembership `json:"membership,omitempty"`
	Excluded      bool            `json:"excluded,omitempty"`
}

type HostFilter struct {
	Query          string
	IDs            []int64
	NetworkID      int64
	Kind           string
	Source         string
	OrganizationID int64
	// Apex 按根域分组过滤 (取根域或 ApexNone).
	Apex    string
	Country string
	ASN     *int
	Limit   int
	Offset  int
	Sort    string
}

type Certificate struct {
	SHA256    string     `json:"sha256"`
	Serial    string     `json:"serial,omitempty"`
	Subject   string     `json:"subject,omitempty"`
	Issuer    string     `json:"issuer,omitempty"`
	NotBefore *time.Time `json:"not_before,omitempty"`
	NotAfter  *time.Time `json:"not_after,omitempty"`
	SANs      []string   `json:"sans"`
}

type Observed struct {
	Protocol       string       `json:"protocol,omitempty"`
	Security       string       `json:"security"`
	Status         string       `json:"status"`
	RawBanner      string       `json:"raw_banner,omitempty"`
	BannerSHA256   string       `json:"banner_sha256,omitempty"`
	HTTPStatusCode *int         `json:"http_status_code,omitempty"`
	HTTPTitle      string       `json:"http_title,omitempty"`
	HTTPHeaders    string       `json:"http_headers,omitempty"`
	HTTPBody       string       `json:"http_body,omitempty"`
	BodySHA256     string       `json:"body_sha256,omitempty"`
	HeadersSHA256  string       `json:"headers_sha256,omitempty"`
	IconHash       *int64       `json:"icon_hash,omitempty"`
	IconMD5        string       `json:"icon_md5,omitempty"`
	IconSHA256     string       `json:"icon_sha256,omitempty"`
	TLSVersion     string       `json:"tls_version,omitempty"`
	TLSCipher      string       `json:"tls_cipher,omitempty"`
	Certificate    *Certificate `json:"certificate"`
	Technologies   []string     `json:"technologies"`
	FirstSeenAt    time.Time    `json:"first_seen_at"`
	LastSeenAt     time.Time    `json:"last_seen_at"`
}

type EndpointDetail struct {
	ID        int64  `json:"id"`
	Port      int    `json:"port"`
	Transport string `json:"transport"`
	Observed
}

type SiteRef struct {
	ID             int64     `json:"id"`
	Hostname       string    `json:"hostname"`
	Port           int       `json:"port"`
	Protocol       string    `json:"protocol,omitempty"`
	Security       string    `json:"security"`
	Status         string    `json:"status"`
	HTTPStatusCode *int      `json:"http_status_code,omitempty"`
	HTTPTitle      string    `json:"http_title,omitempty"`
	Technologies   []string  `json:"technologies"`
	FirstSeenAt    time.Time `json:"first_seen_at"`
	LastSeenAt     time.Time `json:"last_seen_at"`
}

type RelatedItem struct {
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	IP       string `json:"ip,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	Port     int    `json:"port"`
}

type RelatedHost struct {
	IP string `json:"ip"`
}

type Related struct {
	ByCertificate []RelatedItem `json:"by_certificate"`
	ByIcon        []RelatedItem `json:"by_icon"`
	ByASN         []RelatedHost `json:"by_asn"`
}

type HostBrief struct {
	ID           int64  `json:"id"`
	Key          string `json:"key"`
	Kind         string `json:"kind"`
	SourceMethod string `json:"source_method,omitempty"`
}

type HostDetail struct {
	Host         HostRow          `json:"host"`
	Networks     []HostNetwork    `json:"networks"`
	LocalNetwork *Network         `json:"local_network,omitempty"`
	LocalAssets  []Asset          `json:"local_assets"`
	DerivedHosts []HostBrief      `json:"derived_hosts"`
	Relations    []HostRelation   `json:"relations"`
	Endpoints    []EndpointDetail `json:"endpoints"`
	Sites        []SiteRef        `json:"sites"`
	Related      Related          `json:"related"`
}

type AssetInfo struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	HostID     int64  `json:"host_id"`
	NetworkID  int64  `json:"network_id"`
	NetworkKey string `json:"network_key,omitempty"`
	Host       string `json:"host"`
	IP         string `json:"ip,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	Port       int    `json:"port"`
	Transport  string `json:"transport"`
	Label      string `json:"label"`
	Observed
}

type SiteIP struct {
	IP          string    `json:"ip"`
	ASN         *int      `json:"asn,omitempty"`
	ASNName     string    `json:"asn_name,omitempty"`
	Country     string    `json:"country,omitempty"`
	CDN         string    `json:"cdn,omitempty"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

type AssetDetail struct {
	Asset   AssetInfo `json:"asset"`
	Host    HostRow   `json:"host"`
	IPs     []SiteIP  `json:"ips"`
	Related Related   `json:"related"`
}

type Fingerprint struct {
	ID          int64     `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	RuleDSL     string    `json:"rule_dsl"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	Remark      string    `json:"remark,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type FingerprintFilter struct {
	Query    string
	Category string
	Enabled  *bool
	Limit    int
	Offset   int
	Sort     string
}

type CountItem struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type Distribution struct {
	Total int64       `json:"total"`
	Items []CountItem `json:"items"`
}

type StatsOverview struct {
	Hosts               int64        `json:"hosts"`
	Endpoints           int64        `json:"endpoints"`
	Sites               int64        `json:"sites"`
	Certificates        int64        `json:"certificates"`
	Fingerprints        int64        `json:"fingerprints"`
	FingerprintsEnabled int64        `json:"fingerprints_enabled"`
	SeenLast24h         int64        `json:"seen_last_24h"`
	TopPorts            Distribution `json:"top_ports"`
	TopProtocols        Distribution `json:"top_protocols"`
	TopTechnologies     Distribution `json:"top_technologies"`
	TopCountries        Distribution `json:"top_countries"`
}
