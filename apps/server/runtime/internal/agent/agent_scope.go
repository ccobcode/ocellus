package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// agentScope 为 BaseRole 在运行时追加当前工作空间的 TeamList 工具.

type agentScope struct {
	lookup  func(ctx context.Context, workspaceID int64) (WorkspaceInfo, error)
	figures *overviewFigures
}

const teamListTool = "TeamList"

func (a *agentScope) Role(ctx context.Context, s *session.Session, r *role.Role) *role.Role {
	if r.Name != role.BaseName {
		return r
	}
	if _, err := a.workspace(ctx, s.WorkspaceID); err != nil {
		slog.Warn("resolve the Agent scope tools; this round runs without them", "session", s.ID, "err", err)
		return r
	}
	return role.WithTools(r, teamListTool)
}

func (a *agentScope) workspace(ctx context.Context, workspaceID int64) (WorkspaceInfo, error) {
	if a.lookup == nil {
		return WorkspaceInfo{Exists: true}, nil
	}
	ws, err := a.lookup(ctx, workspaceID)
	switch {
	case err != nil:
		return WorkspaceInfo{}, fmt.Errorf("could not read workspace %d: %w", workspaceID, err)
	case !ws.Exists:
		return WorkspaceInfo{}, fmt.Errorf("workspace %d does not exist", workspaceID)
	}
	return ws, nil
}

func (a *agentScope) engine() (*automator.Engine, error) {
	if a.figures == nil || a.figures.engine == nil {
		return nil, errors.New("teams are not ready yet")
	}
	return a.figures.engine, nil
}
