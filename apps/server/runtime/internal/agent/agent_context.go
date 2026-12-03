package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 为 Agent 顶层会话提供工作空间说明与可用团队两类快照上下文.

func (a *agentScope) snapshots() []harness.NamedSnapshot {
	return []harness.NamedSnapshot{
		{Name: "workspace", Snapshot: workspaceContext{a}},
		{Name: "teams", Snapshot: teamsContext{a}},
	}
}

// place 返回 Agent 顶层会话的工作空间信息; 非 Agent 角色, 子会话或查询失败返回 false.
func (a *agentScope) place(ctx context.Context, o *harness.Occasion) (WorkspaceInfo, bool) {
	if o.Role.Name != role.BaseName || o.Sub() {
		return WorkspaceInfo{}, false
	}
	ws, err := a.workspace(ctx, o.Session.WorkspaceID)
	if err != nil {
		slog.Warn("resolve the Agent session's workspace for its context", "session", o.Session.ID, "err", err)
		return WorkspaceInfo{}, false
	}
	return ws, true
}

type workspaceContext struct{ a *agentScope }

func (c workspaceContext) Now(ctx context.Context, o *harness.Occasion) (any, bool) {
	ws, ok := c.a.place(ctx, o)
	if !ok {
		return nil, false
	}
	return harness.TextState(strings.TrimSpace(ws.Description)), true
}

func (workspaceContext) Diff(known json.RawMessage, now any) harness.Contribution {
	return harness.TextDiff(known, harness.TextOf(now), "The workspace this session works in is described below.", "workspace description")
}

type teamsContext struct{ a *agentScope }

func (c teamsContext) Now(ctx context.Context, o *harness.Occasion) (any, bool) {
	if _, ok := c.a.place(ctx, o); !ok {
		return nil, false
	}
	eng, err := c.a.engine()
	if err != nil {
		return nil, false
	}
	teams, err := eng.Teams(ctx, o.Session.WorkspaceID)
	if err != nil {
		slog.Warn("read the workspace teams for the session's context", "session", o.Session.ID, "err", err)
		return nil, false
	}
	entries := make([]harness.Entry, 0, len(teams))
	for _, tm := range teams {
		if !tm.Available {
			continue
		}
		line := fmt.Sprintf("#%d %s", tm.ID, tm.Name)
		if desc := clip.Runes(strings.TrimSpace(tm.Description), 120); desc != "" {
			line += ": " + desc
		}
		entries = append(entries, harness.Entry{Key: strconv.FormatInt(tm.ID, 10), Text: line})
	}
	return entries, true
}

func (teamsContext) Diff(known json.RawMessage, now any) harness.Contribution {
	cur := now.([]harness.Entry)
	was, ok := harness.KnownEntries(known)
	if !ok {
		if len(cur) == 0 {
			return harness.Contribution{}
		}
		var b strings.Builder
		b.WriteString("Working teams available in this workspace:")
		for _, e := range cur {
			fmt.Fprintf(&b, "\n- %s", e.Text)
		}
		return harness.Contribution{Parts: []loop.Part{harness.Reminder(b.String())}, Op: harness.Baseline}
	}
	added, removed, changed := harness.ListDiff(was, cur)
	if len(added)+len(removed)+len(changed) == 0 {
		return harness.Contribution{}
	}
	var b strings.Builder
	b.WriteString("Working teams in this workspace changed:")
	for _, e := range added {
		fmt.Fprintf(&b, "\n- added %s", e.Text)
	}
	for _, e := range changed {
		fmt.Fprintf(&b, "\n- updated %s", e.Text)
	}
	for _, e := range removed {
		fmt.Fprintf(&b, "\n- removed team #%s", e.Key)
	}
	return harness.Contribution{Parts: []loop.Part{harness.Reminder(b.String())}, Op: harness.Delta}
}
