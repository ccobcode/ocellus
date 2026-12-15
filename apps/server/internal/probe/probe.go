// Package probe 管理资源驱动的探针作业 (probes), 探针规则库 (probe_rules) 及探针策略配置 (probe_settings).
package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"

	MaxAttempts = 3
)

type InvalidError struct{ Msg, Key string }

func (e InvalidError) Error() string                      { return e.Msg }
func (InvalidError) HTTPStatus() int                      { return http.StatusBadRequest }
func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

type NotFoundError struct{ Msg string }

func (e NotFoundError) Error() string { return e.Msg }
func (NotFoundError) HTTPStatus() int { return http.StatusNotFound }

func notFoundf(format string, args ...any) error {
	return NotFoundError{Msg: fmt.Sprintf(format, args...)}
}

type ConflictError struct{ Msg, Key string }

func (e ConflictError) Error() string                      { return e.Msg }
func (ConflictError) HTTPStatus() int                      { return http.StatusConflict }
func (e ConflictError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func conflictf(format string, args ...any) error {
	return ConflictError{Msg: fmt.Sprintf(format, args...)}
}

type LeaseLostError struct{ ProbeID int64 }

func (e LeaseLostError) Error() string {
	return fmt.Sprintf("probe %d is not leased to this node", e.ProbeID)
}
func (LeaseLostError) HTTPStatus() int { return http.StatusConflict }

const publicNetID int64 = 1

// RoutePlan 封装网桥领域为单条资源计算的选路计划.
// Route 已脱敏并落库比对; Raw 保留原始代理口令, 仅在进程内领取装配时传回 Routes.Assemble.
type RoutePlan struct {
	Reachable  bool   `json:"reachable"`
	Mode       string `json:"mode"`
	BridgeID   *int64 `json:"bridge_id,omitempty"`
	BridgeName string `json:"bridge_name,omitempty"`
	// BridgeGeneration 记录选路时的网桥代次, 领取时用于校验路线是否过期.
	BridgeGeneration int64           `json:"bridge_generation,omitempty"`
	TargetHostID     int64           `json:"target_host_id,omitempty"`
	TargetHost       string          `json:"target_host,omitempty"`
	TargetAddress    string          `json:"target_address,omitempty"`
	TargetNetworkID  int64           `json:"target_network_id"`
	TargetNetwork    string          `json:"target_network"`
	EntryNodeID      *int64          `json:"entry_node_id,omitempty"`
	EntryNodeName    string          `json:"entry_node_name,omitempty"`
	EntryNetworkID   int64           `json:"entry_network_id"`
	EntryNetwork     string          `json:"entry_network"`
	Route            json.RawMessage `json:"route"`
	Summary          string          `json:"summary"`
	Reason           string          `json:"reason,omitempty"`

	Raw json.RawMessage `json:"-"`
	// Lifted 为 true 表示入口节点为抬升分配的公网节点, 领取时原节点仍在线则保持不变.
	Lifted bool `json:"-"`
}

// Probe 表示 probes 表中的一条探针作业 (不含口令或私钥明文).
type Probe struct {
	ID                int64  `json:"id"`
	Key               string `json:"key,omitempty"`
	OrganizationID    int64  `json:"organization_id"`
	ResourceID        int64  `json:"resource_id"`
	ResourceKind      string `json:"resource_kind"`
	CreatedByKind     string `json:"created_by_kind"`
	CreatedByID       string `json:"created_by_id,omitempty"`
	CreatedByTeamID   int64  `json:"created_by_team_id,omitempty"`
	CreatedByLabel    string `json:"created_by_label,omitempty"`
	BridgeID          *int64 `json:"bridge_id,omitempty"`
	BridgeGeneration  *int64 `json:"bridge_generation,omitempty"`
	RequestedBridgeID *int64 `json:"requested_bridge_id,omitempty"`
	CauseJournalID    *int64 `json:"cause_journal_id,omitempty"`
	// TargetHostID 与 TargetNetworkID 限定回填时未绑定资源的锚定平面.
	TargetHostID    *int64     `json:"target_host_id,omitempty"`
	TargetNetworkID *int64     `json:"target_network_id,omitempty"`
	ClaimedAt       *time.Time `json:"claimed_at,omitempty"`
	// resourceFingerprint 记录领取时的资源指纹, 结算时用于检测资源是否被并发修改.
	resourceFingerprint string
	Route               json.RawMessage `json:"route"`
	TargetNodeID        *int64          `json:"target_node_id,omitempty"`
	NodeID              *int64          `json:"node_id,omitempty"`
	LeaseExpiresAt      *time.Time      `json:"lease_expires_at,omitempty"`
	Attempts            int             `json:"attempts"`
	Progress            json.RawMessage `json:"progress"`
	Result              json.RawMessage `json:"result"`
	Error               string          `json:"error,omitempty"`
	StartedAt           *time.Time      `json:"started_at,omitempty"`
	FinishedAt          *time.Time      `json:"finished_at,omitempty"`
	Status              string          `json:"status"`
	Remark              string          `json:"remark,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

type Filter struct {
	OrganizationID int64
	ResourceID     int64
	ResourceKind   string
	Status         string
	Query          string
	Limit          int
	Offset         int
	Sort           string
}

type Rule struct {
	ID          int64           `json:"id"`
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Category    string          `json:"category"`
	Pattern     string          `json:"pattern,omitempty"`
	Spec        json.RawMessage `json:"spec"`
	Description string          `json:"description,omitempty"`
	Enabled     bool            `json:"enabled"`
	Status      string          `json:"status"`
	Remark      string          `json:"remark,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type RuleFilter struct {
	Query    string
	Kind     string
	Category string
	Enabled  *bool
	Limit    int
	Offset   int
	Sort     string
}

type HostNode struct {
	ID         int64
	NetworkID  int64
	NetworkKey string
	Key        string
	IP         string
	Domain     string
}

type NetworkNode struct {
	ID             int64
	Key            string
	Kind           string
	Name           string
	CIDR           string
	OrganizationID *int64
	OwnerHostID    *int64
}

type HostNetworkEdge struct {
	HostID     int64
	NetworkID  int64
	NetworkKey string
	LocalIP    string
}

type OnlineNode struct {
	ID         int64
	Name       string
	NetworkID  int64
	Online     bool
	Active     bool
	LastSeenAt time.Time
}

type ResourceMeta struct {
	ID               int64
	OrganizationID   int64
	HostID           *int64
	NetworkID        *int64
	SourceHostID     *int64
	SourceResourceID *int64
	Kind             string
	Title            string
	Summary          string
	Address          string
	Username         string
	Extra            map[string]any
	Status           string
	Label            string
}

type ResourceSecret struct {
	ResourceMeta
	Password string
}

// Topology 提供探针所需的跨领域只读视图 (不含选路, 选路经 Routes).
type Topology interface {
	GetResource(ctx context.Context, id int64) (ResourceMeta, error)
	GetResourceSecret(ctx context.Context, id int64) (ResourceSecret, error)
	GetHost(ctx context.Context, id int64) (HostNode, error)
	FindHostInNetwork(ctx context.Context, networkID int64, addr string) (*HostNode, error)
	NetworkByKey(ctx context.Context, key string) (*NetworkNode, error)
	HostNetworks(ctx context.Context, organizationID, hostID int64) ([]HostNetworkEdge, error)
	ListNodes(ctx context.Context) ([]OnlineNode, error)
	IsMember(ctx context.Context, organizationID, hostID int64) (bool, error)
	MatchExclusion(ctx context.Context, organizationID int64, action, target string) (*rule.Exclusion, error)
}
