package notification

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"
)

const (
	maxAttempts = 10
	maxBackoff  = 30 * time.Minute
	// idleScan 为没有待发消息时的兜底扫描间隔。
	idleScan = time.Minute
	// retention 为已了结消息的保留期，期内同一件事不重复通知。
	retention  = 180 * 24 * time.Hour
	pruneEvery = 24 * time.Hour
)

func backoff(attempts int) time.Duration {
	if attempts > 8 {
		return maxBackoff
	}
	return min(10*time.Second<<max(attempts-1, 0), maxBackoff)
}

// poke 唤醒投递循环。
func (s *Service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run 投递待发消息直至 ctx 结束：各渠道并行，同一渠道按入队次序逐条发送。
func (s *Service) Run(ctx context.Context) {
	var pruned time.Time
	for ctx.Err() == nil {
		if time.Since(pruned) > pruneEvery {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM notification_deliveries WHERE done_at < $1`, time.Now().Add(-retention)); err != nil && ctx.Err() == nil {
				slog.Warn("prune notification deliveries failed", "err", err)
			}
			pruned = time.Now()
		}
		wait, err := s.pass(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("deliver notifications failed", "err", err)
			wait = idleScan
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-time.After(wait):
		}
	}
}

// delivery 为一个渠道队首的待发消息。
type delivery struct {
	id, channel int64
	attempts    int
	next        time.Time
	kind        string
	settings    []byte
	sealed      string
	message     Message
}

// pass 给每个启用渠道发送到期的队首消息，返回距下一条到期的时长。
func (s *Service) pass(ctx context.Context) (time.Duration, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, c.id, d.attempts, d.next_attempt_at, c.kind, c.settings, c.secret, d.title, d.body
		FROM notification_channels c
		JOIN LATERAL (
			SELECT * FROM notification_deliveries WHERE channel_id = c.id AND done_at IS NULL ORDER BY id LIMIT 1
		) d ON true
		WHERE c.enabled`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var due []delivery
	wait := idleScan
	for rows.Next() {
		var d delivery
		if err := rows.Scan(&d.id, &d.channel, &d.attempts, &d.next, &d.kind, &d.settings, &d.sealed, &d.message.Title, &d.message.Body); err != nil {
			return 0, err
		}
		if left := time.Until(d.next); left > 0 {
			wait = min(wait, left)
		} else {
			due = append(due, d)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(due) == 0 {
		return wait, nil
	}
	errs := make([]error, len(due))
	var wg sync.WaitGroup
	for i, d := range due {
		wg.Go(func() {
			sendErr := s.send(ctx, d)
			if ctx.Err() == nil { // 停机时保留原状，下次启动再发
				errs[i] = s.settle(ctx, d, sendErr)
			}
		})
	}
	wg.Wait()
	if s.facts != nil {
		s.facts.NotificationChannelsChanged()
	}
	return 0, errors.Join(errs...)
}

func (s *Service) send(ctx context.Context, d delivery) error {
	snd := s.senders[d.kind]
	if snd == nil {
		return &sendError{msg: "unsupported notification service", permanent: true}
	}
	secret, err := s.sealer.Open(d.sealed)
	if err != nil {
		return &sendError{msg: err.Error(), permanent: true}
	}
	var settings map[string]string
	if err := json.Unmarshal(d.settings, &settings); err != nil {
		return err
	}
	return snd.send(ctx, settings, secret, d.message)
}

// settle 记下一次发送的结果：限流时按服务给的时长再发且不计次数，其余失败退避重试，重试无用或次数用尽时了结。
func (s *Service) settle(ctx context.Context, d delivery, sendErr error) error {
	if sendErr == nil {
		_, err := s.db.ExecContext(ctx, `
			WITH sent AS (UPDATE notification_deliveries SET attempts = attempts + 1, done_at = now(), error = '' WHERE id = $1)
			UPDATE notification_channels SET last_sent_at = now(), last_error = '' WHERE id = $2`, d.id, d.channel)
		return err
	}
	failure, _ := errors.AsType[*sendError](sendErr)
	if failure == nil {
		failure = &sendError{msg: sendErr.Error()}
	}
	if failure.retryAfter > 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE notification_deliveries SET next_attempt_at = $2 WHERE id = $1`,
			d.id, time.Now().Add(failure.retryAfter))
		return err
	}
	attempts := d.attempts + 1
	dropped := failure.permanent || attempts >= maxAttempts
	slog.Warn("send a notification failed", "channel", d.channel, "delivery", d.id, "attempts", attempts, "dropped", dropped, "err", failure.msg)
	_, err := s.db.ExecContext(ctx, `
		WITH failed AS (
			UPDATE notification_deliveries SET attempts = $3, next_attempt_at = $4, error = $5, done_at = CASE WHEN $6 THEN now() END WHERE id = $1
		)
		UPDATE notification_channels SET last_error = $5 WHERE id = $2`,
		d.id, d.channel, attempts, time.Now().Add(s.backoff(attempts)), failure.msg, dropped)
	return err
}
