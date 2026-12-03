// Package deadline 提供带期限的异步执行 (供工具, hook 与 Automator 规则/动作使用): 超时后立即返回调用方, 迟到返回值交由 late 回调处理.
package deadline

import (
	"context"
	"errors"
	"fmt"
)

// ErrExpired 表示 wait 已结束而 fn 尚未返回, 错误同时包装 context.Cause(wait).
var ErrExpired = errors.New("deadline: call has not returned")

// Run 在独立协程执行 fn 并等待返回或 wait 结束: panic 转为 error; 同时就绪时优先返回 fn 结果; 超时返回 ErrExpired 并在后台将迟到结果交给 late.
func Run[T any](wait context.Context, fn func() (T, error), late func(T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r = result{err: fmt.Errorf("panic: %v", p)}
			}
			ch <- r
		}()
		r.v, r.err = fn()
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-wait.Done():
	}
	select {
	case r := <-ch:
		return r.v, r.err
	default:
	}
	if late != nil {
		go func() {
			r := <-ch
			late(r.v, r.err)
		}()
	}
	var zero T
	return zero, fmt.Errorf("%w: %w", ErrExpired, context.Cause(wait))
}
