package harness

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// ToolCallRecord 为按 tool_use_id 配对的只读工具调用视图, 供插件核对执行日志.
type ToolCallRecord = store.ToolCallRecord

type ToolCallRecordQuery struct {
	SessionID int64
	// IncludeDescendants 包含派生子会话的调用记录.
	IncludeDescendants bool
	// After 为上一页末尾记录的 cursor, 空串从头开始.
	After string
	// Limit <= 0 时取 DefaultToolCallRecords, 上限 MaxToolCallRecords.
	Limit int
}

const (
	// ToolCallOutputLimit 为单条记录 output 的 Unicode 字符上限, 覆盖默认 Config.MaxToolOutput (30000).
	ToolCallOutputLimit    = 32_000
	DefaultToolCallRecords = 50
	MaxToolCallRecords     = 200
)

var ErrBadCursor = errors.New("after is not a cursor given by the tool call records")

// ToolCallRecords 分页读取已有结果的工具调用记录 (按结果写入时间排序), 会话不存在返回 ErrNotFound.
func (h *Harness) ToolCallRecords(ctx context.Context, q ToolCallRecordQuery) ([]ToolCallRecord, error) {
	if _, err := h.st.Session(ctx, q.SessionID); err != nil {
		return nil, err
	}
	var after *store.RecordPos
	if q.After != "" {
		pos, err := parseCursor(q.After)
		if err != nil {
			return nil, err
		}
		after = &pos
	}
	ids := []int64{q.SessionID}
	if q.IncludeDescendants {
		desc, err := h.st.Descendants(ctx, q.SessionID)
		if err != nil {
			return nil, err
		}
		for _, d := range desc {
			ids = append(ids, d.ID)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultToolCallRecords
	}
	list, err := h.st.ToolCallRecords(ctx, ids, after, min(limit, MaxToolCallRecords))
	if err != nil {
		return nil, err
	}
	for i := range list {
		finishRecord(&list[i])
	}
	return list, nil
}

// ToolCallRecord 按 tool_use_id 读取最新一条已有结果的调用记录, 缺失返回 ErrNotFound.
func (h *Harness) ToolCallRecord(ctx context.Context, sessionID int64, toolUseID string) (*ToolCallRecord, error) {
	if _, err := h.st.Session(ctx, sessionID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(toolUseID) == "" {
		return nil, fmt.Errorf("%w: tool_use_id is required", ErrNotFound)
	}
	r, err := h.st.ToolCallRecord(ctx, sessionID, toolUseID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: session #%d has no tool call with tool_use_id %q (or it has no result yet)", ErrNotFound, sessionID, toolUseID)
	}
	if err != nil {
		return nil, err
	}
	finishRecord(r)
	return r, nil
}

func finishRecord(r *ToolCallRecord) {
	if out := []rune(r.Output); len(out) > ToolCallOutputLimit {
		r.Output, r.Truncated = string(out[:ToolCallOutputLimit]), true
	}
	r.Cursor = fmt.Sprintf("%d.%d.%d.%d", r.At.UnixMicro(), r.SessionID, r.Seq, r.Ord)
}

func parseCursor(c string) (store.RecordPos, error) {
	parts := strings.Split(c, ".")
	if len(parts) != 4 {
		return store.RecordPos{}, fmt.Errorf("%w: %q", ErrBadCursor, c)
	}
	var n [4]int64
	for i, p := range parts {
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return store.RecordPos{}, fmt.Errorf("%w: %q", ErrBadCursor, c)
		}
		n[i] = v
	}
	return store.RecordPos{At: time.UnixMicro(n[0]), SessionID: n[1], Seq: int(n[2]), Ord: int(n[3])}, nil
}
