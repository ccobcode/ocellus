// Package bridge manages composable network bridges, dynamic route planning, the ocellus-node
// reverse tunnel hub, pooled multi-hop dialers, the external HTTP/SOCKS5 gateway, and container relays.
package bridge

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
)

const (
	StatusActive   = "active"
	StatusDisabled = "disabled"

	HopNode     = "node"
	HopResource = "resource"
	HopProxy    = "proxy"

	MaxHops = 8
)

var nameSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

type InvalidError struct {
	Msg, Key string
	Args     map[string]any
}

func (e InvalidError) Error() string                      { return e.Msg }
func (InvalidError) HTTPStatus() int                      { return http.StatusBadRequest }
func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

func hopsInvalidf(format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return InvalidError{Msg: msg, Key: "bridge.hopsInvalid", Args: map[string]any{"reason": msg}}
}

func nameInvalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...), Key: "bridge.nameInvalid"}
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

type UnavailableError struct{ Msg string }

func (e UnavailableError) Error() string { return e.Msg }
func (UnavailableError) HTTPStatus() int { return http.StatusServiceUnavailable }

// Hop is one concrete hop in a bridge chain. Hop 0 may be node, resource (SSH), or proxy;
// subsequent hops may only be resource (SSH) or proxy.
type Hop struct {
	Kind       string `json:"kind"`
	NodeID     int64  `json:"node_id,omitempty"`
	ResourceID int64  `json:"resource_id,omitempty"`
	Address    string `json:"address,omitempty"`
	ProxyURL   string `json:"proxy_url,omitempty"`
	Label      string `json:"label,omitempty"`
}

// Bridge is a named multi-hop path scoped to an organization (or 0 for global).
// Reach is derived dynamically from the final hop.
type Bridge struct {
	ID             int64  `json:"id"`
	OrganizationID int64  `json:"organization_id"`
	Name           string `json:"name"`
	Hops           []Hop  `json:"hops"`
	IsDefault      bool   `json:"is_default"`
	Strict         bool   `json:"strict"`
	Expose         bool   `json:"expose"`
	Generation     int64  `json:"generation"`
	Status         string `json:"status"`
	Remark         string `json:"remark,omitempty"`
	GatewayUser    string `json:"gateway_user,omitempty"`
	// Reach holds the scope-usable network planes derived from the chain's final hop.
	Reach []int64 `json:"reach"`
	// Ready reports whether the bridge is active and every hop passes chainProblem (including node lease liveness).
	Ready     bool      `json:"ready"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// authToken is omitted from default JSON responses; exposed only via GetToken / RotateToken.
	authToken string
}

type TokenView struct {
	BridgeID    int64  `json:"bridge_id"`
	Name        string `json:"name"`
	Expose      bool   `json:"expose"`
	GatewayAddr string `json:"gateway_addr,omitempty"`
	GatewayUser string `json:"gateway_user"`
	AuthToken   string `json:"auth_token"`
	SOCKS5URL   string `json:"socks5_url,omitempty"`
	HTTPURL     string `json:"http_url,omitempty"`
}

type CreateInput struct {
	OrganizationID int64  `json:"organization_id"`
	Name           string `json:"name"`
	Hops           []Hop  `json:"hops"`
	IsDefault      bool   `json:"is_default"`
	Strict         bool   `json:"strict"`
	Expose         bool   `json:"expose"`
	Status         string `json:"status,omitempty"`
	Remark         string `json:"remark,omitempty"`
}

type UpdateInput struct {
	Name      *string `json:"name,omitempty"`
	Hops      *[]Hop  `json:"hops,omitempty"`
	IsDefault *bool   `json:"is_default,omitempty"`
	Strict    *bool   `json:"strict,omitempty"`
	Expose    *bool   `json:"expose,omitempty"`
	Status    *string `json:"status,omitempty"`
	Remark    *string `json:"remark,omitempty"`
}

// EffectiveView reports the effective default bridge for global (0) or an organization (>0).
type EffectiveView struct {
	OrganizationID int64   `json:"organization_id"`
	Inherited      bool    `json:"inherited"`
	Effective      *Bridge `json:"effective,omitempty"`
	Global         *Bridge `json:"global,omitempty"`
	Custom         *Bridge `json:"custom,omitempty"`
}

type Filter struct {
	OrganizationID int64
	GlobalOnly     bool
	IncludeGlobal  bool
	Status         string
	Expose         *bool
	Query          string
	Limit          int
	Offset         int
	Sort           string
}

type TestResult struct {
	OK        bool   `json:"ok"`
	BridgeID  int64  `json:"bridge_id"`
	Target    string `json:"target,omitempty"`
	ExitKind  string `json:"exit_kind"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type Health struct {
	ListenAddr     string `json:"listen_addr"`
	Listening      bool   `json:"listening"`
	ConnectedNodes int    `json:"connected_nodes"`
	ActiveBridges  int64  `json:"active_bridges"`
	ExposedBridges int64  `json:"exposed_bridges"`
}

// Policy describes the container egress policy derived from the effective default bridge.
type Policy struct {
	HasDefault bool
	Strict     bool
}

func (b Bridge) ExternalUser() string {
	return fmt.Sprintf("%d.%s", b.OrganizationID, b.Name)
}

func (b Bridge) ExitKind() string {
	if len(b.Hops) == 0 {
		return ""
	}
	return b.Hops[len(b.Hops)-1].Kind
}

func NormalizeName(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", nameInvalidf("bridge name is required")
	}
	if !nameSlugRe.MatchString(s) {
		return "", nameInvalidf("bridge name %q must start with a-z/0-9 and contain only lowercase letters, digits, '-' or '_' (max 63 chars)", raw)
	}
	return s, nil
}

// SanitizeSlug converts raw into a valid lowercase slug capped at 54 chars to leave room for uniqueness suffixes.
func SanitizeSlug(raw, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	s := strings.Trim(b.String(), "-_")
	if s == "" || !((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')) {
		s = fallback
	}
	if len(s) > 54 {
		s = strings.TrimRight(s[:54], "-_")
	}
	if s == "" {
		return "bridge"
	}
	return s
}

func NormalizeStatus(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return StatusActive, nil
	}
	if s != StatusActive && s != StatusDisabled {
		return "", invalidf("unsupported bridge status %q (expected active or disabled)", raw)
	}
	return s, nil
}

// ValidateHops normalizes and validates 1..MaxHops hops; HopNode is permitted only at index 0.
func ValidateHops(hops []Hop) ([]Hop, error) {
	if len(hops) == 0 {
		return nil, hopsInvalidf("at least one bridge hop is required")
	}
	if len(hops) > MaxHops {
		return nil, hopsInvalidf("bridge supports at most %d hops", MaxHops)
	}
	out := make([]Hop, len(hops))
	seenResource := map[int64]bool{}

	for i, raw := range hops {
		h := Hop{
			Kind:       strings.ToLower(strings.TrimSpace(raw.Kind)),
			NodeID:     raw.NodeID,
			ResourceID: raw.ResourceID,
			Address:    strings.TrimSpace(raw.Address),
			ProxyURL:   strings.TrimSpace(raw.ProxyURL),
			Label:      strings.TrimSpace(raw.Label),
		}
		switch h.Kind {
		case HopNode:
			if i != 0 {
				return nil, hopsInvalidf("hop %d: node anchor may only appear as the first hop", i)
			}
			if h.NodeID <= 0 {
				return nil, hopsInvalidf("hop %d: node_id is required for a node hop", i)
			}
			h.ResourceID = 0
			h.Address = ""
			h.ProxyURL = ""

		case HopResource:
			if h.ResourceID <= 0 {
				return nil, hopsInvalidf("hop %d: resource_id is required for a resource hop", i)
			}
			if seenResource[h.ResourceID] {
				return nil, hopsInvalidf("hop %d: duplicate resource_id %d in bridge chain", i, h.ResourceID)
			}
			if h.Address != "" {
				if _, _, err := net.SplitHostPort(h.Address); err != nil {
					h.Address = net.JoinHostPort(strings.Trim(h.Address, "[]"), "22")
				}
			}
			seenResource[h.ResourceID] = true
			h.NodeID = 0
			h.ProxyURL = ""

		case HopProxy:
			u, err := dialer.ValidateProxyURL(h.ProxyURL)
			if err != nil {
				return nil, hopsInvalidf("hop %d: %v", i, err)
			}
			h.ProxyURL = u.String()
			h.NodeID = 0
			h.ResourceID = 0
			h.Address = ""

		default:
			return nil, hopsInvalidf("hop %d: unsupported kind %q (expected node, resource, or proxy)", i, raw.Kind)
		}
		out[i] = h
	}
	return out, nil
}

func RedactHops(hops []Hop) []Hop {
	out := cloneHops(hops)
	for i := range out {
		if out[i].Kind == HopProxy && out[i].ProxyURL != "" {
			out[i].ProxyURL = dialer.RedactProxyURL(out[i].ProxyURL)
		}
	}
	return out
}

func cloneHops(hops []Hop) []Hop {
	if len(hops) == 0 {
		return []Hop{}
	}
	out := make([]Hop, len(hops))
	copy(out, hops)
	return out
}

type NetworkInfo struct {
	ID             int64
	Key            string
	Kind           string
	Name           string
	CIDR           string
	OrganizationID *int64
	OwnerHostID    int64
}

type HostInfo struct {
	ID         int64
	NetworkID  int64
	NetworkKey string
	Key        string
	IP         string
	Domain     string
}

// SSHResourceInfo 携带拨号 SSH 跳所需的明文凭据; HostKey 为锚定主机地址, 资源未填 Address 时回退使用.
type SSHResourceInfo struct {
	ID             int64
	OrganizationID int64
	HostID         int64
	HostKey        string
	Kind           string
	Address        string
	Username       string
	Password       string
	Extra          map[string]any
	Status         string
	Label          string
}

type Resolver interface {
	OrganizationExists(ctx context.Context, id int64) (bool, error)
	GetSSHResource(ctx context.Context, id int64) (SSHResourceInfo, error)
}

func (b Bridge) what() string { return fmt.Sprintf("bridge %q", b.Name) }
