package harness

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type (
	FailedRequest      = store.FailedRequest
	FailedRequestQuery = store.FailedRequestQuery
)

// FailedRequests 分页列出失败模型请求摘要 (不含请求/响应头与正文).
func (h *Harness) FailedRequests(ctx context.Context, q FailedRequestQuery) ([]FailedRequest, error) {
	return h.st.FailedRequests(ctx, q)
}

func (h *Harness) CountFailedRequests(ctx context.Context, q FailedRequestQuery) (int, error) {
	return h.st.CountFailedRequests(ctx, q)
}

// FailedRequest 读取单条失败模型请求完整现场 (含请求/响应头与正文).
func (h *Harness) FailedRequest(ctx context.Context, id int64) (*FailedRequest, error) {
	return h.st.FailedRequest(ctx, id)
}

// recordFailedRequest 在结束轮事务内经保存点 (tx.Optional) 记录 API 错误请求现场并关联错误消息; 写入失败仅回滚该保存点并记日志.
func (h *Harness) recordFailedRequest(tx *store.Tx, s *session.Session, cause error, errMsg *session.Message) {
	var fr *loop.FailedRequest
	if !errors.As(cause, &fr) {
		return
	}
	attempts, err := json.Marshal(fr.Attempts)
	if err == nil {
		err = tx.Optional(background(), func() error {
			return tx.RecordFailedRequest(background(), store.FailedRequest{
				SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, Seq: errMsg.Seq, Kind: fr.Kind,
				Format: fr.Format, Model: fr.Model, URL: fr.URL, HTTPStatus: fr.Status, RequestID: fr.RequestID, Cause: fr.Cause,
				Error: cause.Error(), Attempts: attempts, RequestHeaders: fr.RequestHeaders, RequestBody: string(fr.RequestBody),
				MessagesOmitted: fr.MessagesOmitted, ResponseHeaders: fr.ResponseHeaders, ResponseBody: string(fr.ResponseBody),
				ResponseSize: fr.ResponseSize,
			})
		})
	}
	if err != nil {
		slog.Warn("record the failed model request", "session", s.ID, "err", err)
	}
}
