package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// retireRetry 为会话退役失败时的无限退避策略, 直至成功或模块关闭.
var retireRetry = backoff.Policy{Initial: 5 * time.Second, Max: time.Minute}

// Reassemble 串行按新插件来源原地重装配工具, 目录与 Automator, 并退役定义已移除的会话; 校验失败保持现状.
func (m *Module) Reassemble(ctx context.Context, src contrib.Source) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	reg, catalog, automators, err := m.rebuild(src)
	if err != nil {
		return err
	}
	apply, err := m.Engine.PrepareReconfigure(automators...)
	if err != nil {
		return err
	}
	if err := m.Harness.ReplaceTools(reg.Snapshot()); err != nil {
		return err
	}
	// 校验已全部通过, 此后仅原子发布配置, 调用方可安全释放前一批插件进程.
	m.catalog.set(catalog)
	apply()
	if err := m.retireSessions(ctx); err != nil {
		slog.Warn("plugin config applied; retiring sessions failed, retrying", "err", err)
		first := err
		m.cleanup.start(func(ctx context.Context) {
			_ = backoff.Do(ctx, retireRetry, func(attempt int) error {
				if attempt == 0 {
					return first // 第 0 次直接复用上方首次调用的错误
				}
				m.reloadMu.Lock()
				err := m.retireSessions(ctx) // 每次按现行配置重算退役列表, 避免误退役重新启用的角色
				m.reloadMu.Unlock()
				if err != nil {
					slog.Warn("retire plugin sessions, retrying", "err", err)
				}
				return err
			})
		})
	}
	return nil
}

func (m *Module) retireSessions(ctx context.Context) error {
	retired, err := m.Engine.RetiredSessions(ctx)
	if err != nil {
		return err
	}
	return m.Harness.RetireSessions(ctx, retired)
}
