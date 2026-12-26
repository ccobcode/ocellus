// Package backoff 提供统一的指数退避重试原语。
package backoff

import (
	"context"
	"errors"
	"time"
)

// Policy 定义指数退避参数：第 n 次失败（从 0 计）等待 min(Initial*2^n, Max)；Attempts 为 0 表示不限次数。
type Policy struct {
	Initial  time.Duration
	Max      time.Duration
	Attempts int
}

func (p Policy) Delay(attempt int) time.Duration {
	d := p.Initial
	for i := 0; i < attempt && d < p.Max; i++ {
		d *= 2
	}
	return min(d, p.Max)
}

type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent 标记不可重试的错误，Do 遇到时解包并立即返回。
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanent{err}
}

func IsPermanent(err error) bool {
	_, ok := errors.AsType[permanent](err)
	return ok
}

// Sleep 等待 d，ctx 结束时提前返回 false。
func Sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Do 按 p 退避重试 fn（attempt 从 0 计），遇 Permanent 错误立即返回，ctx 取消时返回 context.Cause(ctx)。
func Do(ctx context.Context, p Policy, fn func(attempt int) error) error {
	for attempt := 0; ; attempt++ {
		err := fn(attempt)
		if err == nil {
			return nil
		}
		if perm, ok := errors.AsType[permanent](err); ok {
			return perm.err
		}
		if p.Attempts > 0 && attempt+1 >= p.Attempts {
			return err
		}
		if !Sleep(ctx, p.Delay(attempt)) {
			return context.Cause(ctx)
		}
	}
}
