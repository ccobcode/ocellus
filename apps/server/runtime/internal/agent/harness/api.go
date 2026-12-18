package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type CreateParams struct {
	// WorkspaceID 与 Role 均为必填.
	WorkspaceID int64
	Role        string
	Title       string
	// TitleManual 与非空 Title 同时提供时固定标题, 跳过轮末自动重命名.
	TitleManual bool
	// Input 非空时作为首条输入; Kind 与 Sender 语义同 SendParams.
	Input  string
	Kind   string
	Sender string
	// Screen 随首条输入附带 (语义同 SendParams.Screen), 无 Input 时禁止传入.
	Screen string
	// Model, Thinking, Effort 为新会话初始覆盖值 (等价于创建后调用 SetModel 等), 空串跟随 Role 声明或全局默认.
	Model    string
	Thinking string
	Effort   string
	// Internal 建内部会话 (见 session.Session.Internal).
	Internal bool
	// OnCreate 在建会话事务内调用, 用于将外部归属记录与会话原子落库.
	OnCreate func(ctx context.Context, tx *store.Store, s *session.Session) error
	// Alone 为 true 时, 工作空间存在同 Role 的未停止顶层会话则返回 ErrRoleRunning.
	Alone bool
}

// OnEnqueue 在输入入队事务内调用 (入队前), 用于原子写入关联记录或返回错误拒绝投递.
type OnEnqueue = func(ctx context.Context, tx *store.Store) error

type SendParams struct {
	Text string
	// Attachments 为附带文件路径 (上限 MaxAttachments), 送达时经 checkAttachments 校验去重并将图片与 PDF 冻结为快照.
	Attachments []string
	// Kind 缺省为 session.InputUser; session.InputExternal 须提供 Sender; 触发类 (InputReplay, InputContinue) 仅允许 user role 且无附件, 跳过 UserPromptSubmit.
	Kind string
	// Role 缺省为 user; system 与 developer 为模型指令, 仅含纯文本, 跳过 UserPromptSubmit 及 /Skill, /loop 展开.
	Role string
	// Sender 为投递方标识; InputExternal 必填, 作为不透明来源标记供控制台识别.
	Sender string
	// NextRound 为 true 时等待当前轮结束后取走; 缺省在下次调模型前插入当前轮.
	NextRound bool
	// Screen 为用户输入附带的控制台视图状态 (上限 MaxScreenBytes 字节); 仅 user 输入允许携带, 否则返回 ErrBadScreen.
	Screen    string
	OnEnqueue OnEnqueue
}

// ErrBadRole 表示输入 role 非法, 或指令/触发类输入携带不允许的字段.
var ErrBadRole = errors.New("invalid input role")

const MaxScreenBytes = 4000

var ErrBadScreen = errors.New("invalid screen on the input")

func checkScreen(kind, role, screen string) (string, error) {
	screen = strings.TrimSpace(screen)
	switch {
	case screen == "":
	case (kind != "" && kind != session.InputUser) || instruction(role):
		return "", fmt.Errorf("%w: only a user's input can carry a screen", ErrBadScreen)
	case len(screen) > MaxScreenBytes || !utf8.ValidString(screen):
		return "", fmt.Errorf("%w: a screen is text of at most %d bytes", ErrBadScreen, MaxScreenBytes)
	}
	return screen, nil
}

func instruction(role string) bool { return role == "system" || role == "developer" }

// trigger 报告输入是否为触发类 (仅唤醒新一轮, 自身不发给模型).
func trigger(kind string) bool { return kind == session.InputReplay || kind == session.InputContinue }

var ErrNoSender = errors.New("an external input needs a sender")

// sendKind 规整输入种类: 保留 InputExternal (要求非空 Sender) 与触发类, 其余归为 InputUser.
func sendKind(kind, sender string) (string, error) {
	switch {
	case kind == session.InputExternal && strings.TrimSpace(sender) == "":
		return "", ErrNoSender
	case kind == session.InputExternal || trigger(kind):
		return kind, nil
	}
	return session.InputUser, nil
}

const MaxAttachments = 10

var ErrBadAttachment = errors.New("invalid attachment")

// CreateSession 创建顶层会话; 未提供 Input 时初始状态为 Stopped.
func (h *Harness) CreateSession(ctx context.Context, p CreateParams) (*session.Session, error) {
	if h.isClosed() {
		return nil, ErrClosed
	}
	if p.WorkspaceID <= 0 {
		return nil, ErrNoWorkspace
	}
	r, ok := h.catalog.Role(p.Role)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoSuchRole, p.Role)
	}
	kind, err := sendKind(p.Kind, p.Sender)
	if err != nil {
		return nil, err
	}
	if trigger(kind) {
		return nil, fmt.Errorf("%w: the first input is the user's or an external one", ErrBadRole)
	}
	screen, err := checkScreen(kind, "", p.Screen)
	if err != nil {
		return nil, err
	}
	if screen != "" && p.Input == "" {
		return nil, fmt.Errorf("%w: a screen comes with the first input; without an input there is no screen", ErrBadScreen)
	}
	ss := &session.Session{
		WorkspaceID: p.WorkspaceID, Role: r.Name,
		Title:       cmp.Or(strings.TrimSpace(p.Title), titleOf("", h.readableMentions(p.WorkspaceID, p.Input))),
		TitleManual: p.TitleManual && strings.TrimSpace(p.Title) != "",
		Status:      session.Stopped,
		Model:       p.Model, Thinking: p.Thinking, Effort: p.Effort, Internal: p.Internal,
	}
	// 单事务写入会话, OnCreate 归属, SessionStart 事件与首条输入; SessionStart hook 延迟至首轮启动前触发 (见 unit.startContext).
	var first *session.Input
	err = h.st.InTx(ctx, func(tx *store.Tx) error {
		if p.Alone {
			n, err := tx.CountSessions(ctx, store.ListFilter{WorkspaceID: p.WorkspaceID, TopLevel: true, Role: r.Name,
				Statuses: []session.Status{session.Running, session.Idle}})
			if err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("%w: %s in workspace %d", ErrRoleRunning, r.Name, p.WorkspaceID)
			}
		}
		if err := tx.CreateSession(ctx, ss); err != nil {
			return err
		}
		if p.OnCreate != nil {
			if err := p.OnCreate(ctx, tx.Store, ss); err != nil {
				return err
			}
		}
		hi := h.hookInput(ss, hook.SessionStart)
		hi.Source = "startup"
		if err := h.appendLifecycle(ctx, tx.Store, hi); err != nil {
			return err
		}
		if p.Input == "" {
			return nil
		}
		first = &session.Input{SessionID: ss.ID, Kind: kind, Text: p.Input, Sender: p.Sender, Screen: screen}
		return tx.EnqueueInput(ctx, first)
	})
	if err != nil {
		return nil, err
	}
	if first != nil {
		ss.Status = session.Running // 与 EnqueueInput 事务内状态同步
		h.wake(ss.ID)
	}
	return ss, nil
}

// Send 向顶层或子会话投递输入; 只读或停止中的会话拒收. 用户直接与子会话对话时, 待交付结果在子会话停止时随对话影响一并交付父会话 (见 deliverTx).
func (h *Harness) Send(ctx context.Context, id int64, p SendParams) error {
	if h.isClosed() {
		return ErrClosed
	}
	if strings.TrimSpace(p.Text) == "" && len(p.Attachments) == 0 && !trigger(p.Kind) {
		return ErrEmptyInput
	}
	switch {
	case p.Role != "" && p.Role != "user" && !instruction(p.Role):
		return fmt.Errorf("%w: %q", ErrBadRole, p.Role)
	case instruction(p.Role) && len(p.Attachments) > 0:
		return fmt.Errorf("%w: a %s message cannot carry attachments", ErrBadRole, p.Role)
	case instruction(p.Role) && strings.TrimSpace(p.Text) == "":
		return ErrEmptyInput
	case trigger(p.Kind) && (instruction(p.Role) || len(p.Attachments) > 0):
		return fmt.Errorf("%w: a trigger input is text only, with role user and no attachments", ErrBadRole)
	}
	screen, err := checkScreen(p.Kind, p.Role, p.Screen)
	if err != nil {
		return err
	}
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return err
	}
	attachments, err := h.checkAttachments(ctx, s, p.Attachments)
	if err != nil {
		return err
	}
	if _, ok := h.catalog.Role(s.Role); !ok {
		return fmt.Errorf("%w: Role %q", ErrRoleGone, s.Role)
	}
	if s.ReadOnlyReason != "" {
		return fmt.Errorf("%w: %s", ErrReadOnly, s.ReadOnlyReason)
	}
	kind, err := sendKind(p.Kind, p.Sender)
	if err != nil {
		return err
	}
	res, err := h.st.EnqueueInputActiveWith(ctx, &session.Input{
		SessionID: id, Kind: kind, Role: p.Role, Text: p.Text, Sender: p.Sender, Attachments: attachments, NextRound: p.NextRound, Screen: screen,
	}, p.OnEnqueue)
	if err != nil {
		return err
	}
	switch res {
	case store.RefusedStopping:
		return ErrStopping
	case store.RefusedReadOnly:
		return h.readOnlyErr(ctx, id)
	}
	h.wake(id)
	return nil
}

// Compact 触发手动上下文压缩 (/compact), 独立于轮执行 (trigger=manual); 会话忙碌时返回 ErrBusy.
func (h *Harness) Compact(ctx context.Context, id int64, instructions string) error {
	if h.isClosed() {
		return ErrClosed
	}
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return err
	}
	if _, ok := h.catalog.Role(s.Role); !ok {
		return fmt.Errorf("%w: Role %q", ErrRoleGone, s.Role)
	}
	res, err := h.st.EnqueueWhenIdle(ctx, &session.Input{SessionID: id, Kind: session.InputCompact, Text: strings.TrimSpace(instructions), Sender: "api"})
	if err != nil {
		return err
	}
	switch res {
	case store.RefusedBusy:
		return ErrBusy
	case store.RefusedStopping:
		return ErrStopping
	case store.RefusedReadOnly:
		return h.readOnlyErr(ctx, id)
	}
	h.wake(id)
	return nil
}

// ErrNotRetryable 表示会话运行中或最近一轮未失败 (不在 store.FailedEndReasons 中).
var ErrNotRetryable = errors.New("no round to retry")

// Retry 开启新轮从落库历史续跑最近失败的轮次 (仅在历史记 kindRetry 标记, 不发给模型). 在入队事务内原子校验空闲与失败结束原因, 通过后调用 onEnqueue.
func (h *Harness) Retry(ctx context.Context, id int64, onEnqueue OnEnqueue) error {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return err
	}
	// 标记只带失败原文 (控制台以词表标题 "重试这一轮" 展示它); 没有错误原文时为空.
	text := ""
	if s.ErroredAt != nil {
		text = s.Error
	}
	return h.Send(ctx, id, SendParams{
		Text: text, Kind: session.InputReplay, Sender: "api",
		OnEnqueue: func(ctx context.Context, tx *store.Store) error {
			cur, err := tx.Session(ctx, id)
			if err != nil {
				return err
			}
			switch {
			case cur.Status == session.Running:
				return fmt.Errorf("%w: the session is running", ErrNotRetryable)
			case !store.FailedEnd(cur.EndReason):
				return fmt.Errorf("%w: the last round did not fail (end reason %q)", ErrNotRetryable, cur.EndReason)
			}
			if onEnqueue != nil {
				return onEnqueue(ctx, tx)
			}
			return nil
		},
	})
}

func (h *Harness) readOnlyErr(ctx context.Context, id int64) error {
	if reason, err := h.st.ReadOnlyReason(ctx, id); err == nil && reason != "" {
		return fmt.Errorf("%w: %s", ErrReadOnly, reason)
	}
	return ErrReadOnly
}

// Delete 彻底删除顶层会话及整棵子树: 持久化移除标记, 停止子树后持子树锁执行 DeleteIfIdle 并触发 OnDelete 事务副作用, 提交后释放无引用检查点快照.
// 遇忙碌或并发冲突由 once 退避重试至完成, 进程重启后按标记续做; ctx 仅控制等待.
func (h *Harness) Delete(ctx context.Context, id int64) error {
	c, err := h.startDelete(ctx, id)
	if err != nil {
		return err
	}
	return c.wait(ctx)
}

func (h *Harness) startDelete(ctx context.Context, id int64) (*command, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.ParentSessionID != nil {
		return nil, ErrNotTopLevel
	}
	return h.once(commandKey{opDelete, id}, &command{}, func(*command) bool { return true }, h.stopThen(id, store.RemovalDelete, func() error {
		desc, err := h.st.Descendants(background(), id)
		if err != nil {
			return err
		}
		var also func(tx *store.Tx, workspaceID int64, ids []int64) error
		if h.onDelete != nil {
			also = func(tx *store.Tx, workspaceID int64, ids []int64) error {
				return h.onDelete(background(), tx.Store, workspaceID, ids)
			}
		}
		workspaceID, err := h.st.DeleteIfIdle(background(), id, also)
		if err != nil {
			return err
		}
		if h.checkpts != nil {
			h.checkpts.Release(workspaceID)
		}
		h.cancelDeadline(id)
		for _, d := range desc {
			h.cancelDeadline(d.ID)
		}
		h.purgeShellOutputs(s.WorkspaceID) // 回收已删会话的 shell 输出文件
		return nil
	}))
}

// stopThen 为删除与移入回收站的单次尝试: 先持久化 removal 标记并停止子树, 再执行 op (由 op 在子树全停后原子清理标记); 遇 ErrBusy 由 once 退避重试.
func (h *Harness) stopThen(id int64, removal string, op func() error) func(*command, int) error {
	return func(*command, int) error {
		if err := h.st.MarkRemoval(background(), id, removal); err != nil {
			return err
		}
		if err := h.stop(background(), id, loop.EndStop); err != nil {
			return err
		}
		return op()
	}
}

func (h *Harness) Session(ctx context.Context, id int64) (*session.Session, error) {
	return h.st.Session(ctx, id)
}

// SessionsByID 按 id 批量读取会话 (含回收站), 忽略不存在的 id.
func (h *Harness) SessionsByID(ctx context.Context, ids []int64) (map[int64]*session.Session, error) {
	return h.st.SessionsByID(ctx, ids)
}

func (h *Harness) Sessions(ctx context.Context, f store.ListFilter) ([]*session.Session, error) {
	return h.st.Sessions(ctx, f)
}

// SearchSessions 按 f.Query 搜索会话, 同时返回各会话最近一条正文命中消息 (仅标题命中时无条目).
func (h *Harness) SearchSessions(ctx context.Context, f store.ListFilter) ([]*session.Session, map[int64]MessageMatch, error) {
	return h.st.SearchSessions(ctx, f)
}

func (h *Harness) SearchMessages(ctx context.Context, id int64, query string, limit int) ([]MessageMatch, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.SearchMessages(ctx, id, query, limit)
}

func (h *Harness) SessionWorkspaces(ctx context.Context) ([]int64, error) {
	return h.st.SessionWorkspaceIDs(ctx)
}

// CountSessions 返回满足条件的会话总数 (忽略 Limit 与 Offset).
func (h *Harness) CountSessions(ctx context.Context, f store.ListFilter) (int, error) {
	return h.st.CountSessions(ctx, f)
}

func (h *Harness) SessionCounts(ctx context.Context, f store.ListFilter) (map[int64]int, error) {
	return h.st.SessionCounts(ctx, f)
}

func (h *Harness) History(ctx context.Context, id int64, after, limit int) ([]session.Message, error) {
	return h.st.Messages(ctx, id, after, limit)
}

// CancelInput 作废尚未取走的排队输入; 已被取走时返回 false.
func (h *Harness) CancelInput(ctx context.Context, sessionID, inputID int64) (bool, error) {
	if _, err := h.st.Session(ctx, sessionID); err != nil {
		return false, err
	}
	return h.st.CancelInput(ctx, sessionID, inputID)
}

// CutInInput 将指定 NextRound 输入提升为插队 (下次调模型前取走); 已被取走, 作废或非 NextRound 时返回 false.
func (h *Harness) CutInInput(ctx context.Context, sessionID, inputID int64) (bool, error) {
	if _, err := h.st.Session(ctx, sessionID); err != nil {
		return false, err
	}
	cut, err := h.st.CutInInput(ctx, sessionID, inputID)
	if err != nil || !cut {
		return false, err
	}
	h.wake(sessionID)
	return true, nil
}

// CutInInputs 将会话全部未处理的 NextRound 输入提升为插队, 返回修改条数.
func (h *Harness) CutInInputs(ctx context.Context, sessionID int64) (int64, error) {
	if _, err := h.st.Session(ctx, sessionID); err != nil {
		return 0, err
	}
	n, err := h.st.CutInInputs(ctx, sessionID)
	if err == nil && n > 0 {
		h.wake(sessionID)
	}
	return n, err
}

func (h *Harness) Steps(ctx context.Context, id int64) ([]*session.Step, error) {
	return h.st.Steps(ctx, id)
}

// Rounds 列出会话第 from 至 to 轮记录 (闭区间, to 为 0 表示无上限).
func (h *Harness) Rounds(ctx context.Context, id int64, from, to int) ([]session.Round, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.Rounds(ctx, id, from, to)
}

func (h *Harness) MessageTurns(ctx context.Context, id int64) ([]MessageTurn, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.MessageTurns(ctx, id)
}
