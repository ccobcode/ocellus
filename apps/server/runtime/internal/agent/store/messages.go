package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// messageRound 推导写入消息时的归属轮号: running/suspended 取 round, queued 取 round+1, 其余为 0.
const messageRound = `(SELECT CASE phase WHEN 'running' THEN round WHEN 'suspended' THEN round WHEN 'queued' THEN round + 1 ELSE 0 END FROM agent_sessions WHERE id=$1)`

// AppendMessage 追加消息并回填 created_at 与 round, 提交后经 Commit.Messages 广播; seq 由单会话唯一写入方分配.
func (s *Store) AppendMessage(ctx context.Context, m *session.Message) error {
	meta := nullJSON(m.Meta)
	if err := s.q.QueryRowContext(ctx, `
INSERT INTO agent_messages (session_id, seq, role, kind, parts, meta, round) VALUES ($1,$2,$3,$4,$5,$6,`+messageRound+`) RETURNING created_at, round`,
		m.SessionID, m.Seq, m.Role, m.Kind, []byte(m.Parts), meta).Scan(&m.CreatedAt, &m.Round); err != nil {
		return err
	}
	s.changed(func(c *Commit) { c.Messages = append(c.Messages, m) })
	return nil
}

// each 展开 JSON 数组列 col 为 (value, key) 行集 (key 从 1 计数); 非数组返回空集.
func each(col, alias string) string {
	return "json_array_elements(CASE WHEN json_typeof(" + col + ") = 'array' THEN " + col + " ELSE '[]' END) WITH ORDINALITY AS " + alias + "(value, key)"
}

func part(alias string) string { return alias + ".value" }

var compaction = `EXISTS (SELECT 1 FROM ` + each("m.parts", "cp") + ` WHERE ` + part("cp") + `->>'type' = 'compaction')`

var withText = `EXISTS (SELECT 1 FROM ` + each("m.parts", "wt") + ` WHERE ` + part("wt") + `->>'type' = 'text' AND json_typeof(` + part("wt") + `->'text') = 'string'
  AND btrim(` + part("wt") + `->>'text', chr(9) || chr(10) || chr(11) || chr(12) || chr(13) || ' ') <> '')`

const messageCols = `session_id, seq, round, role, kind, parts, meta, created_at`

func (s *Store) NextSeq(ctx context.Context, sessionID int64) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq)+1, 0) FROM agent_messages WHERE session_id=$1`, sessionID).Scan(&n)
	return n, err
}

func (s *Store) Messages(ctx context.Context, sessionID int64, after, limit int) ([]session.Message, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return s.scanMessages(ctx, `SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 AND seq>$2 ORDER BY seq LIMIT $3`, sessionID, after, limit)
}

// MessagePage 按实际行数 offset/limit 翻页 (不受 seq 跳号影响).
func (s *Store) MessagePage(ctx context.Context, sessionID int64, offset, limit int) ([]session.Message, error) {
	return s.scanMessages(ctx, `SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 ORDER BY seq LIMIT $2 OFFSET $3`, sessionID, limit, offset)
}

// MessagesForRun 读取模型上下文历史: 从最近一条压缩摘要起, 并保留其前的 system/developer 指令 (同 loop.sinceCompaction).
func (s *Store) MessagesForRun(ctx context.Context, sessionID int64) ([]session.Message, error) {
	return s.RunMessagesBefore(ctx, sessionID, math.MaxInt32)
}

// RunMessagesBefore 返回先于 seq 的模型上下文历史 (截断规则同 MessagesForRun, 指令段命中部分索引 agent_messages_instruction_idx).
func (s *Store) RunMessagesBefore(ctx context.Context, sessionID int64, seq int) ([]session.Message, error) {
	return s.scanMessages(ctx, `
WITH c AS (SELECT COALESCE((SELECT m.seq FROM agent_messages m WHERE m.session_id=$1 AND m.seq < $2 AND `+compaction+`
  ORDER BY m.seq DESC LIMIT 1), 0) AS seq)
SELECT `+messageCols+` FROM agent_messages WHERE session_id=$1 AND seq >= (SELECT seq FROM c) AND seq < $2
UNION ALL
SELECT `+messageCols+` FROM agent_messages WHERE session_id=$1 AND seq < (SELECT seq FROM c) AND role IN ('system', 'developer')
ORDER BY seq`, sessionID, seq)
}

// CallMessages 倒序返回助手消息与压缩摘要.
func (s *Store) CallMessages(ctx context.Context, sessionID int64) ([]session.Message, error) {
	return s.scanMessages(ctx, `
SELECT `+messageCols+` FROM agent_messages m
WHERE m.session_id=$1 AND (m.role='assistant' OR `+compaction+`)
ORDER BY m.seq DESC`, sessionID)
}

type ToolOutcome struct {
	Tool    string
	Input   json.RawMessage
	IsError bool
	Display json.RawMessage
}

// ToolOutcomes 按调用顺序返回指定工具中已配对 tool_result 的调用记录.
func (s *Store) ToolOutcomes(ctx context.Context, sessionID int64, tools []string) ([]ToolOutcome, error) {
	c, r := part("c"), part("r")
	rows, err := s.q.QueryContext(ctx, `
SELECT `+c+`->>'name', `+c+`->'input', COALESCE((res.value->>'is_error')::boolean, false), res.value->'display'
FROM agent_messages cm, `+each("cm.parts", "c")+`, LATERAL (
  SELECT `+r+` AS value FROM agent_messages rm, `+each("rm.parts", "r")+`
  WHERE rm.session_id = cm.session_id AND rm.seq > cm.seq AND rm.role = 'user'
    AND `+r+`->>'type' = 'tool_result' AND `+r+`->>'tool_use_id' = `+c+`->>'tool_use_id'
  ORDER BY rm.seq LIMIT 1
) res
WHERE cm.session_id = $1 AND cm.role = 'assistant' AND `+c+`->>'type' = 'tool_call' AND `+c+`->>'name' = ANY($2)
ORDER BY cm.seq, c.key`, sessionID, tools)
	return Collect(nil, rows, err, func(r Scanner) (ToolOutcome, error) {
		var o ToolOutcome
		var input, display []byte
		err := r.Scan(&o.Tool, &input, &o.IsError, &display)
		o.Input, o.Display = input, display
		return o, err
	})
}

type ToolAttachment struct {
	Input json.RawMessage
	Text  string
	Seq   int
}

// ToolAttachments 倒序返回附着在指定工具调用结果上的文本片段 (含压缩前历史).
func (s *Store) ToolAttachments(ctx context.Context, sessionID int64, tool string) ([]ToolAttachment, error) {
	a, c := part("a"), part("c")
	rows, err := s.q.QueryContext(ctx, `
SELECT `+c+`->'input', `+a+`->>'text', m.seq
FROM agent_messages m, `+each("m.parts", "a")+`, agent_messages cm, `+each("cm.parts", "c")+`
WHERE m.session_id=$1 AND m.role='user' AND cm.session_id=m.session_id AND cm.role='assistant'
  AND `+a+`->>'type'='text' AND `+a+`->>'tool_use_id' IS NOT NULL
  AND `+c+`->>'type'='tool_call' AND `+c+`->>'name'=$2 AND `+c+`->>'tool_use_id'=`+a+`->>'tool_use_id'
ORDER BY m.seq DESC, a.key DESC`, sessionID, tool)
	return Collect(nil, rows, err, scanToolAttachment)
}

func scanToolAttachment(r Scanner) (ToolAttachment, error) {
	var a ToolAttachment
	var input []byte
	err := r.Scan(&input, &a.Text, &a.Seq)
	a.Input = input
	return a, err
}

// InvokedSkills 倒序返回通过 /name 调用的 Skill 记录 (origin.source='skills'), Input 规范化为 {"skill": name}.
func (s *Store) InvokedSkills(ctx context.Context, sessionID int64) ([]ToolAttachment, error) {
	p := part("p")
	rows, err := s.q.QueryContext(ctx, `
SELECT `+p+`->'origin'->'state'->>'name', `+p+`->>'text', m.seq
FROM agent_messages m, `+each("m.parts", "p")+`
WHERE m.session_id=$1 AND m.role='user' AND `+p+`->'origin'->>'source'='skills' AND `+p+`->'origin'->'state'->'name' IS NOT NULL
ORDER BY m.seq DESC, p.key`, sessionID)
	return Collect(nil, rows, err, func(r Scanner) (ToolAttachment, error) {
		var a ToolAttachment
		var name string
		err := r.Scan(&name, &a.Text, &a.Seq)
		if err == nil {
			a.Input, err = json.Marshal(map[string]string{"skill": name})
		}
		return a, err
	})
}

// SessionBrief 汇总会话概要: 首个进行中步骤 (无则为 0), 最近非空助手回复片段及最后一次工具调用名.
type SessionBrief struct {
	StepID    int
	StepLabel string
	Reply     json.RawMessage
	LastTool  string
}

func (s *Store) SessionBriefs(ctx context.Context, ids []int64) (map[int64]SessionBrief, error) {
	out := make(map[int64]SessionBrief, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.QueryContext(ctx, `
SELECT s.value,
  COALESCE((SELECT id FROM agent_steps WHERE session_id=s.value AND status='in_progress' ORDER BY id LIMIT 1), 0),
  COALESCE((SELECT COALESCE(NULLIF(active_form, ''), subject) FROM agent_steps WHERE session_id=s.value AND status='in_progress' ORDER BY id LIMIT 1), ''),
  (SELECT m.parts FROM agent_messages m WHERE m.session_id=s.value AND m.role='assistant' AND `+withText+` ORDER BY m.seq DESC LIMIT 1),
  COALESCE((SELECT `+part("p")+`->>'name' FROM agent_messages m, `+each("m.parts", "p")+`
    WHERE m.session_id=s.value AND `+part("p")+`->>'type'='tool_call' ORDER BY m.seq DESC, p.key DESC LIMIT 1), '')
FROM unnest($1::bigint[]) AS s(value)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var b SessionBrief
		var reply []byte
		if err := rows.Scan(&id, &b.StepID, &b.StepLabel, &reply, &b.LastTool); err != nil {
			return nil, err
		}
		b.Reply = reply
		out[id] = b
	}
	return out, rows.Err()
}

// MessagesBefore 按 seq 升序返回 seq < before 的最近 limit 条消息 (before < 0 不设上界).
func (s *Store) MessagesBefore(ctx context.Context, sessionID int64, before, limit int) ([]session.Message, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return s.scanMessages(ctx, `SELECT `+messageCols+` FROM (
  SELECT `+messageCols+` FROM agent_messages
  WHERE session_id=$1 AND ($2 < 0 OR seq < $2) ORDER BY seq DESC LIMIT $3
) page ORDER BY seq`, sessionID, before, limit)
}

const roundsScan = 1000

// MessagesRounds 按整轮边界倒序截取 seq < before 的最近一页 (至多 rounds 轮且不超过 bytes JSON 字节, 升序返回; 单轮超限时按末尾字节截断并至少保留一条, round=0 归入前轮).
func (s *Store) MessagesRounds(ctx context.Context, sessionID int64, before, rounds, bytes int) ([]session.Message, error) {
	return s.scanMessages(ctx, `WITH m AS (
  SELECT seq, round, octet_length(parts::text) + coalesce(octet_length(meta::text), 0) AS size FROM agent_messages
  WHERE session_id=$1 AND ($2 < 0 OR seq < $2) ORDER BY seq DESC LIMIT $5
), c AS (
  SELECT seq, round, sum(size) OVER (ORDER BY seq DESC) AS tail FROM m
), starts AS (
  SELECT seq, tail FROM (SELECT seq, tail, row_number() OVER (PARTITION BY round ORDER BY seq) AS first FROM c WHERE round > 0) WHERE first = 1
), ranked AS (
  SELECT seq, tail, row_number() OVER (ORDER BY seq DESC) AS n FROM starts
), cut AS (
  SELECT coalesce(
    (SELECT min(seq) FROM ranked WHERE n <= $3 AND tail <= $4),
    (SELECT min(seq) FROM c WHERE tail <= $4),
    (SELECT max(seq) FROM c)
  ) AS seq
)
SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 AND ($2 < 0 OR seq < $2) AND seq >= (SELECT seq FROM cut)
ORDER BY seq`, sessionID, before, rounds, bytes, roundsScan)
}

// MessagesRoundsAfter 按整轮边界顺序截取 seq > after 的最早一页 (截断与 round=0 归属规则同 MessagesRounds, after < 0 从头读取).
func (s *Store) MessagesRoundsAfter(ctx context.Context, sessionID int64, after, rounds, bytes int) ([]session.Message, error) {
	return s.scanMessages(ctx, `WITH m AS (
  SELECT seq, round, octet_length(parts::text) + coalesce(octet_length(meta::text), 0) AS size FROM agent_messages
  WHERE session_id=$1 AND seq > $2 ORDER BY seq LIMIT $5
), c AS (
  SELECT seq, round, size, sum(size) OVER (ORDER BY seq) - size AS head FROM m
), bounds AS (
  SELECT seq, head FROM (SELECT seq, head, row_number() OVER (PARTITION BY round ORDER BY seq) AS first FROM c WHERE round > 0)
  WHERE first = 1 AND seq > (SELECT min(seq) FROM m)
  UNION ALL SELECT max(seq) + 1, sum(size) FROM m
), ranked AS (
  SELECT seq, head, row_number() OVER (ORDER BY seq) AS n FROM bounds
), cut AS (
  SELECT coalesce(
    (SELECT max(seq) FROM ranked WHERE n <= $3 AND head <= $4),
    (SELECT max(seq) + 1 FROM c WHERE head + size <= $4),
    (SELECT min(seq) + 1 FROM c)
  ) AS seq
)
SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 AND seq > $2 AND seq < (SELECT seq FROM cut)
ORDER BY seq`, sessionID, after, rounds, bytes, roundsScan)
}

func (s *Store) scanMessages(ctx context.Context, query string, args ...any) ([]session.Message, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	return Collect(nil, rows, err, func(r Scanner) (session.Message, error) {
		var m session.Message
		var parts, meta []byte
		err := r.Scan(&m.SessionID, &m.Seq, &m.Round, &m.Role, &m.Kind, &parts, &meta, &m.CreatedAt)
		m.Parts, m.Meta = json.RawMessage(parts), json.RawMessage(meta)
		return m, err
	})
}

func nullJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}

func (s *Store) LastMessage(ctx context.Context, sessionID int64) (*session.Message, error) {
	msgs, err := s.scanMessages(ctx, `SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 ORDER BY seq DESC LIMIT 1`, sessionID)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, ErrNotFound
	}
	return &msgs[0], nil
}

// LastAssistantWithText 返回第 round 轮最后一条含非空白文本的 assistant 消息, 不存在时返回 nil.
func (s *Store) LastAssistantWithText(ctx context.Context, sessionID int64, round int) (*session.Message, error) {
	msgs, err := s.scanMessages(ctx, `SELECT `+messageCols+` FROM agent_messages m
WHERE m.session_id=$1 AND m.round=$2 AND m.role='assistant' AND `+withText+`
ORDER BY m.seq DESC LIMIT 1`, sessionID, round)
	if err != nil || len(msgs) == 0 {
		return nil, err
	}
	return &msgs[0], nil
}

// ParentAsked 报告子会话第 round 轮是否收到父会话后续消息 (排除首轮初始派生委派及被拦截输入).
func (s *Store) ParentAsked(ctx context.Context, sessionID int64, round int) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_messages m WHERE m.session_id=$1 AND m.round=$2 AND m.role='user' AND m.meta->>'input'=$3
  AND ($2 > 1 OR m.seq > (SELECT min(f.seq) FROM agent_messages f WHERE f.session_id=$1 AND f.role='user' AND f.meta->>'input'=$3)))`,
		sessionID, round, session.InputParent).Scan(&ok)
	return ok, err
}

// HookContinued 报告会话第 round 轮是否存在来自 source 且 origin.state.event 命中 events 的续跑片段.
func (s *Store) HookContinued(ctx context.Context, sessionID int64, round int, source string, events []string) (bool, error) {
	var ok bool
	p := part("p")
	err := s.q.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_messages m, `+each("m.parts", "p")+`
WHERE m.session_id=$1 AND m.round=$2 AND `+p+`->'origin'->>'source'=$3 AND `+p+`->'origin'->'state'->>'event' = ANY($4))`,
		sessionID, round, source, events).Scan(&ok)
	return ok, err
}

func (s *Store) MessageAt(ctx context.Context, sessionID int64, seq int) (*session.Message, error) {
	msgs, err := s.scanMessages(ctx, `SELECT `+messageCols+` FROM agent_messages
WHERE session_id=$1 AND seq=$2`, sessionID, seq)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, ErrNotFound
	}
	return &msgs[0], nil
}

// ToolResultExists 检查第 round 轮是否已写入指定 tool_use_id 的工具结果 (用于写入重试幂等; 仅限当前轮以避免跨轮同名 id 误判).
func (s *Store) ToolResultExists(ctx context.Context, sessionID int64, toolUseID string, round int) (bool, error) {
	p := part("p")
	var ok bool
	err := s.q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM agent_messages m, `+each("m.parts", "p")+`
WHERE m.session_id=$1 AND m.round=$3 AND m.role='user' AND `+p+`->>'type'='tool_result' AND `+p+`->>'tool_use_id'=$2)`,
		sessionID, toolUseID, round).Scan(&ok)
	return ok, err
}

// LastSeen 返回会话全历史中最近一次记录的 path 内容摘要 (见 loop.Part.Seen), 未记录时 ok 为 false.
func (s *Store) LastSeen(ctx context.Context, sessionID int64, path string) (sum string, ok bool, err error) {
	e := part("e")
	// strpos 预过滤以跳过不含 seen 的消息
	err = s.q.QueryRowContext(ctx, `
SELECT `+e+`->'seen'->>'sum' FROM agent_messages m, `+each("m.parts", "e")+`
WHERE m.session_id=$1 AND strpos(m.parts::text, '"seen"') > 0 AND json_typeof(`+e+`->'seen'->'path') = 'string' AND `+e+`->'seen'->>'path' = $2
ORDER BY m.seq DESC, e.key DESC LIMIT 1`, sessionID, path).Scan(&sum)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return sum, err == nil, err
}

// AppendParts 原地向指定消息追加 JSON 片段并重新广播, 用于在同条工具结果消息中补齐中断的工具结果.
func (s *Store) AppendParts(ctx context.Context, sessionID int64, seq int, parts json.RawMessage) (*session.Message, error) {
	// 原文拼接 JSON 数组以保持已有片段字节不变
	msgs, err := s.scanMessages(ctx, `UPDATE agent_messages SET parts = (
  left(rtrim(parts::text), -1)
  || CASE WHEN json_array_length(parts) > 0 AND json_array_length($3::json) > 0 THEN ',' ELSE '' END
  || substr(ltrim($3::text), 2)
)::json WHERE session_id=$1 AND seq=$2 RETURNING `+messageCols,
		sessionID, seq, []byte(parts))
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, ErrNotFound
	}
	m := &msgs[0]
	s.changed(func(c *Commit) { c.Messages = append(c.Messages, m) })
	return m, nil
}

type MessageTurn struct {
	Seq  int    `json:"seq"`
	Text string `json:"text"`
}

const humanInput = `m.role='user' AND m.meta->>'input'='user'`

func (s *Store) IsHumanInput(ctx context.Context, sessionID int64, seq int) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `SELECT `+humanInput+` FROM agent_messages m WHERE m.session_id=$1 AND m.seq=$2`, sessionID, seq).Scan(&ok)
	return ok, NotFound(err)
}

func (s *Store) LastHumanInput(ctx context.Context, sessionID int64) (int, error) {
	var seq *int
	if err := s.q.QueryRowContext(ctx, `SELECT max(m.seq) FROM agent_messages m WHERE m.session_id=$1 AND `+humanInput, sessionID).Scan(&seq); err != nil {
		return 0, err
	}
	if seq == nil {
		return 0, ErrNotFound
	}
	return *seq, nil
}

// MessageTurns 返回人工输入消息的摘要索引 (取前 512 字符; /name 调用 Skill 时还原为 "/name args").
func (s *Store) MessageTurns(ctx context.Context, sessionID int64) ([]MessageTurn, error) {
	p := part("p")
	rows, err := s.q.QueryContext(ctx, `SELECT m.seq, substr(COALESCE(
  (SELECT rtrim('/' || (`+p+`->'origin'->'state'->>'name') || ' ' || (`+p+`->'origin'->'state'->>'args'))
   FROM `+each("m.parts", "p")+` WHERE `+p+`->'origin'->>'source'='skills' AND `+p+`->'origin'->'state'->'args' IS NOT NULL ORDER BY p.key LIMIT 1),
  m.parts->-1->>'text', ''), 1, 512)
FROM agent_messages m
WHERE m.session_id=$1 AND `+humanInput+`
ORDER BY m.seq`, sessionID)
	return Collect([]MessageTurn{}, rows, err, func(r Scanner) (MessageTurn, error) {
		var m MessageTurn
		err := r.Scan(&m.Seq, &m.Text)
		return m, err
	})
}
