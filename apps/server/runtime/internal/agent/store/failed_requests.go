package store

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// FailedRequestKinds 返回会话内失败请求的 seq -> kind (turn | compaction) 映射.
func (s *Store) FailedRequestKinds(ctx context.Context, sessionID int64) (map[int]string, error) {
	type row struct {
		seq  int
		kind string
	}
	rows, err := s.q.QueryContext(ctx, `SELECT seq, kind FROM agent_failed_requests WHERE session_id=$1`, sessionID)
	list, err := Collect(nil, rows, err, func(r Scanner) (row, error) {
		var x row
		return x, r.Scan(&x.seq, &x.kind)
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int]string, len(list))
	for _, x := range list {
		out[x.seq] = x.kind
	}
	return out, nil
}

const FailedRequestRetention = 30 * 24 * time.Hour

// FailedRequest 记录一次失败的模型请求; 列表查询省略请求/响应头与正文, 详情读取时非法 UTF-8 字节替换为 U+FFFD.
type FailedRequest struct {
	ID              int64             `json:"id"`
	SessionID       int64             `json:"session_id"`
	RootSessionID   int64             `json:"root_session_id"`
	WorkspaceID     int64             `json:"workspace_id"`
	Role            string            `json:"role"`
	Seq             int               `json:"seq"`
	Kind            string            `json:"kind"`
	Format          string            `json:"format"`
	ProviderID      int64             `json:"provider_id"` // 失败请求所用供应商的 id, 0 表示未记录 (供应商之后可能已删除)
	Model           string            `json:"model"`
	URL             string            `json:"url"`
	HTTPStatus      int               `json:"http_status"`
	RequestID       string            `json:"request_id"`
	Cause           string            `json:"cause"`
	Error           string            `json:"error"`
	Attempts        json.RawMessage   `json:"attempts"`
	RequestSize     int               `json:"request_size"`
	RequestHeaders  map[string]string `json:"request_headers,omitempty"`
	RequestBody     string            `json:"request_body,omitempty"`
	MessagesOmitted int               `json:"messages_omitted"`
	ResponseHeaders map[string]string `json:"response_headers,omitempty"`
	ResponseBody    string            `json:"response_body,omitempty"`
	ResponseSize    int64             `json:"response_size"`
	CreatedAt       time.Time         `json:"created_at"`
}

// RecordFailedRequest 写入失败请求并清理超过 FailedRequestRetention 的过期记录; 请求/响应体以 rawBytes 写入 BYTEA 列.
func (s *Store) RecordFailedRequest(ctx context.Context, f FailedRequest) error {
	reqHeaders, err := json.Marshal(orEmpty(f.RequestHeaders))
	if err != nil {
		return err
	}
	respHeaders, err := json.Marshal(orEmpty(f.ResponseHeaders))
	if err != nil {
		return err
	}
	attempts := f.Attempts
	if len(attempts) == 0 {
		attempts = json.RawMessage("[]")
	}
	if _, err := s.q.ExecContext(ctx, `
INSERT INTO agent_failed_requests (session_id, root_session_id, workspace_id, role, seq, kind, format, provider_id, model, url, http_status, request_id, cause, error,
    attempts, request_headers, request_body, messages_omitted, response_headers, response_body, response_size)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`,
		f.SessionID, f.RootSessionID, f.WorkspaceID, f.Role, f.Seq, cmp.Or(f.Kind, "turn"), f.Format, f.ProviderID, f.Model, f.URL, f.HTTPStatus,
		f.RequestID, cmp.Or(f.Cause, "other"), CleanErrorText(f.Error), attempts, json.RawMessage(reqHeaders),
		rawBytes(f.RequestBody), f.MessagesOmitted, json.RawMessage(respHeaders), rawBytes(f.ResponseBody), f.ResponseSize); err != nil {
		return err
	}
	_, err = s.q.ExecContext(ctx, `DELETE FROM agent_failed_requests WHERE created_at < $1`, time.Now().Add(-FailedRequestRetention))
	return err
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// FailedRequestQuery 定义失败请求查询条件 (默认 Limit 200, 上限 MaxListLimit).
type FailedRequestQuery struct {
	From        time.Time
	WorkspaceID int64
	SessionID   int64
	Role        string
	Limit       int
	Offset      int
}

func (q FailedRequestQuery) where() (string, []any) {
	where, args := []string{"created_at >= $1"}, []any{q.From}
	if q.WorkspaceID > 0 {
		args = append(args, q.WorkspaceID)
		where = append(where, "workspace_id = $"+strconv.Itoa(len(args)))
	}
	if q.SessionID > 0 {
		args = append(args, q.SessionID)
		where = append(where, "session_id = $"+strconv.Itoa(len(args)))
	}
	if q.Role != "" {
		args = append(args, q.Role)
		where = append(where, "role = $"+strconv.Itoa(len(args)))
	}
	return strings.Join(where, " AND "), args
}

func (s *Store) CountFailedRequests(ctx context.Context, q FailedRequestQuery) (int, error) {
	where, args := q.where()
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_failed_requests WHERE `+where, args...).Scan(&n)
	return n, err
}

// FailedRequests 倒序分页列出失败请求摘要 (省略头与正文).
func (s *Store) FailedRequests(ctx context.Context, q FailedRequestQuery) ([]FailedRequest, error) {
	where, args := q.where()
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	args = append(args, min(limit, MaxListLimit), max(q.Offset, 0))
	rows, err := s.q.QueryContext(ctx, `
SELECT id, session_id, root_session_id, workspace_id, role, seq, kind, format, provider_id, model, url, http_status, request_id, cause, error, attempts,
       octet_length(request_body), messages_omitted, response_size, created_at
FROM agent_failed_requests WHERE `+where+` ORDER BY id DESC LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)), args...)
	return Collect([]FailedRequest{}, rows, err, func(r Scanner) (FailedRequest, error) {
		var f FailedRequest
		var attempts []byte
		err := r.Scan(&f.ID, &f.SessionID, &f.RootSessionID, &f.WorkspaceID, &f.Role, &f.Seq, &f.Kind, &f.Format, &f.ProviderID, &f.Model, &f.URL, &f.HTTPStatus,
			&f.RequestID, &f.Cause, &f.Error, &attempts, &f.RequestSize, &f.MessagesOmitted, &f.ResponseSize, &f.CreatedAt)
		f.Attempts = attempts
		return f, err
	})
}

// FailedRequest 按 id 读取完整失败请求 (含头与正文); 不存在返回 ErrNotFound.
func (s *Store) FailedRequest(ctx context.Context, id int64) (*FailedRequest, error) {
	var (
		f                                 FailedRequest
		attempts, reqHeaders, respHeaders []byte
		requestBody, responseBody         []byte
	)
	err := s.q.QueryRowContext(ctx, `
SELECT id, session_id, root_session_id, workspace_id, role, seq, kind, format, provider_id, model, url, http_status, request_id, cause, error, attempts,
       request_headers, request_body, messages_omitted, response_headers, response_body, response_size, created_at
FROM agent_failed_requests WHERE id = $1`, id).Scan(&f.ID, &f.SessionID, &f.RootSessionID, &f.WorkspaceID, &f.Role, &f.Seq, &f.Kind, &f.Format,
		&f.ProviderID, &f.Model, &f.URL, &f.HTTPStatus, &f.RequestID, &f.Cause, &f.Error, &attempts, &reqHeaders, &requestBody, &f.MessagesOmitted,
		&respHeaders, &responseBody, &f.ResponseSize, &f.CreatedAt)
	if err != nil {
		return nil, NotFound(err)
	}
	f.Attempts = attempts
	if err := json.Unmarshal(reqHeaders, &f.RequestHeaders); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(respHeaders, &f.ResponseHeaders); err != nil {
		return nil, err
	}
	f.RequestSize = len(requestBody)
	f.RequestBody = strings.ToValidUTF8(string(requestBody), string(utf8.RuneError))
	f.ResponseBody = strings.ToValidUTF8(string(responseBody), string(utf8.RuneError))
	return &f, nil
}
