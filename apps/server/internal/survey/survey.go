// Package survey 编排主机测绘作业 (surveys) 与节点扫描任务 (node_tasks).
package survey

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// MaxAttempts 限制单任务的最大领取次数 (节点主动交还的 Release 退还尝试次数).
const MaxAttempts = 3

// MaxAutoDepth 与 maxDerivedHosts 限制自动派生测绘的递归深度与单任务扇出上限, 阻断无限派生环路.
const (
	MaxAutoDepth    = 2
	maxDerivedHosts = 32
)

// MethodOrigin 为登记源站 IP 时写入 hosts.source_method 的固定方法键.
const MethodOrigin = "origin"

var hostLabelRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

type InvalidError struct{ Msg, Key string }

func (e InvalidError) Error() string { return e.Msg }

func (InvalidError) HTTPStatus() int { return http.StatusBadRequest }

func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

type NotFoundError struct{ Msg, Key string }

func (e NotFoundError) Error() string { return e.Msg }

func (NotFoundError) HTTPStatus() int { return http.StatusNotFound }

func (e NotFoundError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func notFoundf(format string, args ...any) error {
	return NotFoundError{Msg: fmt.Sprintf(format, args...)}
}

type LeaseLostError struct{ TaskID int64 }

func (e LeaseLostError) Error() string {
	return fmt.Sprintf("node task %d is not leased to this node", e.TaskID)
}

func (LeaseLostError) HTTPStatus() int { return http.StatusConflict }

// CreatedBy 记录测绘发起方; 会话发起时的 TeamID 与 Label 仅落库供结算与派生还原, 不对外输出.
type CreatedBy struct {
	Kind   string `json:"created_by_kind"`
	ID     string `json:"created_by_id"`
	TeamID int64  `json:"-"`
	Label  string `json:"-"`
}

func createdBy(a journal.Actor) CreatedBy {
	return CreatedBy{Kind: string(a.Kind), ID: a.ID, TeamID: a.TeamID, Label: a.Label}
}

func (r CreatedBy) Actor() journal.Actor {
	return journal.Actor{Kind: journal.ActorKind(r.Kind), ID: r.ID, TeamID: r.TeamID, Label: r.Label}
}

func (r CreatedBy) SessionID() int64 {
	if r.Kind != "session" {
		return 0
	}
	id, _ := strconv.ParseInt(r.ID, 10, 64)
	return id
}

type Summary struct {
	IPs           *int     `json:"ips,omitempty"`
	CDNIPs        *int     `json:"cdn_ips,omitempty"`
	CDN           []string `json:"cdn,omitempty"`
	Derived       int      `json:"derived,omitempty"`
	Assets        int64    `json:"assets"`
	Joined        []string `json:"joined,omitempty"`
	JoinedOmitted int      `json:"joined_omitted,omitempty"`
}

const summaryJoined = 25

type TaskCounts struct {
	Total     int `json:"total"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}

// Survey 表示单台主机的测绘作业; OrganizationID 为 0 表示独立测绘.
type Survey struct {
	ID             int64  `json:"id"`
	OrganizationID int64  `json:"organization_id,omitempty"`
	HostID         int64  `json:"host_id"`
	Host           string `json:"host"`
	Port           *int   `json:"port,omitempty"`
	Depth          int    `json:"depth"`
	SourceSurveyID *int64 `json:"source_survey_id,omitempty"`
	CreatedBy
	Summary    Summary    `json:"summary"`
	Tasks      TaskCounts `json:"tasks"`
	Error      string     `json:"error,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Status     string     `json:"status"`
	Remark     string     `json:"remark,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Text 生成绑定组织作业结束时随 host.surveyed 推送给图谱的英文摘要.
func (s Survey) Text() string {
	if s.Status == StatusFailed {
		return fmt.Sprintf("Survey of host %s failed: %s. Assets found so far: %d.%s", s.Host, strings.TrimSuffix(s.Error, "."), s.Summary.Assets, s.Summary.joinedText())
	}
	found := fmt.Sprintf("assets found: %d", s.Summary.Assets)
	if s.Summary.IPs == nil {
		return fmt.Sprintf("Survey of host %s finished: %s.%s", s.Host, found, s.Summary.joinedText())
	}
	resolved := fmt.Sprintf("IPs resolved: %d", *s.Summary.IPs)
	if s.Summary.CDNIPs != nil && *s.Summary.CDNIPs > 0 {
		resolved += fmt.Sprintf(" (on a CDN, not scanned: %d)", *s.Summary.CDNIPs)
	}
	return fmt.Sprintf("Survey of host %s finished: %s; %s.%s", s.Host, resolved, found, s.Summary.joinedText())
}

func (s Summary) joinedText() string {
	if len(s.Joined) == 0 {
		return ""
	}
	text := " Hosts that joined the organization from it: " + strings.Join(s.Joined, ", ")
	if s.JoinedOmitted > 0 {
		text += fmt.Sprintf(" and %d more", s.JoinedOmitted)
	}
	return text + "."
}

type Filter struct {
	Query          string
	Status         string
	OrganizationID int64
	Limit          int
	Offset         int
	Sort           string
}

// Task 表示下发给节点执行的 ip 或 domain 任务.
// AssignedNodeID 非空时锁定至该入口节点并经 Route 跳转, 为空时由目标平面驻场节点领取.
type Task struct {
	ID               int64           `json:"id"`
	NetworkID        int64           `json:"network_id"`
	Key              string          `json:"key"`
	Kind             string          `json:"kind"`
	Payload          nodeapi.Payload `json:"payload"`
	NodeID           *int64          `json:"node_id,omitempty"`
	AssignedNodeID   *int64          `json:"assigned_node_id,omitempty"`
	BridgeID         *int64          `json:"bridge_id,omitempty"`
	BridgeGeneration *int64          `json:"bridge_generation,omitempty"`
	Route            json.RawMessage `json:"route"`
	// RawRoute 仅在领取时于内存传递未脱敏点链供装配跳板, 绝不落库或序列化.
	RawRoute       json.RawMessage `json:"-"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	ClaimedAt      *time.Time      `json:"claimed_at,omitempty"`
	Attempts       int             `json:"attempts"`
	Progress       json.RawMessage `json:"progress"`
	Result         json.RawMessage `json:"result"`
	Error          string          `json:"error,omitempty"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	Status         string          `json:"status"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type Target struct {
	Host string
	IsIP bool
	Port int
}

// Apex 返回域名的可注册根域 (eTLD+1), 无法解析公共后缀时返回原域名.
func Apex(domain string) string {
	if apex, err := publicsuffix.EffectiveTLDPlusOne(domain); err == nil && apex != "" {
		return apex
	}
	return domain
}

// ParseTarget 解析单个 IP, 域名, host:port 或 URL (拒绝多地址 CIDR 与 IPv6 zone).
func ParseTarget(raw string) (Target, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Target{}, invalidf("target cannot be empty")
	}
	var t Target
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return Target{}, invalidf("invalid target URL %q", raw)
		}
		s = u.Hostname()
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return Target{}, invalidf("target %q has an invalid port", raw)
			}
			t.Port = n
		}
	} else if host, port, err := net.SplitHostPort(s); err == nil && host != "" && (strings.Count(s, ":") == 1 || strings.HasPrefix(s, "[")) {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return Target{}, invalidf("target %q has an invalid port", raw)
		}
		s, t.Port = host, n
	}
	s = strings.Trim(strings.TrimSpace(s), "[]")
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return Target{}, invalidf("invalid target %q", raw)
		}
		if !p.IsSingleIP() {
			return Target{}, invalidf("network CIDR %q is not supported; register a single IP or domain", raw)
		}
		s = p.Addr().String()
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Zone() != "" {
			return Target{}, invalidf("IPv6 zone is not supported in %q", raw)
		}
		t.Host, t.IsIP = addr.Unmap().String(), true
		return t, nil
	}
	host, err := ParseDomain(s)
	if err != nil {
		return Target{}, invalidf("target %q is neither a valid IP nor a valid domain", raw)
	}
	t.Host = host
	return t, nil
}

// ParseDomain 规范化域名并拒绝形似 IPv4 的全数字 TLD.
func ParseDomain(raw string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if host == "" || len(host) > 253 {
		return "", invalidf("domain %q must be 1 to 253 characters", raw)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", invalidf("%q is an IP address, not a domain", raw)
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !hostLabelRE.MatchString(label) {
			return "", invalidf("domain %q has an invalid label %q", raw, label)
		}
	}
	if last := labels[len(labels)-1]; strings.Trim(last, "0123456789") == "" {
		return "", invalidf("domain %q looks like a malformed IPv4 address", raw)
	}
	return host, nil
}
