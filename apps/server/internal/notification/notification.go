// Package notification 管理全局通知渠道，并把漏洞、目标与工作停止的消息经渠道发往外部服务。
package notification

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
)

// KindTelegram 为渠道的通知服务；接入新服务时实现 sender 并登记到 NewService 的 senders。
const KindTelegram = "telegram"

// 渠道可订阅的事件。
const (
	EventFindingFound   = "finding_found"   // 发现漏洞
	EventFindingChanged = "finding_changed" // 漏洞被确认、修复或重新打开
	EventGoalMet        = "goal_met"        // 目标达成
	EventWorkStopped    = "work_stopped"    // 组织的工作停止
)

var Events = []string{EventFindingFound, EventFindingChanged, EventGoalMet, EventWorkStopped}

// Severities 为渠道接收范围的取值，由低到高；low 即所有等级。
var Severities = []string{"low", "medium", "high", "critical"}

const maxName = 64

// Channel 为一个通知渠道；服务凭据只写不读，不在此列。
type Channel struct {
	ID       int64             `json:"id"`
	Name     string            `json:"name"`
	Kind     string            `json:"kind"`
	Settings map[string]string `json:"settings"`
	// Locale 为消息语言（en 或 zh-CN）。
	Locale  string   `json:"locale"`
	Enabled bool     `json:"enabled"`
	Events  []string `json:"events"`
	// MinSeverity 为漏洞通知的最低等级。
	MinSeverity string     `json:"min_severity"`
	LastSentAt  *time.Time `json:"last_sent_at"`
	// LastError 为最近一次发送的失败原因，发送成功或保存渠道后清空。
	LastError string    `json:"last_error"`
	CreatedAt time.Time `json:"created_at"`
}

// Input 为新建、更新与测试渠道的表单；已有渠道的 Secret 留空表示沿用已存凭据。
type Input struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Settings    map[string]string `json:"settings"`
	Secret      string            `json:"secret"`
	Locale      string            `json:"locale"`
	Enabled     bool              `json:"enabled"`
	Events      []string          `json:"events"`
	MinSeverity string            `json:"min_severity"`
}

// Error 为带状态码与词表键的领域错误。
type Error struct {
	Status int
	Key    string
	Msg    string
	Args   map[string]any
}

func (e Error) Error() string                      { return e.Msg }
func (e Error) HTTPStatus() int                    { return e.Status }
func (e Error) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func invalid(e Error) Error {
	e.Status = http.StatusBadRequest
	return e
}

var errNotFound = Error{Status: http.StatusNotFound, Key: "notification.notFound", Msg: "notification channel not found"}

const channelCols = `id, name, kind, settings, locale, enabled, events, min_severity, last_sent_at, last_error, created_at`

func scanChannel(scan func(...any) error) (Channel, error) {
	var c Channel
	var settings []byte
	if err := scan(&c.ID, &c.Name, &c.Kind, &settings, &c.Locale, &c.Enabled, pgtype.NewMap().SQLScanner(&c.Events),
		&c.MinSeverity, &c.LastSentAt, &c.LastError, &c.CreatedAt); err != nil {
		return Channel{}, err
	}
	return c, json.Unmarshal(settings, &c.Settings)
}

// normalize 校验并规整与通知服务无关的字段；接收配置与凭据由对应 sender 校验。
func (in Input) normalize() (Input, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxName {
		return in, invalid(Error{Key: "notification.nameInvalid", Msg: "the channel name must be 1 to 64 characters"})
	}
	if in.Locale != localeZh && in.Locale != localeEn {
		return in, invalid(Error{Key: "notification.localeInvalid", Msg: "the message language must be en or zh-CN"})
	}
	if !slices.Contains(Severities, in.MinSeverity) {
		return in, invalid(Error{Key: "notification.severityInvalid", Msg: "unsupported severity"})
	}
	events := []string{}
	for _, e := range Events {
		if slices.Contains(in.Events, e) {
			events = append(events, e)
		}
	}
	for _, e := range in.Events {
		if !slices.Contains(Events, e) {
			return in, invalid(Error{Key: "notification.eventInvalid", Msg: "unsupported event"})
		}
	}
	in.Events = events
	in.Secret = strings.TrimSpace(in.Secret)
	settings := map[string]string{}
	for k, v := range in.Settings {
		if v = strings.TrimSpace(v); v != "" {
			settings[k] = v
		}
	}
	in.Settings = settings
	return in, nil
}

// changedFields 返回更新实际改动的字段名（凭据只记字段名 secret）。
func changedFields(cur Channel, in Input) []string {
	var out []string
	for _, f := range []struct {
		name    string
		changed bool
	}{
		{"name", cur.Name != in.Name}, {"kind", cur.Kind != in.Kind}, {"settings", !maps.Equal(cur.Settings, in.Settings)},
		{"secret", in.Secret != ""}, {"locale", cur.Locale != in.Locale}, {"enabled", cur.Enabled != in.Enabled},
		{"events", !slices.Equal(cur.Events, in.Events)}, {"min_severity", cur.MinSeverity != in.MinSeverity},
	} {
		if f.changed {
			out = append(out, f.name)
		}
	}
	return out
}
