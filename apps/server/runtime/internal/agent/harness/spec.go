package harness

import (
	"context"
	"errors"
	"log/slog"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// requestSpec 组装模型请求公共项 (画像, 思考参数, 系统提示, 工具与媒体读取), 供 buildSpec 与 ModelRequest 共用; 解析后的模型参数记入 env 供子会话继承.
// 会话自己记下的模型已不在任何供应商下时, 按接替的选择另选一个 (msgs 为将发出的历史, 供排除窗口装不下的模型; 可为 nil) 并记入 env.replaced,
// 由开轮处锁定到会话; 无可选模型时报解析的错误.
func (h *Harness) requestSpec(ctx context.Context, env *sessionEnv, msgs []loop.Message) (loop.Spec, error) {
	s, r := env.s, env.r
	model, thinking, effort := effective(s, r)
	profile, err := h.model.Resolve(ctx, model)
	var replaced *loop.Replaced
	if err != nil && s.Model != "" {
		providerID, modelID := store.SplitModelRef(s.Model)
		if next, why, ok := h.model.Fallback(ctx, loop.Profile{Provider: providerID, Model: modelID}, err, loop.ContextTokens(loop.Spec{}, msgs)); ok {
			profile, err, env.replaced = next, nil, true
			replaced = &loop.Replaced{Provider: providerID, Model: modelID, Cause: why}
		}
	}
	if err != nil {
		return loop.Spec{}, err
	}
	tools, err := h.sessionTools(ctx, s, r)
	if err != nil {
		return loop.Spec{}, err
	}
	env.model, env.thinking, env.effort = store.ModelRef(profile.Provider, profile.Model), thinking, effort
	return loop.Spec{
		Provider: h.model, Profile: profile, Replaced: replaced, Thinking: thinking, Effort: effort,
		System: h.systemPrompt(r),
		Tools:  h.bindTools(env, tools),
		LoadMedia: func(m loop.Media) ([]byte, error) {
			limit := int64(fsx.MaxImage)
			if m.IsPDF() {
				limit = fsx.MaxPDF
			}
			// 快照直接读宿主机工作空间目录; 其余路径按会话文件工具边界解析.
			ws := env.Workspace()
			if rel, ok := tool.MediaSnapshot(ws, m.Path); ok {
				return ws.Ocellus().ReadBytes(rel, limit)
			}
			at, err := workspace.Reach(ws, m.Path)
			if err != nil {
				return nil, err
			}
			return at.Root.ReadBytes(at.Rel, limit)
		},
		MediaNotes: mediaNotes,
	}, nil
}

// mediaNotes 定义媒体未直接附给模型时的续读指引文案.
var mediaNotes = loop.MediaNotes{
	PDFUnsupported: "The current model does not accept PDFs; convert it to text first (such as with pdftotext) to read it.",
	Dropped:        "The images and PDFs already in the context are at the limit for one request, so this one was not attached; read it again with Read after the context is compacted.",
}

// buildSpec 组装单轮 loop.Spec; batch 非空表示从挂起处续跑.
func (u *unit) buildSpec(tctx context.Context, s *session.Session, r *role.Role, batch []loop.BatchCall) (loop.Spec, error) {
	h := u.h
	hist, err := h.st.MessagesForRun(background(), s.ID)
	if err != nil {
		return loop.Spec{}, err
	}
	msgs := toLoopMessages(h.life.history(s, hist))
	env := &sessionEnv{h: h, s: s, r: r}
	rs, err := h.requestSpec(background(), env, msgs)
	if err != nil {
		return loop.Spec{}, err
	}
	if env.replaced {
		// 会话记下的模型已不存在: 重新锁定到另选的模型, 此后各轮直接使用.
		slog.Info("the session's model is gone; moving it to another model", "session", s.ID, "from", s.Model, "to", env.model)
		if err := h.st.SetSessionModel(background(), s.ID, env.model); err != nil {
			slog.Warn("lock the session to its replacement model", "session", s.ID, "model", env.model, "err", err)
		}
	}
	// profile 为本轮当前模型: 接替模型首次调用成功后改为接替模型, 并锁定为会话模型 (此后各轮直接使用, 不再回试原模型).
	profile := rs.Profile
	seq, err := h.st.NextSeq(background(), s.ID)
	if err != nil {
		return loop.Spec{}, err
	}
	// 续跑首条消息 (工具结果) 落库时同事务清除挂起批次, 避免重复等待.
	persist := u.persistMessage
	if batch != nil {
		first := true
		persist = func(seq int, m loop.Message) error {
			if first {
				first = false
				return u.persistMessageClearBatch(seq, m)
			}
			return u.persistMessage(seq, m)
		}
	}
	spec := loop.Spec{
		Provider: rs.Provider, Profile: profile, Thinking: rs.Thinking, Effort: rs.Effort,
		System:        rs.System,
		History:       msgs,
		Tools:         rs.Tools,
		MaxTurns:      h.maxTurns(r),
		MaxToolOutput: h.cfg().MaxToolOutput,
		Limits: loop.Limits{
			DefaultToolTimeout: h.cfg().DefaultToolTimeout, MaxToolTimeout: h.cfg().MaxToolTimeout,
		},
		Hooks:         loopHooks{h: h, s: s, env: env},
		StopRequested: u.stopRequested, // 轮次停止标记 (ctx 取消同步生效)
		TakeInputs:    u.takeInputs(s, r, batch == nil),
		LoadMedia:     rs.LoadMedia,
		MediaNotes:    rs.MediaNotes,
		StartSeq:      seq,
		AfterCompact: func() []loop.Part {
			return h.life.parts(background(), &Occasion{Moment: ContextReset, Session: s, Role: r, ContextWindow: profile.Window})
		},
		// 已完成工具结果与助手消息在关闭时仍须落库以防重启重复执行; 被 stop 放弃的单元经 unit.hold 阻断写入.
		OnMessage: persist,
		OnCompact: func(seq int, m loop.Message) error { return u.persistCompaction(s, seq, m, "auto", "") },
		OnUsage: func(kind string, uu loop.Usage) {
			err := h.st.RecordUsage(background(), store.Usage{
				SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, Model: profile.Model, Kind: kind,
				Input: uu.Input, Output: uu.Output, CacheRead: uu.CacheRead, CacheWrite: uu.CacheWrite, Reasoning: uu.Reasoning,
			})
			if err != nil {
				slog.Warn("record usage", "session", s.ID, "err", err)
			}
		},
		OnToolCalls: func(calls []loop.CallRecord) { h.recordToolCalls(s, calls) },
		OnTextDelta: func(t string) { u.say(Feedback{Kind: "delta", SessionID: s.ID, Delta: t}) },
		OnThinkingDelta: func(t string) {
			u.say(Feedback{Kind: "delta", SessionID: s.ID, Delta: t, Thinking: true})
		},
		OnToolInputDelta: func(name, t string) {
			u.say(Feedback{Kind: "delta", SessionID: s.ID, Delta: t, Tool: name})
		},
		OnRetry: func(r loop.Retry) {
			u.say(Feedback{Kind: "retry", SessionID: s.ID, Retry: &CallRetry{Attempt: r.Attempt, Max: r.Max, At: r.At, Error: r.Error}})
		},
		Fallback: func(ctx context.Context, from loop.Profile, cause error, tokens int) (loop.Profile, string, bool) {
			next, why, ok := h.model.Fallback(ctx, from, cause, tokens)
			if ok && cause != nil {
				h.recordFallback(s, cause)
			}
			return next, why, ok
		},
		OnSwitch: func(to loop.Profile) {
			profile = to
			env.model = store.ModelRef(to.Provider, to.Model)
			if err := h.st.SetSessionModel(background(), s.ID, env.model); err != nil {
				slog.Warn("lock the session to its fallback model", "session", s.ID, "model", env.model, "err", err)
			}
		},
		OnEnd: func(_ context.Context, end loop.End) []loop.Part {
			cause := context.Cause(tctx)
			if errors.Is(cause, errShutdown) || errors.Is(cause, loop.ErrStop) || end.Reason == loop.EndStop { // 含停止标记触发的 stop
				return nil // 关闭跳过中断收尾; stop 事件由 stopOne 统一触发
			}
			return u.onEnd(tctx, s, end)
		},
	}
	if batch != nil {
		// 挂起续跑沿用本轮已消耗的助手消息轮次 (跨重启有效).
		turns, err := h.st.RoundTurns(background(), s.ID)
		if err != nil {
			return loop.Spec{}, err
		}
		spec.Resume = &loop.Resume{Batch: batch}
		spec.Turns = turns
	}
	return spec, nil
}
