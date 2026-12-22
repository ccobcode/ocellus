package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// lastEndReason 查询会话最近已结束轮的结束原因 (无已结束轮时为 NULL).
const lastEndReason = `(SELECT r.end_reason FROM agent_rounds r WHERE r.session_id = agent_sessions.id AND r.ended_at IS NOT NULL ORDER BY r.round DESC LIMIT 1)`

const sessionCols = `id, workspace_id, root_session_id, parent_session_id, parent_tool_use_id, depth, role, model, thinking, effort, title, status,
 phase, round, stop_kind, stop_reason, deadline_at, batch, read_only_reason, archived_at, user_input_at, created_at, updated_at,
 error, error_model, errored_at, deleted_at, title_manual, title_seq, internal, ` + lastEndReason

// TrashRetention 为回收站会话保留时长, 期满后由后台清理任务彻底删除.
const TrashRetention = 7 * 24 * time.Hour

func scanSession(r interface{ Scan(...any) error }) (*session.Session, error) {
	var s session.Session
	var batch []byte
	var errMsg, errModel string
	var erroredAt *time.Time
	var endReason *string
	if err := r.Scan(&s.ID, &s.WorkspaceID, &s.RootSessionID, &s.ParentSessionID, &s.ParentToolUseID, &s.Depth,
		&s.Role, &s.Model, &s.Thinking, &s.Effort, &s.Title, &s.Status, &s.Phase, &s.Round, &s.StopKind, &s.StopReason,
		&s.DeadlineAt, &batch, &s.ReadOnlyReason, &s.ArchivedAt, &s.UserInputAt, &s.CreatedAt, &s.UpdatedAt,
		&errMsg, &errModel, &erroredAt, &s.DeletedAt, &s.TitleManual, &s.TitleSeq, &s.Internal, &endReason); err != nil {
		return nil, NotFound(err)
	}
	s.Batch = json.RawMessage(batch)
	if endReason != nil {
		s.EndReason = *endReason
	}
	// 失败信息仅在最近一轮失败且非运行中时展示 (同 ListFilter.Failed)
	if erroredAt != nil && FailedEnd(s.EndReason) && s.Status != session.Running {
		s.Error, s.ErrorModel, s.ErroredAt = errMsg, errModel, erroredAt
	}
	if s.DeletedAt != nil {
		expires := s.DeletedAt.Add(TrashRetention)
		s.ExpiresAt = &expires
	}
	return &s, nil
}

// liveChild 判定子会话 c 仍活跃 (未停止或处于 stop 流程); 排队子会话入队即置为 running.
const liveChild = `(c.status <> 'stopped' OR c.stop_kind <> '')`

// liveDependentsOf 判定会话 a 是否存在活跃直接子会话或运行中后台 shell (区分 idle 与 stopped).
func liveDependentsOf(a string) string {
	return `(EXISTS (SELECT 1 FROM agent_sessions c WHERE c.parent_session_id=` + a + `.id AND ` + liveChild + `) OR EXISTS (SELECT 1 FROM agent_shells j WHERE j.session_id=` + a + `.id AND j.status='running'))`
}

const liveDependents = `(EXISTS (SELECT 1 FROM agent_sessions c WHERE c.parent_session_id=$1 AND ` + liveChild + `) OR EXISTS (SELECT 1 FROM agent_shells j WHERE j.session_id=$1 AND j.status='running'))`

// hasWork 判定会话 a 存在待处理输入或未消费事件 (见 RingSession).
const hasWork = `(a.event_seq > a.event_ack OR EXISTS (SELECT 1 FROM agent_inputs i WHERE i.session_id = a.id AND i.processed_at IS NULL))`

// statusOf 按定义推导会话 a 的状态: phase 非 none 为 running, 存在活跃依赖为 idle, 否则为 stopped.
var statusOf = `CASE WHEN a.phase <> 'none' THEN 'running' WHEN ` + liveDependentsOf("a") + ` THEN 'idle' ELSE 'stopped' END`

func (s *Store) HasWork(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `SELECT `+hasWork+` FROM agent_sessions a WHERE a.id=$1`, id).Scan(&ok)
	return ok, NotFound(err)
}

// phaseAfter 推导会话离开轮次或压缩后的目标阶段: 有待处理工作转 queued, 否则为 none.
const phaseAfter = `CASE WHEN ` + hasWork + ` THEN 'queued' ELSE 'none' END`

// syncStatus 按 statusOf 重算会话 id 及其祖先状态 (首层始终上溯父会话, 更高层仅在状态变化时继续), 在 schema 写锁串行保护下保证状态一致性.
func (tx *Tx) syncStatus(ctx context.Context, id int64) error {
	for first := true; ; first = false {
		var parent *int64
		var old session.Status
		if err := tx.q.QueryRowContext(ctx, `SELECT parent_session_id, status FROM agent_sessions WHERE id=$1`, id).Scan(&parent, &old); err != nil {
			return NotFound(err)
		}
		var now session.Status
		if err := tx.q.QueryRowContext(ctx, `UPDATE agent_sessions AS a SET status = `+statusOf+`,
  updated_at = CASE WHEN a.status = `+statusOf+` THEN a.updated_at ELSE now() END
WHERE a.id=$1 RETURNING status`, id).Scan(&now); err != nil {
			return err
		}
		if first || now != old {
			tx.touch(id, AspectRow)
		}
		if parent == nil || (!first && now == old) {
			return nil
		}
		id = *parent
	}
}

// StartHook 读取会话启动 hook (SessionStart/SubagentStart) 注入的上下文; 未触发时 fired 为 false.
func (s *Store) StartHook(ctx context.Context, id int64) (text string, fired bool, err error) {
	var v sql.NullString
	err = s.q.QueryRowContext(ctx, `SELECT start_hook FROM agent_sessions WHERE id=$1`, id).Scan(&v)
	return v.String, v.Valid, NotFound(err)
}

// RecordStartHook 仅在尚未记录时持久化启动 hook 上下文.
func (s *Store) RecordStartHook(ctx context.Context, id int64, text string) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET start_hook=$2 WHERE id=$1 AND start_hook IS NULL`, id, text)
	return err
}

// ErrStopping 表示目标会话处于 stop 流程, 拒绝并发写入.
var ErrStopping = errors.New("session is stopping")

// CreateSession 创建会话 (默认 stopped); 顶层会话 root_session_id 指向自身, 子会话继承父会话.
func (s *Store) CreateSession(ctx context.Context, ss *session.Session) error {
	return s.InTx(ctx, func(tx *Tx) error {
		err := tx.q.QueryRowContext(ctx, `
INSERT INTO agent_sessions (workspace_id, root_session_id, parent_session_id, parent_tool_use_id, depth, role, model, thinking, effort, title, title_manual, status, internal)
VALUES ($1, COALESCE((SELECT root_session_id FROM agent_sessions WHERE id=$2), 0), $2,$3,$4,$5,$6,$7,$8,$9,$10,$11,
        COALESCE((SELECT internal FROM agent_sessions WHERE id=$2), $12))
RETURNING id, root_session_id, internal, created_at, updated_at`,
			ss.WorkspaceID, ss.ParentSessionID, ss.ParentToolUseID, ss.Depth, ss.Role, ss.Model, ss.Thinking, ss.Effort, ss.Title, ss.TitleManual,
			cmp.Or(string(ss.Status), string(session.Stopped)), ss.Internal).Scan(&ss.ID, &ss.RootSessionID, &ss.Internal, &ss.CreatedAt, &ss.UpdatedAt)
		if err != nil {
			return err
		}
		if ss.RootSessionID == 0 {
			ss.RootSessionID = ss.ID
			_, err = tx.q.ExecContext(ctx, `UPDATE agent_sessions SET root_session_id=id WHERE id=$1`, ss.ID)
		}
		if ss.Status == "" {
			ss.Status = session.Stopped
		}
		ss.Phase = session.PhaseNone
		tx.touch(ss.ID, AspectRow)
		return err
	})
}

func (s *Store) SetSessionModel(ctx context.Context, id int64, model string) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET model=$2, updated_at=now() WHERE id=$1 RETURNING id`, id, model)
}

func (s *Store) SetSessionThinking(ctx context.Context, id int64, thinking string) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET thinking=$2, updated_at=now() WHERE id=$1 RETURNING id`, id, thinking)
}

func (s *Store) SetSessionEffort(ctx context.Context, id int64, effort string) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET effort=$2, updated_at=now() WHERE id=$1 RETURNING id`, id, effort)
}

// Session 按 id 读取会话; 在写事务内受 schema 写锁保护 (见 sqldb), 提交前无并发修改.
func (s *Store) Session(ctx context.Context, id int64) (*session.Session, error) {
	return scanSession(s.q.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM agent_sessions WHERE id=$1`, id))
}

// SessionsByID 批量按 id 读取会话 (含回收站), 忽略不存在的 id.
func (s *Store) SessionsByID(ctx context.Context, ids []int64) (map[int64]*session.Session, error) {
	out := map[int64]*session.Session{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.QueryContext(ctx, `SELECT `+sessionCols+` FROM agent_sessions WHERE id = ANY($1)`, ids)
	list, err := Collect(nil, rows, err, func(r Scanner) (*session.Session, error) { return scanSession(r) })
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		out[x.ID] = x
	}
	return out, nil
}

const MaxListLimit = 500

// ListFilter 定义会话列表查询条件, 默认排除回收站会话.
type ListFilter struct {
	WorkspaceID     int64
	TopLevel        bool
	ParentSessionID int64
	// RootSessionID 限定所属会话树 (含顶层会话与全部子孙).
	RootSessionID int64
	Statuses      []session.Status
	// Failed 仅列最近一轮失败 (见 FailedEndReasons) 且非运行中的会话.
	Failed bool
	// Archived 仅列已归档会话 (按归档时间倒序).
	Archived        bool
	ExcludeArchived bool
	// ExcludeInternal 排除内部会话.
	ExcludeInternal bool
	// Deleted 仅列回收站会话 (按删除时间倒序, 可配合 DeletedBefore 过滤); WithDeleted 包含回收站.
	Deleted       bool
	DeletedBefore time.Time
	WithDeleted   bool
	// ByUserInput 按用户最近输入时间倒序 (空值回退至创建时间); 默认按 updated_at 倒序.
	ByUserInput bool
	// Query 按标题或文本消息片段做不区分大小写的字面子串匹配.
	Query string
	// IDs 为 nil 时不限, 空切片匹配 0 条.
	IDs                 []int64
	ExcludeIDs          []int64
	ExcludeWorkspaceIDs []int64
	Role                string
	ExcludeRoles        []string
	Limit               int
	Offset              int
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

var textParts = each("m.parts", "p")

var textHit = part("p") + `->>'type' = 'text' AND ` + part("p") + `->>'text' ILIKE $%[1]d ESCAPE '\'`

func statusNames(statuses []session.Status) []string {
	names := make([]string, len(statuses))
	for i, st := range statuses {
		names[i] = string(st)
	}
	return names
}

// FailedEndReasons 定义判定为轮次失败的结束原因 (模型调用/执行出错 api_error 与运行超时 timeout).
var FailedEndReasons = []string{"api_error", "timeout"}

func FailedEnd(reason string) bool { return slices.Contains(FailedEndReasons, reason) }

// SetRoundError 记录会话最近失败轮的错误信息与模型, 须在同事务中先于 EndRound 调用.
func (s *Store) SetRoundError(ctx context.Context, id int64, message, model string) error {
	_, err := s.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET error=$2, error_model=$3, errored_at=now() WHERE id=$1 RETURNING id`,
		id, CleanErrorText(message), model)
	return err
}

func (f ListFilter) where() (string, []any) {
	where, args := []string{"TRUE"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.WorkspaceID > 0 {
		add("workspace_id=$%d", f.WorkspaceID)
	}
	if f.TopLevel {
		where = append(where, "parent_session_id IS NULL")
	}
	if f.ParentSessionID > 0 {
		add("parent_session_id=$%d", f.ParentSessionID)
	}
	if f.RootSessionID > 0 {
		add("root_session_id=$%d", f.RootSessionID)
	}
	if f.IDs != nil {
		add("id = ANY($%d)", f.IDs)
	}
	if len(f.ExcludeIDs) > 0 {
		add("id <> ALL($%d)", f.ExcludeIDs)
	}
	if len(f.ExcludeWorkspaceIDs) > 0 {
		add("workspace_id <> ALL($%d)", f.ExcludeWorkspaceIDs)
	}
	if f.Role != "" {
		add("role=$%d", f.Role)
	}
	if len(f.ExcludeRoles) > 0 {
		add("role <> ALL($%d)", f.ExcludeRoles)
	}
	if len(f.Statuses) > 0 {
		add("status = ANY($%d)", statusNames(f.Statuses))
	}
	if f.Failed {
		add(lastEndReason+" = ANY($%d)", FailedEndReasons)
		where = append(where, "status <> 'running'")
	}
	if f.Archived {
		where = append(where, "archived_at IS NOT NULL")
	} else if f.ExcludeArchived {
		where = append(where, "archived_at IS NULL")
	}
	if f.ExcludeInternal {
		where = append(where, "NOT internal")
	}
	switch {
	case f.Deleted:
		where = append(where, "deleted_at IS NOT NULL")
	case !f.WithDeleted:
		where = append(where, "deleted_at IS NULL")
	}
	if !f.DeletedBefore.IsZero() {
		add("deleted_at <= $%d", f.DeletedBefore)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		add(`(title ILIKE $%[1]d ESCAPE '\' OR EXISTS (SELECT 1 FROM agent_messages m, `+textParts+`
			WHERE m.session_id = agent_sessions.id AND `+textHit+`))`, likePattern(q))
	}
	return strings.Join(where, " AND "), args
}

func (s *Store) CountSessions(ctx context.Context, f ListFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_sessions WHERE `+where, args...).Scan(&n)
	return n, err
}

// SessionCounts 按工作空间统计满足条件的会话数 (省略计数为 0 的工作空间).
func (s *Store) SessionCounts(ctx context.Context, f ListFilter) (map[int64]int, error) {
	where, args := f.where()
	rows, err := s.q.QueryContext(ctx, `SELECT workspace_id, count(*) FROM agent_sessions WHERE `+where+` GROUP BY workspace_id`, args...)
	type count struct {
		ws int64
		n  int
	}
	list, err := Collect(nil, rows, err, func(r Scanner) (count, error) {
		var c count
		err := r.Scan(&c.ws, &c.n)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	out := map[int64]int{}
	for _, c := range list {
		out[c.ws] = c.n
	}
	return out, nil
}

// Page 规范化分页参数 (默认 Limit 100, 上限 MaxListLimit).
func (f ListFilter) Page() (limit, offset int) {
	limit = f.Limit
	if limit <= 0 {
		limit = 100
	}
	return min(limit, MaxListLimit), max(f.Offset, 0)
}

func (f ListFilter) order() string {
	switch {
	case f.ByUserInput:
		return "COALESCE(user_input_at, created_at) DESC, id DESC"
	case f.Deleted:
		return "deleted_at DESC, id DESC"
	case f.Archived:
		return "archived_at DESC, id DESC"
	}
	return "updated_at DESC, id DESC"
}

func (s *Store) Sessions(ctx context.Context, f ListFilter) ([]*session.Session, error) {
	whereSQL, args := f.where()
	limit, offset := f.Page()
	args = append(args, limit, offset)
	rows, err := s.q.QueryContext(ctx, fmt.Sprintf(`SELECT `+sessionCols+` FROM agent_sessions WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`,
		whereSQL, f.order(), len(args)-1, len(args)), args...)
	return Collect(nil, rows, err, scanSession)
}

type MessageMatch struct {
	Seq  int       `json:"seq"`
	Role string    `json:"role"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// SearchSessions 按 f.Query 检索会话并返回每个会话最近一条命中文本消息 (仅标题命中的会话不在 matches 中).
func (s *Store) SearchSessions(ctx context.Context, f ListFilter) ([]*session.Session, map[int64]MessageMatch, error) {
	matches := map[int64]MessageMatch{}
	q := strings.TrimSpace(f.Query)
	if q == "" {
		list, err := s.Sessions(ctx, f)
		return list, matches, err
	}
	f.Query = ""
	whereSQL, args := f.where()
	args = append(args, likePattern(q))
	pattern := len(args)
	limit, offset := f.Page()
	args = append(args, limit, offset)
	rows, err := s.q.QueryContext(ctx, fmt.Sprintf(`SELECT * FROM (
  SELECT `+sessionCols+`, (
    SELECT jsonb_build_object('seq', m.seq, 'role', m.role, 'text', `+part("p")+`->>'text', 'at', m.created_at)
    FROM agent_messages m, `+textParts+`
    WHERE m.session_id = agent_sessions.id AND `+textHit+`
    ORDER BY m.seq DESC, p.key LIMIT 1
  ) AS hit
  FROM agent_sessions WHERE %[2]s
) AS page WHERE title ILIKE $%[1]d ESCAPE '\' OR hit IS NOT NULL
ORDER BY %[3]s LIMIT $%[4]d OFFSET $%[5]d`, pattern, whereSQL, f.order(), len(args)-1, len(args)), args...)
	list, err := Collect(nil, rows, err, func(r Scanner) (*session.Session, error) {
		var hit []byte
		sess, err := scanSession(withExtra{r, []any{&hit}})
		if err != nil || hit == nil {
			return sess, err
		}
		var h struct {
			Seq  int       `json:"seq"`
			Role string    `json:"role"`
			Text string    `json:"text"`
			At   time.Time `json:"at"`
		}
		if err := json.Unmarshal(hit, &h); err != nil {
			return nil, err
		}
		matches[sess.ID] = MessageMatch{Seq: h.Seq, Role: h.Role, Text: h.Text, At: h.At.UTC()}
		return sess, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return list, matches, nil
}

// SearchMessages 倒序返回会话内文本命中 query 的至多 limit 条消息 (每条消息取首个命中文本片段).
func (s *Store) SearchMessages(ctx context.Context, sessionID int64, query string, limit int) ([]MessageMatch, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT seq, role, text, created_at FROM (
  SELECT m.seq, m.role, `+part("p")+`->>'text' AS text, m.created_at, ROW_NUMBER() OVER (PARTITION BY m.seq ORDER BY p.key) AS n
  FROM agent_messages m, `+textParts+`
  WHERE m.session_id = $1 AND `+fmt.Sprintf(textHit, 2)+`
) AS hits WHERE n = 1
ORDER BY seq DESC LIMIT $3`, sessionID, likePattern(query), limit)
	return Collect(nil, rows, err, func(r Scanner) (MessageMatch, error) {
		var x MessageMatch
		err := r.Scan(&x.Seq, &x.Role, &x.Text, &x.At)
		return x, err
	})
}

type withExtra struct {
	r     Scanner
	extra []any
}

func (w withExtra) Scan(dest ...any) error { return w.r.Scan(append(dest, w.extra...)...) }

// Descendants 返回会话全部子孙, 按 depth 降序 (自底向上, 供级联 stop 使用).
func (s *Store) Descendants(ctx context.Context, id int64) ([]*session.Session, error) {
	rows, err := s.q.QueryContext(ctx, `
WITH RECURSIVE tree AS (
  SELECT id FROM agent_sessions WHERE parent_session_id=$1
  UNION ALL
  SELECT c.id FROM agent_sessions c JOIN tree t ON c.parent_session_id = t.id
) SELECT `+sessionCols+` FROM agent_sessions WHERE id IN (SELECT id FROM tree) ORDER BY depth DESC, id DESC`, id)
	return Collect(nil, rows, err, scanSession)
}

// AncestorRoles 从父会话向上至顶层返回祖先 Role 列表.
func (s *Store) AncestorRoles(ctx context.Context, id int64) ([]string, error) {
	rows, err := s.q.QueryContext(ctx, `
WITH RECURSIVE up AS (
  SELECT parent_session_id, 0 AS depth FROM agent_sessions WHERE id=$1
  UNION ALL
  SELECT p.parent_session_id, up.depth + 1 FROM agent_sessions p JOIN up ON p.id = up.parent_session_id
) SELECT a.role FROM up JOIN agent_sessions a ON a.id = up.parent_session_id ORDER BY up.depth`, id)
	return Collect(nil, rows, err, func(r Scanner) (string, error) {
		var role string
		err := r.Scan(&role)
		return role, err
	})
}

type ChildInfo struct {
	ID     int64
	Role   string
	Title  string
	Status session.Status
}

// LiveChildren 返回会话尚未停止的直接子会话 (含排队中).
func (s *Store) LiveChildren(ctx context.Context, id int64) ([]ChildInfo, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT c.id, c.role, c.title, c.status
FROM agent_sessions c WHERE c.parent_session_id=$1 AND `+liveChild+` ORDER BY c.id`, id)
	return Collect(nil, rows, err, func(r Scanner) (ChildInfo, error) {
		var c ChildInfo
		err := r.Scan(&c.ID, &c.Role, &c.Title, &c.Status)
		return c, err
	})
}

// SessionsByStatus 按 depth 降序返回指定状态的会话.
func (s *Store) SessionsByStatus(ctx context.Context, statuses ...session.Status) ([]*session.Session, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+sessionCols+` FROM agent_sessions WHERE status = ANY($1) ORDER BY depth DESC, id`, statusNames(statuses))
	return Collect(nil, rows, err, scanSession)
}

// StoppingRoots 列出处于 stop 流程且无同样在 stop 中的祖先的会话, 供重启续做.
func (s *Store) StoppingRoots(ctx context.Context) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT s.id FROM agent_sessions s
WHERE s.stop_kind <> '' AND NOT EXISTS (
  WITH RECURSIVE up AS (
    SELECT parent_session_id FROM agent_sessions WHERE id = s.id
    UNION ALL
    SELECT a.parent_session_id FROM agent_sessions a JOIN up ON a.id = up.parent_session_id
  )
  SELECT 1 FROM up JOIN agent_sessions anc ON anc.id = up.parent_session_id WHERE anc.stop_kind <> ''
)`)
	return Collect(nil, rows, err, ScanValue[int64])
}

// SessionsWithWork 列出存在待处理工作且未处于 stop 流程的会话 id.
func (s *Store) SessionsWithWork(ctx context.Context) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT a.id FROM agent_sessions a WHERE a.stop_kind = '' AND `+hasWork)
	return Collect(nil, rows, err, ScanValue[int64])
}

// SessionsOfRoles 按 depth 降序返回绑定指定 Role 且尚未停止的会话.
func (s *Store) SessionsOfRoles(ctx context.Context, roles []string) ([]*session.Session, error) {
	if len(roles) == 0 {
		return nil, nil
	}
	rows, err := s.q.QueryContext(ctx, `SELECT `+sessionCols+` FROM agent_sessions
WHERE role = ANY($1) AND (status <> 'stopped' OR stop_kind <> '') ORDER BY depth DESC, id`, roles)
	return Collect(nil, rows, err, scanSession)
}

func (s *Store) AllRoles(ctx context.Context) ([]string, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT DISTINCT role FROM agent_sessions`)
	return Collect(nil, rows, err, ScanValue[string])
}

// SyncReadOnly 在单事务内同步会话只读原因: 写入 marks (按 id) 与 goneRoles (按 Role); clear 为 true 时清除列表外会话的只读标记并覆盖冲突原因.
func (s *Store) SyncReadOnly(ctx context.Context, marks map[int64]string, goneRoles map[string]string, clear bool) error {
	// 构造非 nil 切片以作为空 PostgreSQL 数组传入 ALL($n), 避免 NULL 语义过滤掉全部行.
	ids := slices.AppendSeq(make([]int64, 0, len(marks)), maps.Keys(marks))
	return s.InTx(ctx, func(tx *Tx) error {
		if clear {
			roles := slices.AppendSeq(make([]string, 0, len(goneRoles)), maps.Keys(goneRoles))
			if _, err := tx.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET read_only_reason='', updated_at=now()
WHERE read_only_reason <> '' AND id <> ALL($1) AND role <> ALL($2) RETURNING id`, ids, roles); err != nil {
				return err
			}
		}
		for id, why := range marks {
			if _, err := tx.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET read_only_reason=$2, updated_at=now() WHERE id=$1 AND read_only_reason <> $2 RETURNING id`, id, why); err != nil {
				return err
			}
		}
		// clear 为 true 时按 Role 缺失原因覆盖已有只读原因; 为 false 时仅填充空标记.
		for role, why := range goneRoles {
			if _, err := tx.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET read_only_reason=$2, updated_at=now()
WHERE role=$1 AND id <> ALL($3) AND (read_only_reason = '' OR ($4 AND read_only_reason <> $2)) RETURNING id`, role, why, ids, clear); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) SuspendedSessions(ctx context.Context) ([]*session.Session, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+sessionCols+` FROM agent_sessions WHERE phase='suspended'`)
	return Collect(nil, rows, err, scanSession)
}

// BeginRound 开启新轮: 置 phase 为 running, 递增 round 并写入 agent_rounds, 清空 stop_reason 并重算状态.
// 会话处于 stop 流程时返回 ErrStopping, 已有进行中轮次时返回 ErrNotFound.
func (tx *Tx) BeginRound(ctx context.Context, id int64, deadline time.Time) (int, error) {
	var round int
	err := tx.q.QueryRowContext(ctx, `
UPDATE agent_sessions SET phase='running', round=round+1, deadline_at=$2, batch=NULL, question_timeout=NULL, stop_reason='', updated_at=now()
WHERE id=$1 AND phase IN ('none', 'queued') AND stop_kind='' RETURNING round`, id, deadline).Scan(&round)
	if errors.Is(err, sql.ErrNoRows) {
		cur, serr := tx.Session(ctx, id)
		if serr != nil {
			return 0, serr
		}
		if cur.Stopping() {
			return 0, ErrStopping
		}
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.q.ExecContext(ctx, `INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, $2, $3)`, id, round, RoundRun); err != nil {
		return 0, err
	}
	tx.touch(id, AspectRound)
	return round, tx.syncStatus(ctx, id)
}

const (
	RoundRun = "run"
	// RoundUnstarted 表示未开跑即结束的轮 (如输入全部被拦截或排队时被 stop), 无关联消息.
	RoundUnstarted = "unstarted"
)

// SetBatch 写入挂起批次并置 phase 为 suspended; 存在未答提问时暂停 deadline 并将剩余时间 (微秒, 下限 1ms) 暂存至 question_timeout.
// 仅在会话处于 running/suspended 且非 stop 状态时生效, 否则返回 ErrStopping.
func (tx *Tx) SetBatch(ctx context.Context, id int64, batch json.RawMessage) error {
	res, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions AS a SET phase='suspended', batch=$2,
 question_timeout=CASE WHEN w.asking THEN COALESCE(a.question_timeout, GREATEST(COALESCE(`+micros("a.deadline_at - now()")+`, 1000), 1000)) ELSE NULL END,
 deadline_at=CASE WHEN w.asking THEN NULL WHEN a.question_timeout IS NOT NULL THEN now() + a.question_timeout * interval '1 microsecond' ELSE a.deadline_at END,
 updated_at=now()
FROM (SELECT EXISTS (SELECT 1 FROM agent_user_questions q WHERE q.session_id=$1 AND q.status=$3) AS asking) w
WHERE a.id=$1 AND a.phase IN ('running', 'suspended') AND a.stop_kind=''`, id, []byte(batch), question.StatusOpen)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrStopping
	}
	tx.touch(id, AspectRow)
	return nil
}

// RoundTurns 返回当前轮已落库的 assistant 消息数 (maxTurns 计数依据).
func (s *Store) RoundTurns(ctx context.Context, id int64) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `
SELECT count(*) FROM agent_messages m JOIN agent_sessions s ON s.id = m.session_id
WHERE m.session_id=$1 AND m.round = s.round AND m.role='assistant'`, id).Scan(&n)
	return n, err
}

// ClearBatch 清除挂起批次并将 phase 恢复为 running.
func (tx *Tx) ClearBatch(ctx context.Context, id int64) error {
	_, err := tx.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET phase='running', batch=NULL, updated_at=now() WHERE id=$1 AND phase='suspended' RETURNING id`, id)
	return err
}

type RoundEnd struct {
	// Round 为待结束轮号 (0 表示当前轮), 用于幂等校验 (见 CheckRoundEnd); 排队轮按 RoundUnstarted 占号落库.
	Round  int
	Reason string
	// AllowStopping 允许在会话处于 stop 流程时仍记录本轮自主结束.
	AllowStopping bool
}

// ErrRoundEnded 表示目标轮次已结束.
var ErrRoundEnded = errors.New("round already ended")

// CheckRoundEnd 校验写事务内的会话 cur 是否允许按 e 结束本轮; 轮号不匹配返回 ErrRoundEnded, 处于 stop 流程且未设 AllowStopping 返回 ErrStopping.
func CheckRoundEnd(cur *session.Session, e RoundEnd) error {
	switch {
	case cur.InRound() && (e.Round == 0 || e.Round == cur.Round):
	case (cur.Queued() || cur.Phase == session.PhaseNone) && e.Round == cur.Round+1:
	default:
		return ErrRoundEnded
	}
	if cur.Stopping() && !e.AllowStopping {
		return ErrStopping
	}
	return nil
}

// EndRound 在写事务内幂等结束本轮: 写入 agent_rounds 结束信息并争夺 Stop hook 触发权 (返回值 claimed), 清空 deadline/batch 并重算阶段与状态.
func (tx *Tx) EndRound(ctx context.Context, id int64, end RoundEnd) (*session.Session, bool, error) {
	cur, err := tx.Session(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if err := CheckRoundEnd(cur, end); err != nil {
		return nil, false, err
	}
	round := cur.Round
	if !cur.InRound() {
		round++
	}
	claimed, err := tx.closeRound(ctx, id, round, !cur.InRound(), end.Reason)
	if err != nil {
		return nil, false, err
	}
	ss, err := tx.leaveRound(ctx, id, round)
	return ss, claimed, err
}

// closeRound 记录轮次结束并原子争夺 agent_rounds.stop_hook_fired 触发权.
func (tx *Tx) closeRound(ctx context.Context, id int64, round int, notStarted bool, reason string) (bool, error) {
	tx.touch(id, AspectRound)
	if notStarted {
		_, err := tx.q.ExecContext(ctx, `
INSERT INTO agent_rounds (session_id, round, kind, ended_at, end_reason, stop_hook_fired) VALUES ($1, $2, $3, now(), $4, TRUE)`, id, round, RoundUnstarted, reason)
		return err == nil, err
	}
	var fired bool
	err := tx.q.QueryRowContext(ctx, `SELECT stop_hook_fired FROM agent_rounds WHERE session_id=$1 AND round=$2 AND ended_at IS NULL`, id, round).Scan(&fired)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.q.ExecContext(ctx, `
UPDATE agent_rounds SET ended_at=now(), end_reason=$3, stop_hook_fired=TRUE WHERE session_id=$1 AND round=$2`, id, round, reason); err != nil {
		return false, err
	}
	return !fired, nil
}

func (tx *Tx) leaveRound(ctx context.Context, id int64, round int) (*session.Session, error) {
	if _, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions AS a SET round=$2, phase=`+phaseAfter+`, batch=NULL, deadline_at=NULL, question_timeout=NULL, updated_at=now()
WHERE a.id=$1`, id, round); err != nil {
		return nil, err
	}
	if err := tx.CancelUserQuestions(ctx, id); err != nil {
		return nil, err
	}
	if err := tx.syncStatus(ctx, id); err != nil {
		return nil, err
	}
	return tx.Session(ctx, id)
}

// Unqueue 在排队输入全部消费且未开跑新轮时重算 phase 与状态.
func (tx *Tx) Unqueue(ctx context.Context, id int64) error {
	if _, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions AS a SET phase=`+phaseAfter+`, updated_at=now() WHERE a.id=$1 AND a.phase IN ('none', 'queued')`, id); err != nil {
		return err
	}
	return tx.syncStatus(ctx, id)
}

// BeginCompaction 进入 /compact 压缩阶段 (独立于轮次); stop 中返回 ErrStopping, 已有进行中轮次返回 ErrNotFound.
func (tx *Tx) BeginCompaction(ctx context.Context, id int64) error {
	res, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions SET phase='compacting', updated_at=now() WHERE id=$1 AND phase IN ('none', 'queued') AND stop_kind=''`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		cur, err := tx.Session(ctx, id)
		if err != nil {
			return err
		}
		if cur.Stopping() {
			return ErrStopping
		}
		return ErrNotFound
	}
	return tx.syncStatus(ctx, id)
}

// EndCompaction 离开压缩阶段并按待处理工作重算 phase 与状态.
func (tx *Tx) EndCompaction(ctx context.Context, id int64) error {
	if _, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions AS a SET phase=`+phaseAfter+`, updated_at=now() WHERE a.id=$1 AND a.phase='compacting'`, id); err != nil {
		return err
	}
	return tx.syncStatus(ctx, id)
}

// MarkStopping 事务内将活跃会话 (status <> stopped) 标记为停止中: root 按 kind/reason 写入, 其余子树写入 stop, 并发冲突时保留较强 stop_kind 与先写入的 stop_reason.
// 仅当 root 首次进入停止态时在同事务内执行 onRoot (返回错误则整体回滚).
func (s *Store) MarkStopping(ctx context.Context, ids []int64, root int64, kind session.StopKind, reason string, onRoot func(ctx context.Context, tx *Store) error) error {
	if len(ids) == 0 {
		return nil
	}
	return s.InTx(ctx, func(tx *Tx) error {
		var fresh bool
		err := tx.q.QueryRowContext(ctx, `
SELECT stop_kind = '' FROM agent_sessions WHERE id = $1 AND id = ANY($2) AND status <> 'stopped' FOR UPDATE`, root, ids).Scan(&fresh)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.touchReturned(ctx, AspectRow, `
UPDATE agent_sessions SET
  stop_kind = CASE WHEN stop_kind = 'stop' OR id <> $2 OR $3 = 'stop' THEN 'stop' ELSE 'interrupt' END,
  stop_reason = CASE WHEN stop_kind <> '' THEN stop_reason WHEN id = $2 THEN $4 ELSE 'stop' END,
  updated_at=now()
WHERE id = ANY($1) AND status <> 'stopped' RETURNING id`, ids, root, string(kind), reason); err != nil {
			return err
		}
		if fresh && onRoot != nil {
			return onRoot(ctx, tx.Store)
		}
		return nil
	})
}

// 顶层会话持久化移除命令 (agent_sessions.removal), 供重启后由 Harness 续做.
const (
	RemovalTrash  = "trash"
	RemovalDelete = "delete"
)

// MarkRemoval 在顶层会话写入移除命令 (已标记 delete 时保持 delete); 非顶层或不存在返回 ErrNotFound.
func (s *Store) MarkRemoval(ctx context.Context, id int64, removal string) error {
	res, err := s.q.ExecContext(ctx, `
UPDATE agent_sessions SET removal = CASE WHEN removal = 'delete' THEN 'delete' ELSE $2 END WHERE id=$1 AND parent_session_id IS NULL`, id, removal)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PendingRemovals 列出待执行移除命令的顶层会话 (id -> RemovalTrash/RemovalDelete).
func (s *Store) PendingRemovals(ctx context.Context) (map[int64]string, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, removal FROM agent_sessions WHERE removal <> '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var removal string
		if err := rows.Scan(&id, &removal); err != nil {
			return nil, err
		}
		out[id] = removal
	}
	return out, rows.Err()
}

// FinishStop 结束单个会话的 stop 流程: 若存在活跃子会话或后台 shell 返回 ErrSubtreeActive (强制自底向上停止).
// 结束进行中或排队轮并争夺 Stop hook 触发权 (压缩阶段不计轮且不触发, 空闲态返回 true), 清除 stop_kind 并重算状态.
func (tx *Tx) FinishStop(ctx context.Context, id int64) (*session.Session, bool, error) {
	cur, err := tx.Session(ctx, id)
	if err != nil {
		return nil, false, err
	}
	var live bool
	if err := tx.q.QueryRowContext(ctx, `SELECT `+liveDependents, id).Scan(&live); err != nil {
		return nil, false, err
	}
	if live {
		return nil, false, ErrSubtreeActive
	}
	reason := cur.StopReason
	if reason == "" {
		reason = "stop"
	}
	round, claimed := cur.Round, cur.Phase == session.PhaseNone
	switch cur.Phase {
	case session.PhaseRunning, session.PhaseSuspended:
		claimed, err = tx.closeRound(ctx, id, round, false, reason)
	case session.PhaseQueued:
		round++
		claimed, err = tx.closeRound(ctx, id, round, true, reason)
	}
	if err != nil {
		return nil, false, err
	}
	if _, err := tx.q.ExecContext(ctx, `UPDATE agent_sessions SET stop_kind='' WHERE id=$1`, id); err != nil {
		return nil, false, err
	}
	ss, err := tx.leaveRound(ctx, id, round)
	return ss, claimed, err
}

// UpgradeStop 将进行中的 interrupt 升级为 stop.
func (s *Store) UpgradeStop(ctx context.Context, id int64, kind session.StopKind) error {
	_, err := s.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET stop_kind=$2 WHERE id=$1 AND stop_kind <> '' AND $2 = 'stop' RETURNING id`, id, string(kind))
	return err
}

// ErrSubtreeActive 表示会话存在未停止的子会话或后台 shell.
var ErrSubtreeActive = errors.New("session has children that are not stopped")

// ErrBusy 表示会话子树仍活跃或写锁等待超时.
var ErrBusy = errors.New("session subtree is active")

// DeleteIfIdle 在确认整棵子树均已停止后删除顶层会话 (外键级联清理子树与会话附属表, 保留 agent_events 等独立记录表), 并返回 workspace_id.
// also 非空时在同事务内调用 (ids 含整棵子树, 按 id 升序), 返回错误则回滚.
func (s *Store) DeleteIfIdle(ctx context.Context, id int64, also func(tx *Tx, workspaceID int64, ids []int64) error) (int64, error) {
	var workspace int64
	err := s.idleTree(ctx, id, func(tx *Tx, ids []int64) error {
		if err := tx.q.QueryRowContext(ctx, `DELETE FROM agent_sessions WHERE id=$1 AND parent_session_id IS NULL RETURNING workspace_id`, id).Scan(&workspace); err != nil {
			return NotFound(err)
		}
		if also != nil {
			if err := also(tx, workspace, ids); err != nil {
				return err
			}
		}
		tx.changed(func(c *Commit) {
			for _, gone := range ids {
				c.touch(gone, AspectRow)
				if c.Deleted == nil {
					c.Deleted = map[int64]int64{}
				}
				c.Deleted[gone] = workspace
			}
		})
		return nil
	})
	return workspace, err
}

// TrashIfIdle 在确认整棵子树已停止后写入统一 deleted_at (已入回收站的行保留已有时间戳), 并清除 removal='trash' 标记.
func (s *Store) TrashIfIdle(ctx context.Context, id int64) error {
	now := time.Now()
	return s.idleTree(ctx, id, func(tx *Tx, ids []int64) error {
		if _, err := tx.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET deleted_at=$2 WHERE id = ANY($1) AND deleted_at IS NULL RETURNING id`, ids, now); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `UPDATE agent_sessions SET removal='' WHERE id=$1 AND removal='trash'`, id)
		return err
	})
}

// idleTree 在写事务内锁定并校验顶层会话整棵子树均已停止后执行 fn; 非顶层返回 ErrNotFound, 子树活跃或等锁超时返回 ErrBusy.
func (s *Store) idleTree(ctx context.Context, id int64, fn func(tx *Tx, ids []int64) error) error {
	err := s.InTx(ctx, func(tx *Tx) error {
		rows, err := tx.q.QueryContext(ctx, `
WITH RECURSIVE tree AS (
  SELECT id FROM agent_sessions WHERE id=$1 AND parent_session_id IS NULL
  UNION ALL
  SELECT c.id FROM agent_sessions c JOIN tree t ON c.parent_session_id = t.id
) SELECT a.id FROM agent_sessions a WHERE a.id IN (SELECT id FROM tree) ORDER BY a.id`, id)
		ids, err := Collect(nil, rows, err, ScanValue[int64])
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return ErrNotFound
		}
		var busy bool
		err = tx.q.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_sessions c WHERE c.id = ANY($1) AND `+liveChild+`)`, ids).Scan(&busy)
		if err != nil {
			return err
		}
		if busy {
			return ErrBusy
		}
		return fn(tx, ids)
	})
	if sqldb.IsBusy(err) {
		return ErrBusy
	}
	return err
}

// Untrash 清除整棵会话树的 deleted_at 标记.
func (s *Store) Untrash(ctx context.Context, rootSessionID int64) error {
	_, err := s.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET deleted_at=NULL WHERE root_session_id=$1 AND deleted_at IS NOT NULL RETURNING id`, rootSessionID)
	return err
}

const roundCols = `round, kind, started_at, ended_at, end_reason`

func scanRound(r Scanner) (session.Round, error) {
	var x session.Round
	err := r.Scan(&x.Round, &x.Kind, &x.StartedAt, &x.EndedAt, &x.EndReason)
	return x, err
}

// Rounds 按轮号升序返回 [from, to] 区间轮记录 (to 为 0 不设上限).
func (s *Store) Rounds(ctx context.Context, id int64, from, to int) ([]session.Round, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+roundCols+` FROM agent_rounds
WHERE session_id=$1 AND round >= $2 AND ($3 = 0 OR round <= $3) ORDER BY round`, id, from, to)
	return Collect([]session.Round{}, rows, err, scanRound)
}

// RoundsSince 返回不晚于 seq 的末条消息所在轮及后续全部轮记录.
func (s *Store) RoundsSince(ctx context.Context, id int64, seq int) ([]session.Round, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+roundCols+` FROM agent_rounds
WHERE session_id=$1 AND round >= (SELECT COALESCE(max(round), 0) FROM agent_messages WHERE session_id=$1 AND seq <= $2) ORDER BY round`, id, seq)
	return Collect([]session.Round{}, rows, err, scanRound)
}

func (s *Store) LatestRound(ctx context.Context, id int64) ([]session.Round, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+roundCols+` FROM agent_rounds WHERE session_id=$1 ORDER BY round DESC LIMIT 1`, id)
	return Collect([]session.Round{}, rows, err, scanRound)
}

func (s *Store) RoundStart(ctx context.Context, id int64, round int) (int, error) {
	var n *int
	err := s.q.QueryRowContext(ctx, `SELECT min(seq) FROM agent_messages WHERE session_id=$1 AND round=$2`, id, round).Scan(&n)
	if err != nil {
		return 0, err
	}
	if n == nil {
		return 0, ErrNotFound
	}
	return *n, nil
}

func (s *Store) SetTitle(ctx context.Context, id int64, title string) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET title=$2, title_manual=true, updated_at=now() WHERE id=$1 RETURNING id`, id, title)
}

// SetGeneratedTitle 仅在非手工标题, title_seq 更小且未入回收站时更新标题 (不刷新 updated_at).
func (s *Store) SetGeneratedTitle(ctx context.Context, id int64, title string, seq int) (bool, error) {
	ids, err := s.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET title=$2, title_seq=$3
WHERE id=$1 AND NOT title_manual AND title_seq<$3 AND deleted_at IS NULL RETURNING id`, id, title, seq)
	return len(ids) > 0, err
}

// SetArchived 设置或清除 archived_at (已归档时保留已有时间戳, 不刷新 updated_at); 会话不存在返回 ErrNotFound.
func (s *Store) SetArchived(ctx context.Context, id int64, archived bool) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET archived_at = CASE WHEN $2 THEN COALESCE(archived_at, now()) ELSE NULL END WHERE id=$1 RETURNING id`, id, archived)
}

// SetInternal 设置顶层会话 id 整棵子树的内部标记.
func (s *Store) SetInternal(ctx context.Context, id int64, internal bool) error {
	return s.touchOne(ctx, AspectRow, `UPDATE agent_sessions SET internal=$2, updated_at=now() WHERE root_session_id=$1 RETURNING id`, id, internal)
}

// SetTopLevelModels 批量更新全部顶层会话的 model (下一轮生效), 返回更新行数.
func (s *Store) SetTopLevelModels(ctx context.Context, model string) (int, error) {
	ids, err := s.touchReturned(ctx, AspectRow, `UPDATE agent_sessions SET model=$1, updated_at=now() WHERE parent_session_id IS NULL RETURNING id`, model)
	return len(ids), err
}

func (s *Store) SessionWorkspaceIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT DISTINCT workspace_id FROM agent_sessions ORDER BY workspace_id`)
	return Collect(nil, rows, err, ScanValue[int64])
}
