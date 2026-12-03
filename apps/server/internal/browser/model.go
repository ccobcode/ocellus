// Package browser 管理组织浏览器会话的元数据与隔离冷态 (browser_sessions, browser_session_states),
// 组织浏览器容器池及其经 docker exec 通信的受控客户端.
package browser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalid       = errors.New("invalid browser session input")
	ErrNotFound      = errors.New("browser session not found")
	ErrConflict      = errors.New("browser session conflict")
	ErrTakeover      = errors.New("browser session is under operator takeover")
	ErrTargetBlocked = errors.New("browser target is blocked")
	ErrTokenRejected = errors.New("browser container rejected the host token")
	ErrBusy          = errors.New("browser service is at capacity")
	ErrUnavailable   = errors.New("browser service is unavailable")
)

const (
	StatusActive     = "active"
	StatusHibernated = "hibernated"
	StatusClosed     = "closed"

	ControllerSession  = "session"
	ControllerOperator = "operator"

	DefaultTTLSec = 300
	MinTTLSec     = 30
	MaxTTLSec     = 1800

	LeaseTTL = 60 * time.Second
)

var Statuses = []string{
	StatusActive,
	StatusHibernated,
	StatusClosed,
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrConflict}, args...)...)
}

func closedErr(id int64) error {
	return conflictf("session %d is closed; open a new session", id)
}

type ViewportSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ContextOptions 对应 Playwright newContext 选项; 反序列化拒绝未知字段.
type ContextOptions struct {
	Viewport   *ViewportSize `json:"viewport,omitempty" jsonschema:"Viewport size {width, height} in CSS pixels (320-3840 x 240-2160, default 1280x800)"`
	UserAgent  string        `json:"user_agent,omitempty" jsonschema:"User-Agent header and navigator.userAgent of the session"`
	Locale     string        `json:"locale,omitempty" jsonschema:"Locale (e.g. en-US, zh-CN)"`
	TimezoneID string        `json:"timezone_id,omitempty" jsonschema:"IANA time zone (e.g. Asia/Shanghai, UTC)"`
}

func (c *ContextOptions) UnmarshalJSON(b []byte) error {
	type plain ContextOptions
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p plain
	if err := dec.Decode(&p); err != nil {
		return invalidf("context_options: %v (allowed: viewport {width, height}, user_agent, locale, timezone_id)", err)
	}
	*c = ContextOptions(p)
	return nil
}

func (c ContextOptions) IsEmpty() bool {
	return c.Viewport == nil && c.UserAgent == "" && c.Locale == "" && c.TimezoneID == ""
}

func (c ContextOptions) Normalize() (ContextOptions, error) {
	out := c
	out.UserAgent = strings.TrimSpace(out.UserAgent)
	out.Locale = strings.TrimSpace(out.Locale)
	out.TimezoneID = strings.TrimSpace(out.TimezoneID)
	if out.Viewport != nil {
		if out.Viewport.Width < 320 || out.Viewport.Width > 3840 || out.Viewport.Height < 240 || out.Viewport.Height > 2160 {
			return ContextOptions{}, invalidf("viewport must be within 320-3840 x 240-2160")
		}
	}
	return out, nil
}

// Session 表示不含 Cookie 明文的受管浏览器会话元数据.
// BridgeID 为 0 时使用组织默认网桥; 非零时严格绑定该网桥 (删除或停用后连接失败).
type Session struct {
	ID             int64          `json:"id"`
	Key            string         `json:"key,omitempty"`
	OrganizationID int64          `json:"organization_id"`
	Name           string         `json:"name,omitempty"`
	Origin         string         `json:"origin"`
	BridgeID       int64          `json:"bridge_id,omitempty"`
	ContextOptions ContextOptions `json:"context_options,omitempty"`
	CookieNames    []string       `json:"cookie_names"`
	CurrentURL     string         `json:"current_url,omitempty"`
	ActiveTabID    string         `json:"active_tab_id,omitempty"`
	TTLSec         int            `json:"ttl_sec"`
	LastActiveAt   time.Time      `json:"last_active_at"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
	Status         string         `json:"status"`
	// Controller 为 session 或 operator; 仅存在有效接管租约时填充 LeaseHolder 与 LeaseExpiresAt.
	Controller     string     `json:"controller"`
	LeaseHolder    string     `json:"lease_holder,omitempty"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at,omitempty"`
	Remark         string     `json:"remark,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (s Session) SessionID() string { return strconv.FormatInt(s.ID, 10) }

func (s Session) leasedTo(operator string) bool {
	return s.Controller == ControllerOperator && s.LeaseHolder == operator
}

func takeoverErr(s Session) error {
	return fmt.Errorf("%w: session %d is controlled by %s until %s; wait for the operator to release it",
		ErrTakeover, s.ID, s.LeaseHolder, s.LeaseExpiresAt.Format(time.RFC3339))
}

type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite,omitempty"`
}

type StorageState struct {
	Cookies []Cookie          `json:"cookies"`
	Origins []json.RawMessage `json:"origins,omitempty"`
}

type TabMeta struct {
	TabID  string `json:"tab_id"`
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

type HealthStatus struct {
	Available      bool   `json:"available"`
	Error          string `json:"error,omitempty"`
	Containers     int    `json:"containers"`
	MaxContainers  int    `json:"max_containers"`
	ActiveSessions int    `json:"active_sessions"`
}

type Filter struct {
	OrganizationID int64
	Origin         string
	Status         string
	Query          string
	Limit          int
	Offset         int
}

type OpenInput struct {
	OrganizationID int64
	Origin         string
	Name           string
	Bridge         string
	RestoreFromID  int64
	ContextOptions ContextOptions
	TTLSec         int
	Remark         string
}

type EvalFile struct {
	Name       string `json:"name"`
	MIMEType   string `json:"mime_type,omitempty"`
	DataBase64 string `json:"data_base64"`
}

type EvalInput struct {
	Code       string              `json:"code"`
	TabID      string              `json:"tab_id,omitempty"`
	Files      map[string]EvalFile `json:"files,omitempty"`
	TimeoutMS  int                 `json:"timeout_ms,omitempty"`
	ExpectSave bool                `json:"expect_save,omitempty"`
}

type EvalResult struct {
	TabID                 string          `json:"tab_id"`
	FinalURL              string          `json:"final_url"`
	Title                 string          `json:"title"`
	Value                 json.RawMessage `json:"value"`
	Truncated             bool            `json:"truncated,omitempty"`
	Logs                  []string        `json:"logs,omitempty"`
	Tabs                  []TabMeta       `json:"tabs,omitempty"`
	CookieNames           []string        `json:"cookie_names"`
	ElapsedMS             int64           `json:"elapsed_ms"`
	StateDirty            bool            `json:"state_dirty,omitempty"`
	UpdatedContextOptions *ContextOptions `json:"updated_context_options,omitempty"`
	SavedBase64           string          `json:"saved_base64,omitempty"`
	SavedBytes            int             `json:"saved_bytes,omitempty"`
}

type ExportData struct {
	CookieCount int
	CookieJar   string
}

type ScreenFrame struct {
	TabID       string    `json:"tab_id"`
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	MIMEType    string    `json:"mime_type"`
	DataBase64  string    `json:"data_base64"`
	Tabs        []TabMeta `json:"tabs"`
	CookieNames []string  `json:"cookie_names"`
	StateDirty  bool      `json:"state_dirty,omitempty"`
}

const (
	StreamEndInactive = "session_inactive"
	StreamEndLease    = "lease_ended"
	StreamEndClosed   = "stream_closed"
)

type ScreenEvent struct {
	Frame json.RawMessage
	End   string
}

type TakeoverInput struct {
	Kind        string  `json:"kind"`
	TabID       string  `json:"tab_id,omitempty"`
	TargetTabID string  `json:"target_tab_id,omitempty"`
	X           float64 `json:"x,omitempty"`
	Y           float64 `json:"y,omitempty"`
	DX          float64 `json:"dx,omitempty"`
	DY          float64 `json:"dy,omitempty"`
	Button      string  `json:"button,omitempty"`
	Double      bool    `json:"double,omitempty"`
	Text        string  `json:"text,omitempty"`
	Key         string  `json:"key,omitempty"`
	URL         string  `json:"url,omitempty"`
	Quality     int     `json:"quality,omitempty"`
}

func NormalizeOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", invalidf("origin is required")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", invalidf("invalid origin %q", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", invalidf("origin scheme must be http or https")
	}
	if u.Host == "" {
		return "", invalidf("origin host is required")
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func NormalizeTTL(ttl int) (int, error) {
	if ttl == 0 {
		return DefaultTTLSec, nil
	}
	if ttl < MinTTLSec || ttl > MaxTTLSec {
		return 0, invalidf("ttl_sec must be between %d and %d", MinTTLSec, MaxTTLSec)
	}
	return ttl, nil
}

func ValidStatus(s string) bool {
	return slices.Contains(Statuses, s)
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// BuildExportData 将 StorageState 格式化为 Netscape cookie jar 文本.
func BuildExportData(origin string, state StorageState) ExportData {
	originURL, _ := url.Parse(origin)
	originHost := ""
	if originURL != nil {
		originHost = strings.ToLower(originURL.Hostname())
	}

	jarLines := make([]string, 0, len(state.Cookies)+1)
	jarLines = append(jarLines, "# Netscape HTTP Cookie File")

	for _, c := range state.Cookies {
		if c.Name == "" {
			continue
		}
		domain := strings.TrimSpace(c.Domain)
		if domain == "" {
			domain = originHost
		}
		pathVal := c.Path
		if pathVal == "" {
			pathVal = "/"
		}
		includeSub := "FALSE"
		if strings.HasPrefix(domain, ".") {
			includeSub = "TRUE"
		}
		secure := "FALSE"
		if c.Secure {
			secure = "TRUE"
		}
		exp := int64(0)
		if c.Expires > 0 {
			exp = int64(c.Expires)
		}
		jarLines = append(jarLines, fmt.Sprintf("%s\t%s\t%s\t%s\t%d\t%s\t%s",
			domain, includeSub, pathVal, secure, exp, c.Name, c.Value))
	}

	return ExportData{
		CookieCount: len(jarLines) - 1,
		CookieJar:   strings.Join(jarLines, "\n") + "\n",
	}
}
