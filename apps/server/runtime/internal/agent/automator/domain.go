package automator

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

const domainWriteTimeout = 5 * time.Second

// OnDomainEvent 将 Ocellus 领域事件写入事件表供引擎按 id 顺序消费; 仅写入存在订阅的事件与 workspace.deleted, 写失败记日志丢弃.
func (e *Engine) OnDomainEvent(ev event.Event) {
	kind := ev.EventKind()
	if !e.cfg().domainKinds[kind] && kind != event.KindWorkspaceDeleted {
		return
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.Warn("automator: encode domain event, dropped", "kind", kind, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), domainWriteTimeout)
	defer cancel()
	if err := e.st.AppendEvent(ctx, &session.Event{Source: SourceDomain, Kind: kind, Payload: payload}); err != nil {
		slog.Warn("automator: append domain event, dropped", "kind", kind, "err", err)
	}
}

// EmitDomain 写入 Agent 领域事件 (session.purged, session.interrupted, session.input); tx 非空时复用调用方事务, 无订阅时跳过.
func (e *Engine) EmitDomain(ctx context.Context, tx *store.Store, ev event.Event) error {
	kind := ev.EventKind()
	if !e.cfg().domainKinds[kind] {
		return nil
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if tx == nil {
		tx = e.st
	}
	return tx.AppendEvent(ctx, &session.Event{Source: SourceDomain, Kind: kind, Payload: payload})
}

// OnSessionInterrupted 返回 Harness.Interrupt 回调, 在标记停止的同事务内写入 session.interrupted (早于 Stop 事件).
func (e *Engine) OnSessionInterrupted(sessionID int64) harness.OnMark {
	return func(ctx context.Context, tx *store.Store) error {
		return e.emitSessionEvent(ctx, tx, sessionID, KindSessionInterrupted)
	}
}

// OnSessionInput 返回 Harness.Send 与 Harness.Retry 回调, 在入队同事务内写入 session.input.
func (e *Engine) OnSessionInput(sessionID int64) harness.OnEnqueue {
	return func(ctx context.Context, tx *store.Store) error {
		return e.emitSessionEvent(ctx, tx, sessionID, KindSessionInput)
	}
}

// emitSessionEvent 为团队顶层会话写入交互领域事件; 非团队会话与子会话忽略.
func (e *Engine) emitSessionEvent(ctx context.Context, tx *store.Store, sessionID int64, kind string) error {
	rs := e.rs
	if tx != nil {
		rs = runstore.New(tx)
	}
	tm, owned, err := rs.TeamOfSession(ctx, sessionID)
	if err != nil || tm == nil {
		return err
	}
	in := SessionInput{WorkspaceID: tm.WorkspaceID, TeamID: tm.ID, SessionID: sessionID, Label: owned.Label}
	if kind == KindSessionInterrupted {
		return e.EmitDomain(ctx, tx, SessionInterrupted(in))
	}
	return e.EmitDomain(ctx, tx, in)
}
