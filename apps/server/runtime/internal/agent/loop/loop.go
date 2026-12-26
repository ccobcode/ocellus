package loop

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/deadline"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

var interruptedText = Unfinished("the round was cancelled, timed out or stopped")

type loop struct {
	spec  Spec
	tools map[string]*Tool
	msgs  []Message
	seq   int
	turns int // 仅统计常规模型调用，不计压缩摘要

	// recoveries 统计连续输出截断次数，正常回复后清零。
	recoveries int
	// reactive 标记上次正常回复后是否已执行超窗压缩，正常回复后清零。
	reactive bool
	// media 按路径缓存本轮已读取的媒体快照。
	media map[string][]byte
	// badInput 记录上一次回复中 JSON 非法的工具调用（Ocellus id -> 错误说明），其入参已替换为 {}。
	badInput map[string]string
	// replaced 为接替模型首次调用成功后待记入下一条助手消息的被接替模型。
	replaced *Replaced
	// schemas 缓存编译后的工具入参 schema，编译失败记 nil 跳过校验。
	schemas map[string]*InputSchema
	// hookStop 记录批内 PreToolUse/PostToolUse 触发的停止原因（stopMu 保护并发写入）。
	stopMu   sync.Mutex
	hookStop string
}

// Run 执行单轮对话循环，直至自然结束，触达限额，被中断或挂起于工具等待点。
func Run(ctx context.Context, spec Spec) Result {
	l := &loop{spec: spec, seq: spec.StartSeq, turns: spec.Turns, tools: map[string]*Tool{}, replaced: spec.Replaced}
	for i := range l.spec.Tools {
		l.tools[l.spec.Tools[i].Name] = &l.spec.Tools[i]
	}
	l.msgs = sinceCompaction(cloneMessages(spec.History))

	if spec.Resume != nil {
		if res, ended := l.continueBatch(ctx, spec.Resume.Batch); ended {
			return res
		}
	}

	for {
		if res, ended := l.checkLimits(ctx); ended {
			return res
		}
		if err := l.maybeCompact(ctx); err != nil {
			return l.end(ctx, l.classify(ctx), err)
		}
		l.takeInputs()
		l.turns++

		reply, err := l.call(ctx)
		if err != nil {
			if ctx.Err() == nil && contextOverflow(err) {
				if err := l.overflowed(ctx, err); err != nil {
					return l.end(ctx, l.classify(ctx), err)
				}
				continue
			}
			return l.end(ctx, l.classify(ctx), err)
		}
		switch reply.Stop {
		case StopRefusal:
			return l.refused(ctx, reply)
		case StopMaxTokens:
			if res, ended := l.truncated(ctx, reply); ended {
				return res
			}
			continue
		case StopContextWindow:
			if res, ended := l.windowFull(ctx, reply); ended {
				return res
			}
			continue
		}
		l.recoveries, l.reactive = 0, false
		if err := l.save(l.assistantMessage(reply)); err != nil {
			return l.end(ctx, EndAPIError, err)
		}

		calls := toolCalls(reply.Parts)
		if len(calls) > 0 {
			batch := l.decide(ctx, calls)
			if res, ended := l.continueBatch(ctx, batch); ended {
				return res
			}
			continue
		}

		// 模型无工具调用时拉取新输入或交由 Stop hook 决定是否续跑（受 maxTurns 约束）。
		if l.takeInputs() > 0 {
			continue
		}
		if cont := l.onEnd(ctx, EndNatural, nil); len(cont) > 0 {
			if err := l.save(Message{Role: "user", Kind: KindSynthetic, Parts: cont}); err != nil {
				return l.end(ctx, EndAPIError, err) // 写消息失败按 api_error 结束，走 StopFailure
			}
			continue
		}
		return l.finish(EndNatural, nil)
	}
}

func (l *loop) checkLimits(ctx context.Context) (Result, bool) {
	if ctx.Err() != nil {
		return l.end(ctx, l.classify(ctx), nil), true
	}
	// 限额检查先于停止标记，确保已达上限的轮次按 EndMaxTurns 结束。
	if l.spec.MaxTurns >= 0 && l.turns >= l.spec.MaxTurns {
		return l.end(ctx, EndMaxTurns, nil), true
	}
	if l.spec.StopRequested() {
		return l.end(ctx, EndStop, nil), true
	}
	return Result{}, false
}

// classify 按 ctx 状态归类失败：未取消为 EndAPIError，否则按 cause 区分 EndShutdown、EndTimeout 与 EndStop。
func (l *loop) classify(ctx context.Context) EndReason {
	if ctx.Err() == nil {
		return EndAPIError
	}
	switch {
	case errors.Is(context.Cause(ctx), ErrShutdown):
		return EndShutdown
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		return EndTimeout
	default:
		return EndStop
	}
}

// end 调用 OnEnd 并返回终态（非自然结束忽略返回值）。
func (l *loop) end(ctx context.Context, reason EndReason, err error) Result {
	l.onEnd(ctx, reason, err)
	return l.finish(reason, err)
}

func (l *loop) onEnd(ctx context.Context, reason EndReason, err error) []Part {
	// 脱离取消信号，避免结束阶段 hook 立即超时。
	return l.spec.OnEnd(context.WithoutCancel(ctx), End{Reason: reason, Err: err})
}

func (l *loop) finish(reason EndReason, err error) Result {
	return Result{End: reason, Err: err}
}

// maxOutputRecoveries 为连续输出截断续写上限。
const maxOutputRecoveries = 3

// 输出截断续写提示（区分工具调用截断，纯思考截断与常规截断）。
const (
	outputLimitInToolCall    = "Your response was cut off because it exceeded the output token limit. The cut fell inside a tool call, so that call did not run and nothing of it was kept. Make the call again in a shorter response: split long content across several smaller tool calls. For a long file, write the first part and then append the rest in later calls."
	outputLimitWhileThinking = "Output token limit hit while you were still reasoning, before this response produced any text or tool call. That reasoning was not kept and is not part of this conversation, so there is nothing to resume. Continue from the conversation above: reason much more briefly and produce your answer or next tool call well within the output limit."
	outputLimitResume        = "Output token limit hit. Resume directly — no apology, no recap of what you were doing. Pick up mid-thought if that is where the cut happened. Break remaining work into smaller pieces."
)

// truncated 处理 max_tokens 截断：丢弃半截工具调用，执行完整调用并追加续写提示（纯思考不落库）；
// 连续超限按 api_error 结束。
func (l *loop) truncated(ctx context.Context, reply Reply) (Result, bool) {
	parts, cut := dropCutCall(reply.Parts)
	l.recoveries++
	if l.recoveries > maxOutputRecoveries {
		if err := l.keepUnrun(reply, parts, "The output was truncated; the tool was not run."); err != nil {
			return l.end(ctx, EndAPIError, err), true
		}
		return l.end(ctx, EndAPIError, fmt.Errorf("%w: %d times in a row", ErrMaxOutputTokens, l.recoveries)), true
	}
	nudge := outputLimitResume
	switch {
	case cut:
		nudge = outputLimitInToolCall
	case !visible(parts):
		nudge = outputLimitWhileThinking
	}
	if visible(parts) {
		reply.Parts = parts
		if err := l.save(l.assistantMessage(reply)); err != nil {
			return l.end(ctx, EndAPIError, err), true
		}
		if calls := toolCalls(parts); len(calls) > 0 {
			if res, ended := l.continueBatch(ctx, l.decide(ctx, calls)); ended {
				return res, true
			}
		}
	}
	nudgePart := Part{Type: "text", Text: nudge, Origin: &Origin{Source: SourceOutputLimit}}
	if err := l.save(Message{Role: "user", Kind: KindSynthetic, Parts: []Part{nudgePart}}); err != nil {
		return l.end(ctx, EndAPIError, err), true
	}
	return Result{}, false
}

// windowFull 处理 context_window 停止：落库完整输出（跳过工具执行）并触发超窗压缩。
func (l *loop) windowFull(ctx context.Context, reply Reply) (Result, bool) {
	parts, _ := dropCutCall(reply.Parts)
	if err := l.keepUnrun(reply, parts, "The context window was full; the tool was not run."); err != nil {
		return l.end(ctx, EndAPIError, err), true
	}
	if err := l.overflowed(ctx, errors.New("the context exceeded the model's window")); err != nil {
		return l.end(ctx, l.classify(ctx), err), true
	}
	return Result{}, false
}

// refused 落库拒绝前已产出内容（未执行工具补错误结果），并以 api_error 结束。
func (l *loop) refused(ctx context.Context, reply Reply) Result {
	if err := l.keepUnrun(reply, reply.Parts, "The response was refused; the tool was not run."); err != nil {
		return l.end(ctx, EndAPIError, err)
	}
	if reason := strings.TrimSpace(reply.Refusal); reason != "" {
		return l.end(ctx, EndAPIError, fmt.Errorf("the model refused the request: %s", reason))
	}
	return l.end(ctx, EndAPIError, errors.New("the model refused the request"))
}

// overflowed 在上下文超窗时触发一次响应式压缩（reactive compact）；上次正常回复后已压缩过或被 PreCompact 阻止时返回 cause。
func (l *loop) overflowed(ctx context.Context, cause error) error {
	if l.reactive {
		return cause
	}
	if reason := l.spec.Hooks.PreCompact(ctx); reason != "" {
		return fmt.Errorf("%w (compaction blocked by a hook: %s)", cause, reason)
	}
	l.reactive = true
	return l.compact(ctx, "", true)
}

// keepUnrun 落库异常停止的回复（忽略纯思考），并为未执行的工具调用补写错误结果。
func (l *loop) keepUnrun(reply Reply, parts []Part, note string) error {
	if !visible(parts) {
		return nil
	}
	reply.Parts = parts
	if err := l.save(l.assistantMessage(reply)); err != nil {
		return err
	}
	calls := toolCalls(parts)
	if len(calls) == 0 {
		return nil
	}
	results := make([]Part, 0, len(calls))
	for _, c := range calls {
		results = append(results, ResultPart(c.ID, ToolResult{Output: note, IsError: true}))
	}
	return l.save(Message{Role: "user", Parts: results})
}

// dropCutCall 丢弃末尾因截断而不完整的 tool_call。
func dropCutCall(parts []Part) (out []Part, cut bool) {
	if n := len(parts); n > 0 && parts[n-1].Type == "tool_call" {
		return parts[:n-1], true
	}
	return parts, false
}

// visible 报告片段中是否包含非空文本或工具调用。
func visible(parts []Part) bool {
	return slices.ContainsFunc(parts, func(p Part) bool {
		return p.Type == "tool_call" || p.Type == "text" && strings.TrimSpace(p.Text) != ""
	})
}

func contextOverflow(err error) bool {
	fr, ok := errors.AsType[*FailedRequest](err)
	return ok && fr.Cause == StopContextWindow
}

func interrupted() ToolResult {
	return ToolResult{Output: interruptedText, IsError: true, Interrupted: true}
}

func shutdown(ctx context.Context) bool { return errors.Is(context.Cause(ctx), ErrShutdown) }

func (l *loop) save(m Message) error { return l.saveWith(l.spec.OnMessage, m) }

// takeInputs 拉取本轮新到输入并推进序号（落库由调用方完成）。
func (l *loop) takeInputs() int {
	if l.spec.TakeInputs == nil {
		return 0
	}
	msgs := l.spec.TakeInputs(l.seq)
	for _, m := range msgs {
		m.Parts = slices.Clone(m.Parts)
		l.msgs = append(l.msgs, m)
		l.seq++
	}
	return len(msgs)
}

// saveWith 追加消息并持久化，成功后递增序号。
func (l *loop) saveWith(persist func(seq int, m Message) error, m Message) error {
	m.Parts = append([]Part{}, m.Parts...) // 空切片序列化为 []
	l.msgs = append(l.msgs, m)
	if err := persist(l.seq, m); err != nil {
		return err
	}
	l.seq++
	return nil
}

func (l *loop) assistantMessage(reply Reply) Message {
	m := Message{Role: "assistant", Parts: reply.Parts, Meta: &MessageMeta{
		Model: l.spec.Profile.Model, Provider: l.spec.Profile.Provider, Stop: reply.Stop, Usage: reply.Usage, Replaced: l.replaced,
	}}
	l.replaced = nil
	return m
}

func (l *loop) requestMessages() []Message {
	return l.attachMedia(forModel(pairToolResults(cloneMessages(l.msgs)), l.spec.Profile))
}

// attachMedia 按时间顺序填充媒体字节直至份数/字节上限（保持前部消息稳定以命中提示缓存），
// 超限，不支持或读取失败项改发说明。
func (l *loop) attachMedia(msgs []Message) []Message {
	count, total := 0, 0
	for mi := range msgs {
		for pi := range msgs[mi].Parts {
			p := &msgs[mi].Parts[pi]
			if len(p.Media) == 0 {
				continue
			}
			media := make([]Media, len(p.Media))
			copy(media, p.Media)
			for k := range media {
				m := &media[k]
				m.Data, m.Note = nil, ""
				switch {
				case m.IsPDF() && !l.spec.Profile.PDF:
					m.Note = cmp.Or(l.spec.MediaNotes.PDFUnsupported, "The current model does not accept PDFs.")
				case !m.IsPDF() && !l.spec.Profile.Images:
					m.Note = "The current model does not accept images; this content was not passed to it."
				case count >= maxMediaPerRequest:
					m.Note = cmp.Or(l.spec.MediaNotes.Dropped, mediaFull)
				default:
					data, err := l.loadMedia(*m)
					switch {
					case err != nil:
						m.Note = "Unreadable: " + err.Error()
					case total+len(data) > maxMediaBytes:
						m.Note = cmp.Or(l.spec.MediaNotes.Dropped, mediaFull)
					default:
						m.Data = data
						count++
						total += len(data)
					}
				}
			}
			p.Media = media
		}
	}
	return msgs
}

const mediaFull = "The images and PDFs already in the context are at the limit for one request, so this one was not attached."

func (l *loop) loadMedia(m Media) ([]byte, error) {
	if data, ok := l.media[m.Path]; ok {
		return data, nil
	}
	if l.spec.LoadMedia == nil {
		return nil, errors.New("nothing to read it from")
	}
	data, err := l.spec.LoadMedia(m)
	if err != nil {
		return nil, err
	}
	if l.media == nil {
		l.media = map[string][]byte{}
	}
	l.media[m.Path] = data
	return data, nil
}

// request 构造模型请求；摘要调用复用 system 与 tools 以命中提示缓存。
func (l *loop) request(msgs []Message) Request {
	specs := make([]ToolSpec, 0, len(l.spec.Tools))
	for _, t := range l.spec.Tools {
		specs = append(specs, t.Spec())
	}
	return Request{Profile: l.spec.Profile, Thinking: l.spec.Thinking, Effort: l.spec.Effort, System: l.spec.System, Messages: msgs, Tools: specs}
}

// RequestAt 按 Run 相同规则构造给定历史的模型请求（compaction 为 true 时构造摘要请求）。
func RequestAt(spec Spec, history []Message, compaction bool) Request {
	l := &loop{spec: spec}
	l.msgs = sinceCompaction(cloneMessages(history))
	if compaction {
		return l.summaryRequest("", false)
	}
	return l.request(l.requestMessages())
}

func (l *loop) call(ctx context.Context) (Reply, error) {
	reply, err := l.stream(ctx, "turn", func() Request { return l.request(l.requestMessages()) }, func(ev Event) error {
		switch ev.Kind {
		case "text":
			l.spec.OnTextDelta(ev.Text)
		case "thinking":
			l.spec.OnThinkingDelta(ev.Text)
		case "tool_input":
			if l.spec.OnToolInputDelta != nil {
				l.spec.OnToolInputDelta(ev.Name, ev.Text)
			}
		case "retry":
			if l.spec.OnRetry != nil && ev.Retry != nil {
				l.spec.OnRetry(*ev.Retry)
			}
		}
		return nil
	})
	if err != nil {
		return Reply{}, err
	}
	if reply.Usage != (Usage{}) {
		l.spec.OnUsage("turn", reply.Usage)
	}
	reply.Parts = l.assignToolIDs(reply.Parts)
	l.badInput = rejectInvalidInput(reply.Parts)
	return reply, nil
}

// rejectInvalidInput 将非法 JSON 入参替换为 {}（避免落库与回传失败），并返回含原文前缀的错误说明；合法入参的重复键按后者合并。
func rejectInvalidInput(parts []Part) map[string]string {
	var bad map[string]string
	for i := range parts {
		p := &parts[i]
		if p.Type != "tool_call" || len(p.Input) == 0 {
			continue
		}
		if json.Valid(p.Input) {
			p.Input = uniqueKeys(p.Input)
			continue
		}
		var v any
		err := json.Unmarshal(p.Input, &v)
		if bad == nil {
			bad = map[string]string{}
		}
		bad[p.ToolUseID] = fmt.Sprintf("InputValidationError: JSON parse failed (%v). You sent (first %d bytes): %s", err, min(len(p.Input), invalidInputEcho), clip.Runes(string(p.Input), invalidInputEcho))
		p.Input = json.RawMessage(`{}`)
	}
	return bad
}

// uniqueKeys 将含重复键的 JSON 按后出现者为准重新编码（与 encoding/json，JSON.parse 的取值一致），以免严格的上游拒收整条请求；
// 无重复键或非法时原样返回，字节不变以命中提示缓存。
func uniqueKeys(in json.RawMessage) json.RawMessage {
	if !json.Valid(in) || !duplicated(json.NewDecoder(bytes.NewReader(in))) {
		return in
	}
	dec := json.NewDecoder(bytes.NewReader(in))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return in
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return in
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// duplicated 判断 dec 的下一个值（须为合法 JSON）中是否有对象含重复键。
func duplicated(dec *json.Decoder) bool {
	tok, _ := dec.Token()
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			tok, _ := dec.Token()
			key, _ := tok.(string)
			if seen[key] || duplicated(dec) {
				return true
			}
			seen[key] = true
		}
	case json.Delim('['):
		for dec.More() {
			if duplicated(dec) {
				return true
			}
		}
	default:
		return false
	}
	_, _ = dec.Token() // 闭合的 } 或 ]
	return false
}

// stream 发起一次模型调用（kind 为 turn | compaction，请求经 build 按当前 Profile 构造）：调用前与失败且未流出内容后
// 经 Spec.Fallback 询问接替模型，换用后按新 Profile 重建请求重发；接替模型首次成功后经 Spec.OnSwitch 通知，
// 被接替的模型记入下一条助手消息（MessageMeta.Replaced），接替后仍失败时记入 FailedRequest.Replaced。
// 已试过的模型不再重试，已流出内容时不接替（订阅方已收到部分正文）。
func (l *loop) stream(ctx context.Context, kind string, build func() Request, onEvent func(Event) error) (Reply, error) {
	type model struct {
		provider int64
		id       string
	}
	start := l.spec.Profile
	tried := map[model]bool{}
	var cause error
	replaced := l.replaced // 尚未记入消息的接替（开轮前或此前的压缩），否则在首次接替时记下原模型与原因，随回复或失败一起交出
	for {
		if next, why, ok := l.fallback(ctx, cause); ok && !tried[model{next.Provider, next.Model}] {
			if replaced == nil {
				replaced = &Replaced{Provider: start.Provider, Model: start.Model, Cause: why}
			}
			l.spec.Profile = next
		} else if cause != nil {
			return Reply{}, markKind(cause, kind, replaced)
		}
		tried[model{l.spec.Profile.Provider, l.spec.Profile.Model}] = true
		emitted := false
		reply, err := l.spec.Provider.Stream(ctx, build(), func(ev Event) error {
			if ev.Kind != "retry" {
				emitted = true
			}
			return onEvent(ev)
		})
		if err == nil {
			l.replaced = replaced
			if l.spec.Profile != start && l.spec.OnSwitch != nil {
				l.spec.OnSwitch(l.spec.Profile)
			}
			return reply, nil
		}
		if emitted || ctx.Err() != nil || l.spec.Fallback == nil {
			return Reply{}, markKind(err, kind, replaced)
		}
		cause = err
	}
}

func (l *loop) fallback(ctx context.Context, cause error) (Profile, string, bool) {
	if l.spec.Fallback == nil {
		return Profile{}, "", false
	}
	return l.spec.Fallback(ctx, l.spec.Profile, cause, ContextTokens(l.spec, l.msgs))
}

func markKind(err error, kind string, replaced *Replaced) error {
	if fr, ok := errors.AsType[*FailedRequest](err); ok {
		fr.Kind, fr.Replaced = kind, replaced
	}
	return err
}

// assignToolIDs 为新工具调用分配随机 Ocellus id（原 id 存入 ProviderID），确保跨压缩唯一且供前端关联；
// 回传原模型时再映射还原（见 forModel）。
func (l *loop) assignToolIDs(parts []Part) []Part {
	out := slices.Clone(parts)
	for i := range out {
		if out[i].Type != "tool_call" {
			continue
		}
		out[i].ProviderID, out[i].ToolUseID = out[i].ToolUseID, newToolUseID()
	}
	return out
}

// forModel 按目标模型构造出站消息：仅同模型（同一供应商的同一模型；未记录供应商的早期消息只比模型）的 assistant 消息
// 保留思考块并映射回 ProviderID；异模型消息剥离思考块并沿用 Ocellus id，关联结果随调用 id 同步映射。ledger 片段仅记账，不出站；
// 调用入参的重复键按后者合并。
func forModel(msgs []Message, to Profile) []Message {
	out := cloneMessages(msgs)
	mapped := map[string]string{} // Ocellus id -> 出站 id
	for mi := range out {
		m := &out[mi]
		same := m.Role == "assistant" && m.Meta != nil && m.Meta.Model == to.Model &&
			(m.Meta.Provider == 0 || m.Meta.Provider == to.Provider)
		if m.Role == "assistant" && !same {
			m.Parts = slices.DeleteFunc(m.Parts, func(p Part) bool { return p.Type == "thinking" || p.Type == "redacted_thinking" })
		}
		m.Parts = slices.DeleteFunc(m.Parts, func(p Part) bool { return p.Type == "ledger" })
		for pi := range m.Parts {
			p := &m.Parts[pi]
			switch {
			case p.Type == "tool_call":
				p.Input = uniqueKeys(p.Input)
				if same && p.ProviderID != "" {
					mapped[p.ToolUseID] = p.ProviderID
					p.ToolUseID = p.ProviderID
				}
				p.ProviderID = ""
			case p.ToolUseID != "":
				if id, ok := mapped[p.ToolUseID]; ok {
					p.ToolUseID = id
				}
			}
		}
	}
	return out
}

// newToolUseID 生成符合供应商字符集要求（字母、数字、下划线、连字符）的调用 id。
func newToolUseID() string {
	var b [9]byte
	_, _ = rand.Read(b[:])
	return "toolu_ocellus_" + hex.EncodeToString(b[:])
}

// maybeCompact 在调用模型前检查上下文阈值，达标且 PreCompact 放行时执行自动压缩；
// 上次压缩后尚无助手回复时不压（如刚做完超窗压缩），免得只把摘要再压一遍。
func (l *loop) maybeCompact(ctx context.Context) error {
	if !slices.ContainsFunc(l.msgs, func(m Message) bool { return m.Role == "assistant" }) ||
		ContextTokens(l.spec, l.msgs) < autoThreshold(l.spec.Profile) {
		return nil
	}
	if l.spec.Hooks.PreCompact(ctx) != "" {
		return nil
	}
	return l.compact(ctx, "", true)
}

// ErrNothingToCompact 表示上次压缩后无新助手回复。
var ErrNothingToCompact = errors.New("no conversation to compact")

// Compact 执行手动压缩（/compact），不计入轮次；instructions 指定摘要保留重点。
func Compact(ctx context.Context, spec Spec, instructions string) error {
	l := &loop{spec: spec, seq: spec.StartSeq, tools: map[string]*Tool{}}
	l.msgs = sinceCompaction(cloneMessages(spec.History))
	if !slices.ContainsFunc(l.msgs, func(m Message) bool { return m.Role == "assistant" }) {
		return ErrNothingToCompact
	}
	if reason := l.spec.Hooks.PreCompact(ctx); reason != "" {
		return fmt.Errorf("compaction blocked by a hook: %s", reason)
	}
	return l.compact(ctx, instructions, false)
}

// compact 生成摘要并落库，随后触发 PostCompact 与 AfterCompact。
func (l *loop) compact(ctx context.Context, instructions string, auto bool) error {
	summary, err := l.summarize(ctx, instructions)
	if err != nil {
		return fmt.Errorf("compact the context: %w", err)
	}
	if summary == "" {
		return errors.New("compact the context: the summary is empty")
	}
	l.msgs = instructionMessages(l.msgs) // 保留摘要前的 system/developer 指令（见 sinceCompaction）
	if err := l.saveWith(l.spec.OnCompact, Message{Role: "user", Parts: []Part{{Type: "compaction", Summary: summary, Auto: auto}}}); err != nil {
		return err
	}
	l.spec.Hooks.PostCompact(ctx, summary)
	if parts := l.spec.AfterCompact(); len(parts) > 0 {
		return l.save(Message{Role: "user", Kind: KindSynthetic, Parts: parts})
	}
	return nil
}

// summaryRequest 构造摘要请求；shrink 为 true 时省略媒体、截断工具结果，并只申请预留的输出（见 outputReserve），以应对摘要超窗：
// 供应商刚拒绝过，说明本地估算的剩余空间不可信。
func (l *loop) summaryRequest(instructions string, shrink bool) Request {
	prompt := compactionPrompt
	if instructions = strings.TrimSpace(instructions); instructions != "" {
		prompt += "\n\nThe user's requirements for this summary (follow them): " + instructions
	}
	msgs := l.requestMessages()
	if shrink {
		msgs = shrinkForSummary(msgs)
	}
	req := l.request(append(msgs, Message{Role: "user", Parts: []Part{{Type: "text", Text: prompt}}}))
	if shrink && req.Profile.MaxOutput > 0 {
		req.MaxOutput = outputReserve(req.Profile)
	}
	return req
}

// summaryToolOutput 为摘要超窗重试时的工具结果截断字符数。
const summaryToolOutput = 2000

func shrinkForSummary(msgs []Message) []Message {
	for mi := range msgs {
		for pi := range msgs[mi].Parts {
			p := &msgs[mi].Parts[pi]
			if p.Type == "tool_result" {
				p.Output = clip.Runes(p.Output, summaryToolOutput)
			}
			if len(p.Media) > 0 {
				media := make([]Media, len(p.Media))
				for k, m := range p.Media {
					media[k] = Media{Path: m.Path, MediaType: m.MediaType, Pages: m.Pages, Note: "left out of the summary request"}
				}
				p.Media = media
			}
		}
	}
	return msgs
}

func (l *loop) summarize(ctx context.Context, instructions string) (string, error) {
	reply, err := l.streamSummary(ctx, func() Request { return l.summaryRequest(instructions, false) })
	if ctx.Err() == nil && (err == nil && reply.Stop == StopContextWindow || err != nil && contextOverflow(err)) {
		// 摘要请求超窗时降载媒体与工具结果重试一次。
		reply, err = l.streamSummary(ctx, func() Request { return l.summaryRequest(instructions, true) })
	}
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(l.textOf(reply.Parts))
	if s := between(text, "<summary>", "</summary>"); s != "" {
		return s, nil
	}
	return text, nil
}

func (l *loop) streamSummary(ctx context.Context, build func() Request) (Reply, error) {
	reply, err := l.stream(ctx, "compaction", build, func(Event) error { return nil })
	if err != nil {
		return Reply{}, err
	}
	if reply.Usage != (Usage{}) {
		l.spec.OnUsage("compaction", reply.Usage)
	}
	return reply, nil
}

// decide 对批内工具调用执行前置检查（存在性，入参合法性与 schema 校验，取消状态）；PreToolUse 延迟到单项执行前触发。
func (l *loop) decide(ctx context.Context, calls []ToolCall) []BatchCall {
	batch := make([]BatchCall, len(calls))
	for i, c := range calls {
		bc := BatchCall{Call: c, Decision: DecisionAllow}
		switch {
		case l.tools[c.Name] == nil:
			bc.Decision, bc.Reason = DecisionDeny, "No such tool: "+c.Name
		case l.badInput[c.ID] != "":
			// 非法入参归为工具错误（CallError），跳过 PreToolUse。
			bc.Result = &ToolResult{Output: l.badInput[c.ID], IsError: true}
		case ctx.Err() != nil:
			r := interrupted()
			bc.Decision, bc.Reason, bc.Result = DecisionDeny, r.Output, &r
		default:
			if problem := l.inputProblem(c); problem != "" {
				// schema 校验失败归为 CallError，跳过 PreToolUse。
				bc.Result = &ToolResult{Output: problem, IsError: true}
			}
		}
		batch[i] = bc
	}
	return batch
}

// preToolUse 在单项执行前触发 PreToolUse，处理停止，拒绝，入参改写与上下文追加。
func (l *loop) preToolUse(ctx context.Context, bc *BatchCall) bool {
	d := l.spec.Hooks.PreToolUse(ctx, bc.Call)
	if d.Stop != "" {
		l.stopByHook(d.Stop)
		if d.Decision != DecisionDeny {
			d.Decision, d.Reason = DecisionDeny, "A hook stopped the round before this call ran: "+d.Stop
		}
	}
	if d.Decision == DecisionDeny {
		bc.Decision, bc.Reason = DecisionDeny, d.Reason
		out := cmp.Or(strings.TrimSpace(d.Reason), "This tool call was denied.")
		if d.Context != "" {
			out += "\n\n" + d.Context
		}
		bc.Result = &ToolResult{Output: out, IsError: true}
		return false
	}
	if len(d.UpdatedInput) > 0 {
		bc.Call.Input = d.UpdatedInput
	}
	bc.Feedback = d.Context
	return true
}

// stopByHook 记录首个 hook 停止原因。
func (l *loop) stopByHook(reason string) {
	l.stopMu.Lock()
	defer l.stopMu.Unlock()
	if l.hookStop == "" {
		l.hookStop = reason
	}
}

func (l *loop) takeHookStop() string {
	l.stopMu.Lock()
	defer l.stopMu.Unlock()
	reason := l.hookStop
	l.hookStop = ""
	return reason
}

// continueBatch 执行批内未决项（Resume 跳过已有 Result 项）；存在待定项时挂起整批，全部就绪后落库并触发 PostToolBatch。
func (l *loop) continueBatch(ctx context.Context, batch []BatchCall) (Result, bool) {
	l.executeAll(ctx, batch)
	pending := slices.ContainsFunc(batch, func(b BatchCall) bool { return b.Result == nil })
	if pending && shutdown(ctx) {
		// 进程关闭时不挂起，仅落库已完成项，避免重启后重复执行。
		return l.persistFinished(ctx, batch), true
	}
	if pending {
		return Result{End: EndSuspended, Batch: batch}, true
	}
	return l.finishBatch(ctx, batch)
}

// persistFinished 在进程关闭时落库批内已完成的非中断结果，并以 EndShutdown 结束。
func (l *loop) persistFinished(ctx context.Context, batch []BatchCall) Result {
	var parts []Part
	var done []BatchCall
	for _, b := range batch {
		if b.Result != nil && !b.Result.Interrupted {
			parts = append(parts, ResultPart(b.Call.ID, *b.Result))
			done = append(done, b)
		}
	}
	if len(parts) > 0 {
		parts = append(parts, AttachParts(done)...)
		if err := l.save(Message{Role: "user", Parts: parts}); err != nil {
			return l.end(ctx, EndAPIError, err)
		}
		l.recordCalls(done)
	}
	return l.end(ctx, EndShutdown, nil)
}

func anyInterrupted(batch []BatchCall) bool {
	for _, b := range batch {
		if b.Result != nil && b.Result.Interrupted {
			return true
		}
	}
	return false
}

// finishBatch 落库整批工具结果与附着内容并触发 PostToolBatch。
func (l *loop) finishBatch(ctx context.Context, batch []BatchCall) (Result, bool) {
	if shutdown(ctx) && anyInterrupted(batch) {
		// 进程关闭时不写中断结果也不触发 PostToolBatch，仅落库已完成项，未完成调用留待重启恢复。
		return l.persistFinished(ctx, batch), true
	}
	parts := make([]Part, 0, len(batch)+1)
	for _, b := range batch {
		parts = append(parts, ResultPart(b.Call.ID, *b.Result))
	}
	parts = append(parts, AttachParts(batch)...)
	stop := l.takeHookStop()
	if ctx.Err() == nil {
		out := l.spec.Hooks.PostToolBatch(ctx, batch)
		stop = cmp.Or(stop, strings.TrimSpace(out.Stop))
		if len(out.Context) > 0 {
			parts = append(parts, Part{Type: "text", Text: strings.Join(out.Context, "\n")})
		}
	}
	if err := l.save(Message{Role: "user", Parts: parts}); err != nil {
		return l.end(ctx, EndAPIError, err), true
	}
	l.recordCalls(batch)
	if ctx.Err() != nil {
		return l.end(ctx, l.classify(ctx), nil), true
	}
	if stop != "" {
		return l.end(ctx, EndHookStop, errors.New(stop)), true
	}
	if slices.ContainsFunc(batch, func(b BatchCall) bool { return b.Result.EndRound }) {
		l.spec.OnEnd(context.WithoutCancel(ctx), End{Reason: EndNatural, Final: true})
		return l.finish(EndNatural, nil), true
	}
	return Result{}, false
}

// AttachParts 提取批内各调用的附着文本（ToolResult.Attach），排在工具结果之后。
func AttachParts(batch []BatchCall) []Part {
	var out []Part
	for _, b := range batch {
		if r := b.Outcome(); r != nil && r.Attach != "" {
			out = append(out, Part{Type: "text", Text: r.Attach, ToolUseID: b.Call.ID})
		}
	}
	return out
}

// executeAll 按批执行未解决项，连续可并发项同组并行；跳过 Result/Waiting 项，Arrived 项仅执行 settle。
func (l *loop) executeAll(ctx context.Context, batch []BatchCall) {
	for i := 0; i < len(batch); {
		j := i
		if l.concurrent(batch[i]) {
			for j+1 < len(batch) && l.concurrent(batch[j+1]) {
				j++
			}
		}
		// 传递当前组之前已完成项，供同批后续调用读取 SeenEarlier。
		gctx := withEarlier(ctx, batch[:i])
		if j == i {
			l.execute(gctx, &batch[i])
		} else {
			var wg sync.WaitGroup
			for k := i; k <= j; k++ {
				wg.Go(func() { l.execute(gctx, &batch[k]) })
			}
			wg.Wait()
		}
		i = j + 1
	}
}

func (l *loop) concurrent(b BatchCall) bool {
	if b.Result != nil || b.Arrived != nil || b.Waiting != nil || b.Decision != DecisionAllow {
		return false
	}
	t := l.tools[b.Call.Name]
	return t != nil && t.Concurrent
}

// execute 处理批内单项：跳过 Result/Waiting 项，Arrived 项直接 settle，其余依次执行 PreToolUse，工具调用与 settle。
func (l *loop) execute(ctx context.Context, bc *BatchCall) {
	if bc.Result != nil || bc.Waiting != nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			bc.Result = &ToolResult{Output: fmt.Sprintf("Tool %s failed internally: %v", bc.Call.Name, r), IsError: true}
		}
	}()
	if bc.Arrived != nil {
		l.settle(ctx, bc, *bc.Arrived)
		return
	}
	if bc.Decision == DecisionDeny {
		bc.Result = &ToolResult{Output: cmp.Or(strings.TrimSpace(bc.Reason), "This tool call was denied."), IsError: true}
		return
	}
	if ctx.Err() != nil {
		r := interrupted()
		bc.Result = &r
		return
	}
	tool := l.tools[bc.Call.Name]
	if tool == nil {
		bc.Result = &ToolResult{Output: "No such tool: " + bc.Call.Name, IsError: true}
		return
	}
	if !l.preToolUse(ctx, bc) {
		return
	}
	if ctx.Err() != nil {
		// PreToolUse 期间取消时跳过工具执行并记为中断。
		r := interrupted()
		bc.Result = &r
		return
	}
	bc.StartedAt = time.Now()
	res := l.runTool(WithToolUseID(ctx, bc.Call.ID), tool, bc.Call)
	if res.Pending != nil {
		// 挂起等待外部结果，不写消息并由调用方持久化等待点。
		bc.Waiting = res.Pending
		return
	}
	l.settle(ctx, bc, res)
}

// settle 执行工具拿到结果后的收尾流程：PostToolUse、输出截断、空输出兜底与反馈追加（同步与 Arrived 结果共用）。
func (l *loop) settle(ctx context.Context, bc *BatchCall, res ToolResult) {
	feedback := bc.Feedback
	if ctx.Err() == nil {
		out := l.spec.Hooks.PostToolUse(ctx, bc.Call, res)
		if out.UpdatedOutput != nil {
			res.Output = *out.UpdatedOutput
		}
		if out.Feedback != "" {
			feedback = strings.TrimSpace(feedback + "\n\n" + out.Feedback)
		}
		if out.Origin != nil {
			res.Origin = out.Origin
		}
		if out.Stop != "" {
			l.stopByHook(out.Stop)
		}
	}
	// 先截断工具输出再追加 hook 反馈，避免反馈被截断；空输出替换为占位说明以兼容供应商要求。
	res.Output = clipOutput(res.Output, l.spec.MaxToolOutput)
	if strings.TrimSpace(res.Output) == "" {
		res.Output = fmt.Sprintf("(%s completed with no output)", bc.Call.Name)
	}
	if feedback != "" {
		res.Output += "\n\n" + feedback
	}
	bc.Arrived = nil
	bc.Result = &res
	if !bc.StartedAt.IsZero() {
		bc.Ms = time.Since(bc.StartedAt).Milliseconds()
	}
}

func (l *loop) recordCalls(batch []BatchCall) {
	if l.spec.OnToolCalls == nil || len(batch) == 0 {
		return
	}
	out := make([]CallRecord, len(batch))
	for i, b := range batch {
		out[i] = CallRecord{Call: b.Call, Outcome: l.outcome(b), Ms: b.Ms, Executed: !b.StartedAt.IsZero(), Result: *b.Result}
	}
	l.spec.OnToolCalls(out)
}

// outcome 归类已完成调用（先判工具不存在，再判 hook 拒绝）。
func (l *loop) outcome(b BatchCall) CallOutcome {
	switch {
	case b.Result.Interrupted:
		return CallInterrupted
	case b.Decision == DecisionDeny && l.tools[b.Call.Name] == nil:
		return CallUnknown
	case b.Decision == DecisionDeny:
		return CallDenied
	case b.Result.TimedOut:
		return CallTimeout
	case b.Result.IsError:
		return CallError
	}
	return CallOK
}

// runTool 按工具超时执行调用（deadline.Run），超时即返回超时结果，迟到返回丢弃并告警。
func (l *loop) runTool(ctx context.Context, t *Tool, call ToolCall) ToolResult {
	d := t.Timeout
	if d <= 0 {
		d = l.spec.Limits.DefaultToolTimeout
	}
	if d > l.spec.Limits.MaxToolTimeout {
		d = l.spec.Limits.MaxToolTimeout
	}
	var tctx context.Context
	var cancel context.CancelFunc
	if t.NoTimeout {
		tctx, cancel = context.WithCancel(ctx)
	} else {
		tctx, cancel = context.WithTimeout(ctx, d)
	}
	defer cancel()
	// 按工具返回时刻判定结局：截止前返回即采纳完整结果，避免读取间隙的取消丢弃已完成结果。
	type returned struct {
		res         ToolResult
		inTime      bool // 工具超时与本轮均未取消
		roundActive bool // 本轮未取消
	}
	r, err := deadline.Run(tctx, func() (returned, error) {
		res := t.Call(tctx, call.Input)
		return returned{res, tctx.Err() == nil, ctx.Err() == nil}, nil
	}, func(returned, error) {
		slog.Warn("tool returned after its deadline, result dropped; it ignores ctx", "tool", t.Name)
	})
	timedOut := ToolResult{Output: fmt.Sprintf("Tool %s timed out (%s) and was cancelled.", t.Name, d), IsError: true, TimedOut: true}
	switch {
	case errors.Is(err, deadline.ErrExpired):
		if ctx.Err() != nil {
			return interrupted()
		}
		return timedOut
	case err != nil:
		return ToolResult{Output: fmt.Sprintf("Tool %s failed internally: %v", t.Name, err), IsError: true}
	case r.inTime:
		return r.res
	case !r.roundActive:
		return interrupted()
	}
	return timedOut
}

func (l *loop) textOf(parts []Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

func toolCalls(parts []Part) []ToolCall {
	var out []ToolCall
	for _, p := range parts {
		if p.Type == "tool_call" {
			out = append(out, ToolCall{ID: p.ToolUseID, Name: p.Name, Input: p.Input})
		}
	}
	return out
}

func between(s, start, end string) string {
	_, after, opened := strings.Cut(s, start)
	in, _, closed := strings.Cut(after, end)
	if !opened || !closed {
		return ""
	}
	return strings.TrimSpace(in)
}

const invalidInputEcho = 2000 // 非法 JSON 报错回显上限（字节）

// inputProblem 按工具 schema 校验入参（PreToolUse 前执行）；schema 编译失败时记日志并跳过校验。
func (l *loop) inputProblem(c ToolCall) string {
	t := l.tools[c.Name]
	s, ok := l.schemas[c.Name]
	if !ok {
		var err error
		if s, err = CompileInputSchema(t.Schema); err != nil {
			slog.Warn("compile the tool input schema; calls are not checked", "tool", t.Name, "err", err)
		}
		if l.schemas == nil {
			l.schemas = map[string]*InputSchema{}
		}
		l.schemas[c.Name] = s
	}
	if ie, ok := errors.AsType[*InputError](s.Check(c.Input)); ok {
		return ie.Message(t.Name)
	}
	return ""
}
