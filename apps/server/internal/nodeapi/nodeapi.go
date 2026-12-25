// Package nodeapi 定义中心与节点（cmd/ocellus-node）共用的线上协议契约。
package nodeapi

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

// Protocol 为节点协议版本，版本不匹配时中心返回 426。
const Protocol = 8

// IsOnion 报告域名是否为 Tor 洋葱服务地址：不能经 DNS 解析，只能经 Tor 代理到达。
func IsOnion(domain string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSuffix(domain, ".")), ".onion")
}

// 节点请求头与隧道路径；鉴权使用 Authorization: Bearer <节点令牌>。
const (
	ProtocolHeader = "Ocellus-Node-Protocol"
	VersionHeader  = "Ocellus-Node-Version"
	InstanceHeader = "Ocellus-Node-Instance"

	// TunnelPath 为节点反向 WebSocket 隧道路径。
	TunnelPath = "/api/v1/nodes/tunnel"
)

// 自动更新协议独立于 Protocol：中心响应（含 426）携带 ReleaseHeader，节点版本不一致时经 ReleasePath 下载并校验 SHA-256 后自重启。
const (
	// DevVersion 表示开发态构建，中心不下发更新且节点不自更新。
	DevVersion          = "dev"
	ReleaseHeader       = "Ocellus-Node-Release"
	ReleaseSHA256Header = "Ocellus-Node-Release-SHA256"
	ReleasePath         = "/api/v1/nodes/release"
)

const (
	// LeaseTTL 为任务租约时长及节点在线判定窗口。
	LeaseTTL          = 60 * time.Second
	HeartbeatInterval = 15 * time.Second
	ClaimWait         = 25 * time.Second
)

const MaxCapacity = 64

const (
	KindIP     = "ip"
	KindDomain = "domain"
)

// Method* 为派生主机写入 hosts.source_method 的派生方法键（控制台按键翻译）。
const (
	MethodDNS   = "dns"
	MethodCNAME = "cname"
	MethodCert  = "cert"
)

// Payload 为测绘任务输入：ip 任务的 port/ports 限定扫描端口，domain 任务用于补充探测端口。
type Payload struct {
	Domain string `json:"domain,omitempty"`
	IP     string `json:"ip,omitempty"`
	Port   int    `json:"port,omitempty"`
	Ports  []int  `json:"ports,omitempty"`
}

type DerivedHost struct {
	Target   string `json:"target"`
	Method   string `json:"method"`
	Relation string `json:"relation,omitempty"`
}

type Hello struct {
	Name              string `json:"name"`
	InstanceID        string `json:"instance_id"`
	Capacity          int    `json:"capacity"`
	RuleRevision      string `json:"rule_revision,omitempty"`
	ProbeRuleRevision string `json:"probe_rule_revision,omitempty"`
}

type ClaimRequest struct {
	Hello
	Free int `json:"free"`
}

// Claim 返回领到的任务及规则版本变化时的全量规则集。
type Claim struct {
	Tasks             []Task           `json:"tasks"`
	Probes            []ProbeTask      `json:"probes,omitempty"`
	RuleRevision      string           `json:"rule_revision,omitempty"`
	Rules             []rule.Rule      `json:"rules,omitempty"`
	ProbeRuleRevision string           `json:"probe_rule_revision,omitempty"`
	ProbeRules        []rule.ProbeRule `json:"probe_rules,omitempty"`
}

// Task 为测绘任务：Hops 非空时须经跳板链拨号；Exclusions 中 action=all 抑制派生主机上报，action=survey 仅跳过扫描。
type Task struct {
	ID         int64            `json:"id"`
	Kind       string           `json:"kind"`
	Payload    Payload          `json:"payload"`
	Attempts   int              `json:"attempts"`
	NetworkID  int64            `json:"network_id"`
	NetworkKey string           `json:"network_key"`
	Hops       []Hop            `json:"hops,omitempty"`
	Exclusions []rule.Exclusion `json:"exclusions,omitempty"`
}

// ProbeResource 是仅在 claim 响应中按需交付节点内存的结构化资源（任务结束后清零，不落盘）。
type ProbeResource struct {
	ID       int64          `json:"id"`
	Kind     string         `json:"kind"`
	Address  string         `json:"address,omitempty"`
	Username string         `json:"username,omitempty"`
	Password string         `json:"password,omitempty"`
	Extra    map[string]any `json:"extra,omitempty"`
}

// Hop 为网桥中继跳（ssh 携带 Candidates 候选集、proxy 携带 ProxyURL），测绘与探针任务共用。
type Hop struct {
	Kind       string          `json:"kind,omitempty"` // "" | "ssh" | "proxy"
	HostID     int64           `json:"host_id,omitempty"`
	Host       string          `json:"host,omitempty"`
	Address    string          `json:"address,omitempty"`
	NetworkID  int64           `json:"network_id,omitempty"`
	NetworkKey string          `json:"network_key,omitempty"`
	Candidates []ProbeResource `json:"candidates,omitempty"`
	ProxyURL   string          `json:"proxy_url,omitempty"`
}

// ProbeBudget 控制单次探针采集上限（零值取 prober 默认值），达上限时停止并上报截断。
type ProbeBudget struct {
	// MaxKeys 为单次检索型采集最多检视的标识符数（0 取默认）。
	MaxKeys int `json:"max_keys,omitempty"`
}

type ProbeTask struct {
	ID         int64         `json:"id"`
	Attempts   int           `json:"attempts"`
	TargetHost string        `json:"target_host,omitempty"`
	NetworkID  int64         `json:"network_id"`
	NetworkKey string        `json:"network_key"`
	Resource   ProbeResource `json:"resource"`
	Hops       []Hop         `json:"hops,omitempty"`
	Budget     ProbeBudget   `json:"budget,omitempty"`
}

type HeartbeatRequest struct {
	Hello
	Tasks  []Progress `json:"tasks"`
	Probes []Progress `json:"probes,omitempty"`
}

type Progress struct {
	ID       int64           `json:"id"`
	Progress json.RawMessage `json:"progress,omitempty"`
}

type Heartbeat struct {
	Lost              []int64          `json:"lost"`
	LostProbes        []int64          `json:"lost_probes,omitempty"`
	RuleRevision      string           `json:"rule_revision,omitempty"`
	Rules             []rule.Rule      `json:"rules,omitempty"`
	ProbeRuleRevision string           `json:"probe_rule_revision,omitempty"`
	ProbeRules        []rule.ProbeRule `json:"probe_rules,omitempty"`
}

type Batch struct {
	Observations []json.RawMessage `json:"observations,omitempty"`
	Hosts        []DerivedHost     `json:"hosts,omitempty"`
	Progress     json.RawMessage   `json:"progress,omitempty"`
}

type Result struct {
	Observations []json.RawMessage `json:"observations,omitempty"`
	Hosts        []DerivedHost     `json:"hosts,omitempty"`
}

// CollectorReport 为单个只读采集器结果（单个失败不中断其余采集器）。
type CollectorReport struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // ok | denied | skipped | failed
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Examined   int    `json:"examined,omitempty"`
	// Truncated 为真表示检索型采集触发预算上限；Budget 标明上限维度（"keys" | "time"）。
	Truncated bool   `json:"truncated,omitempty"`
	Budget    string `json:"budget,omitempty"`
}

type DiscoveredNetwork struct {
	Key     string `json:"key"` // local | lan | vpc:<provider>:<account>:<region>:<vpc_id>
	Name    string `json:"name,omitempty"`
	CIDR    string `json:"cidr,omitempty"`
	LocalIP string `json:"local_ip,omitempty"`
}

// DiscoveredEndpoint 为探针直接观测到的服务端点（直接入观测，不触发全端口扫描）。
type DiscoveredEndpoint struct {
	NetworkKey string `json:"network_key,omitempty"`
	IP         string `json:"ip,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	Port       int    `json:"port"`
	Transport  string `json:"transport,omitempty"`
	Security   string `json:"security,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	RawBanner  string `json:"raw_banner,omitempty"`
	OS         string `json:"os,omitempty"`
}

type DiscoveredHost struct {
	NetworkKey string `json:"network_key,omitempty"`
	Target     string `json:"target"`
	Method     string `json:"method"`
	Relation   string `json:"relation,omitempty"`
	BridgeVPC  string `json:"bridge_vpc,omitempty"`
	BridgeIP   string `json:"bridge_ip,omitempty"`
}

type BucketExposure struct {
	Bucket        string   `json:"bucket"`
	Region        string   `json:"region,omitempty"`
	Endpoint      string   `json:"endpoint,omitempty"`
	CustomDomains []string `json:"custom_domains,omitempty"`
	Exposure      string   `json:"exposure"` // public-write | public-read-list | private-readable-by-key | access-denied
	AnonVerified  bool     `json:"anon_verified,omitempty"`
	PublicBlock   string   `json:"public_block,omitempty"`
	SampledKeys   int      `json:"sampled_keys,omitempty"`
	// KeysTotal 为桶对象总数估计值，供对照 SampledKeys 判断抽样覆盖度。
	KeysTotal     int                    `json:"keys_total,omitempty"`
	SensitiveHits []rule.BucketObjectHit `json:"sensitive_hits,omitempty"`
}

// ProbeResult 是节点完成一次资源探针时的结构化只读回报（不含配置文件原文与业务表行数据）。
type ProbeResult struct {
	Valid        bool                     `json:"valid"`
	InvalidError string                   `json:"invalid_error,omitempty"`
	Identity     map[string]any           `json:"identity,omitempty"`
	Summary      string                   `json:"summary,omitempty"`
	Collectors   []CollectorReport        `json:"collectors,omitempty"`
	Networks     []DiscoveredNetwork      `json:"networks,omitempty"`
	Observations []DiscoveredEndpoint     `json:"observations,omitempty"`
	Hosts        []DiscoveredHost         `json:"hosts,omitempty"`
	Resources    []rule.ExtractedResource `json:"resources,omitempty"`
	DBTables     []rule.DBTableHit        `json:"db_tables,omitempty"`
	Buckets      []BucketExposure         `json:"buckets,omitempty"`
}

type Failure struct {
	Reason string `json:"reason"`
}
