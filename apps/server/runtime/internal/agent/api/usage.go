package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/usage"
)

// usageReport 汇总模型用量 (支持 days, tz, bucket=hour 及 scope 参数).
func (h *Handler) usageReport(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	sc := scopeOf(q)
	bucket := strings.TrimSpace(q.Get("bucket"))
	if bucket != "" && bucket != "hour" {
		q.Invalid("bucket")
	}
	tz := timeZone(q)
	if q.Fail(w) {
		return
	}
	report, err := usage.Build(r.Context(), h.Harness, usage.Query{
		From: sc.from, WorkspaceID: sc.workspaceID, SessionID: sc.sessionID, Role: sc.role, Bucket: bucket, TimeZone: tz,
	})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	report.From, report.To = sc.fromPtr, sc.to
	httpx.OK(w, report)
}

// scope 封装统计接口共用的时间与对象范围.
type scope struct {
	from, to               time.Time
	fromPtr                *time.Time // 不限时间时为 nil
	workspaceID, sessionID int64
	role                   string
}

func scopeOf(q *httpx.Params) scope {
	sc := scope{workspaceID: q.ID("workspace_id"), sessionID: q.ID("session_id"), role: strings.TrimSpace(q.Get("role"))}
	days := q.Int("days", 0)
	sc.to, sc.from = time.Now(), time.Unix(0, 0)
	if days > 0 {
		t := sc.to.Add(-time.Duration(days) * 24 * time.Hour)
		sc.from, sc.fromPtr = t, &t
	}
	return sc
}
