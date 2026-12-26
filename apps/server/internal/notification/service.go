package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// Sealer 加解密落库的服务凭据。
type Sealer interface {
	Seal(plain string) (string, error)
	Open(sealed string) (string, error)
}

// Facts 广播渠道投递状态的变化（不经流水的写入）。
type Facts interface {
	NotificationChannelsChanged()
}

type Service struct {
	db      *sql.DB
	journal *journal.Writer
	sealer  Sealer
	facts   Facts
	senders map[string]sender
	wake    chan struct{}
	backoff func(attempts int) time.Duration
}

// NewService 构造通知服务；facts 可为 nil。
func NewService(db *sql.DB, w *journal.Writer, sealer Sealer, facts Facts) *Service {
	return &Service{db: db, journal: w, sealer: sealer, facts: facts, wake: make(chan struct{}, 1), backoff: backoff,
		senders: map[string]sender{KindTelegram: newTelegram()}}
}

func (s *Service) List(ctx context.Context, limit, offset int) (httpx.Page[Channel], error) {
	return pgdb.List(ctx, s.db, channelCols, "notification_channels", pgdb.Filter{}, "id DESC", limit, offset, scanChannel)
}

// checked 规整表单并交对应 sender 校验，secret 为本次生效的凭据明文。
func (s *Service) checked(in Input, secret string) (Input, error) {
	snd := s.senders[in.Kind]
	if snd == nil {
		return in, invalid(Error{Key: "notification.kindInvalid", Msg: "unsupported notification service"})
	}
	settings, err := snd.check(in.Settings, secret)
	in.Settings = settings
	return in, err
}

func channelEntry(id int64, op journal.Op, by journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{Kind: journal.KindNotificationChannel, EntityID: journal.ID(id), Op: op, Actor: by, Detail: detail}
}

func (s *Service) Create(ctx context.Context, by journal.Actor, in Input) (Channel, error) {
	in, err := in.normalize()
	if err != nil {
		return Channel{}, err
	}
	if in, err = s.checked(in, in.Secret); err != nil {
		return Channel{}, err
	}
	sealed, err := s.sealer.Seal(in.Secret)
	if err != nil {
		return Channel{}, err
	}
	settings, err := json.Marshal(in.Settings)
	if err != nil {
		return Channel{}, err
	}
	var out Channel
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		out, err = scanChannel(tx.QueryRowContext(ctx, `
			INSERT INTO notification_channels (name, kind, settings, secret, locale, enabled, events, min_severity)
			VALUES ($1, $2, $3::jsonb, $4, $5, $6, $7, $8)
			RETURNING `+channelCols,
			in.Name, in.Kind, string(settings), sealed, in.Locale, in.Enabled, in.Events, in.MinSeverity).Scan)
		if err != nil {
			return err
		}
		tx.Record(channelEntry(out.ID, journal.OpCreated, by, map[string]any{"name": out.Name, "kind": out.Kind, "enabled": out.Enabled}))
		return nil
	})
	return out, err
}

// lockChannel 锁定渠道行并返回它与凭据密文。
func lockChannel(ctx context.Context, tx *journal.Tx, id int64) (Channel, string, error) {
	var sealed string
	row := tx.QueryRowContext(ctx, `SELECT `+channelCols+`, secret FROM notification_channels WHERE id = $1 FOR UPDATE`, id)
	c, err := scanChannel(func(dest ...any) error { return row.Scan(append(dest, &sealed)...) })
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, "", errNotFound
	}
	return c, sealed, err
}

// Update 整体更新渠道。重新启用或增订事件时从此刻起接收，不补发先前的事；停用时丢弃未发的消息；仍启用时未发的消息随即重试。
func (s *Service) Update(ctx context.Context, by journal.Actor, id int64, in Input) (Channel, error) {
	in, err := in.normalize()
	if err != nil {
		return Channel{}, err
	}
	var out Channel
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, sealed, err := lockChannel(ctx, tx, id)
		if err != nil {
			return err
		}
		secret := in.Secret
		if secret == "" && in.Kind == cur.Kind {
			if secret, err = s.sealer.Open(sealed); err != nil {
				return err
			}
		}
		next, err := s.checked(in, secret)
		if err != nil {
			return err
		}
		if next.Secret != "" {
			if sealed, err = s.sealer.Seal(next.Secret); err != nil {
				return err
			}
		}
		settings, err := json.Marshal(next.Settings)
		if err != nil {
			return err
		}
		fresh := next.Enabled && !cur.Enabled ||
			slices.ContainsFunc(next.Events, func(e string) bool { return !slices.Contains(cur.Events, e) })
		out, err = scanChannel(tx.QueryRowContext(ctx, `
			UPDATE notification_channels SET name = $2, kind = $3, settings = $4::jsonb, secret = $5, locale = $6, enabled = $7,
				events = $8, min_severity = $9, since = CASE WHEN $10 THEN now() ELSE since END, last_error = ''
			WHERE id = $1
			RETURNING `+channelCols,
			id, next.Name, next.Kind, string(settings), sealed, next.Locale, next.Enabled, next.Events, next.MinSeverity, fresh).Scan)
		if err != nil {
			return err
		}
		pending := `UPDATE notification_deliveries SET next_attempt_at = now() WHERE channel_id = $1 AND done_at IS NULL`
		if !next.Enabled {
			pending = `DELETE FROM notification_deliveries WHERE channel_id = $1 AND done_at IS NULL`
		}
		if _, err := tx.ExecContext(ctx, pending, id); err != nil {
			return err
		}
		if fields := changedFields(cur, next); len(fields) > 0 {
			tx.Record(channelEntry(id, journal.OpUpdated, by, map[string]any{"fields": fields}))
		}
		return nil
	})
	if err != nil {
		return Channel{}, err
	}
	s.poke()
	return out, nil
}

// Delete 删除渠道及其全部消息。
func (s *Service) Delete(ctx context.Context, by journal.Actor, id int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `DELETE FROM notification_channels WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		tx.Record(channelEntry(id, journal.OpDeleted, by, map[string]any{"name": name}))
		return nil
	})
}

// Test 按表单立即发送一条测试消息，不落库；id 大于 0 且凭据留空时沿用该渠道已存凭据。
func (s *Service) Test(ctx context.Context, id int64, in Input) error {
	in, err := in.normalize()
	if err != nil {
		return err
	}
	if in.Secret == "" && id > 0 {
		var kind, sealed string
		err := s.db.QueryRowContext(ctx, `SELECT kind, secret FROM notification_channels WHERE id = $1`, id).Scan(&kind, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if kind == in.Kind {
			if in.Secret, err = s.sealer.Open(sealed); err != nil {
				return err
			}
		}
	}
	if in, err = s.checked(in, in.Secret); err != nil {
		return err
	}
	if err := s.senders[in.Kind].send(ctx, in.Settings, in.Secret, testMessage(in.Locale, in.Name)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return Error{Status: http.StatusUnprocessableEntity, Key: "notification.sendFailed", Msg: "send failed: " + err.Error(),
			Args: map[string]any{"reason": err.Error()}}
	}
	return nil
}

// Wanted 返回启用渠道订阅的事件集合。
func (s *Service) Wanted(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT unnest(events) FROM notification_channels WHERE enabled`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out[e] = true
	}
	return out, rows.Err()
}

// notice 为一件待通知的事：同一渠道内 key 相同者只发一次，at 早于渠道开始接收的时刻则不发。
type notice struct {
	event    string
	key      string
	org      int64
	at       time.Time
	severity string // 漏洞的等级，其余事件为空
	message  func(locale string) Message
}

const severityRank = `array_position(ARRAY['low', 'medium', 'high', 'critical'], %s)`

// enqueue 为订阅该事件的启用渠道各写入一条待发消息（超长时拆为多条）。
func (s *Service) enqueue(ctx context.Context, tx *journal.Tx, n notice) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, locale FROM notification_channels
		WHERE enabled AND $1 = ANY(events) AND since <= $2
			AND ($3 = '' OR `+fmt.Sprintf(severityRank, "$3")+` >= `+fmt.Sprintf(severityRank, "min_severity")+`)`,
		n.event, n.at, n.severity)
	if err != nil {
		return err
	}
	defer rows.Close()
	type channel struct {
		id           int64
		kind, locale string
	}
	var channels []channel
	for rows.Next() {
		var c channel
		if err := rows.Scan(&c.id, &c.kind, &c.locale); err != nil {
			return err
		}
		channels = append(channels, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range channels {
		snd := s.senders[c.kind]
		if snd == nil {
			continue
		}
		for i, m := range split(n.message(c.locale), snd.limit()) {
			key := n.key
			if i > 0 {
				key = fmt.Sprintf("%s#%d", n.key, i+1)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO notification_deliveries (channel_id, organization_id, event_key, title, body) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (channel_id, event_key) DO NOTHING`, c.id, n.org, key, m.Title, m.Body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) notify(ctx context.Context, n notice) error {
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error { return s.enqueue(ctx, tx, n) }); err != nil {
		return err
	}
	s.poke()
	return nil
}

// FindingEvent 为漏洞通知的事由。
type FindingEvent string

const (
	FindingFound     FindingEvent = "found"
	FindingConfirmed FindingEvent = "confirmed"
	FindingFixed     FindingEvent = "fixed"
	FindingReopened  FindingEvent = "reopened"
)

// FindingChange 为一条漏洞流水带来的通知事由。
type FindingChange struct {
	FindingID int64
	What      FindingEvent
	JournalID int64
	At        time.Time
}

// NotifyFinding 按漏洞现值通知一次变化。发现通知每个漏洞每个渠道至多一次，等级上调后才进入接收范围的漏洞由此补发。
func (s *Service) NotifyFinding(ctx context.Context, c FindingChange, f Finding) error {
	n := notice{event: EventFindingChanged, key: fmt.Sprintf("finding:%d:%d", f.ID, c.JournalID), org: f.OrganizationID, at: c.At,
		severity: f.Severity, message: func(locale string) Message { return f.message(locale, c.What) }}
	if c.What == FindingFound {
		n.event, n.key, n.at = EventFindingFound, fmt.Sprintf("finding:%d:found", f.ID), f.CreatedAt
	}
	return s.notify(ctx, n)
}

// NotifyGoal 通知目标达成；同一目标重新打开后再次达成会再通知。
func (s *Service) NotifyGoal(ctx context.Context, orgID int64, organization string, g Goal) error {
	return s.notify(ctx, notice{event: EventGoalMet, key: fmt.Sprintf("goal:%s:%d", g.ID, g.ClosedAt.Unix()), org: orgID, at: g.ClosedAt,
		message: func(locale string) Message { return g.message(locale, organization) }})
}
