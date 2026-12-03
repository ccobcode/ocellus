package contrib

import (
	"context"
	"errors"
	"github.com/ccobcode/ocellus/runtime/internal/changes"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// EngineHost 通过 Automator 引擎与 Artifact 存储实现 Host 端口; 原地重装配沿用同一引擎.
type EngineHost struct {
	Changes   *changes.Hub
	Engine    func() *automator.Engine
	Artifacts interface {
		CreateArtifact(ctx context.Context, a *Artifact) error
	}
}

var _ Host = (*EngineHost)(nil)

var errEngineNotReady = errors.New("the Automator engine is not ready yet")

func (p *EngineHost) DataChanged(pluginID string, workspaceID int64) {
	p.Changes.Publish(changes.Fact{Topic: changes.TopicPlugin, Plugin: pluginID, Workspace: workspaceID})
}

func (p *EngineHost) Scope(workspaceID, teamID int64, automatorID string) (*automator.Scope, error) {
	e := p.Engine()
	if e == nil {
		return nil, errEngineNotReady
	}
	return e.ScopeOf(workspaceID, teamID, automatorID), nil
}

func (p *EngineHost) WorkspaceExists(ctx context.Context, workspaceID int64) (bool, error) {
	e := p.Engine()
	if e == nil {
		return false, errEngineNotReady
	}
	if e.LookupWorkspace == nil {
		return true, nil
	}
	ws, err := e.LookupWorkspace(ctx, workspaceID)
	return ws.Exists, err
}

func (p *EngineHost) Owner(ctx context.Context, sessionID int64) (*automator.Owner, error) {
	e := p.Engine()
	if e == nil {
		return nil, nil
	}
	return e.OwnerOf(ctx, sessionID)
}

func (p *EngineHost) Wake(ctx context.Context, automatorID string, workspaceID, teamID int64) error {
	e := p.Engine()
	if e == nil {
		return errEngineNotReady
	}
	return e.Wake(ctx, automatorID, workspaceID, teamID)
}

func (p *EngineHost) CreateArtifact(ctx context.Context, a *Artifact) error {
	return p.Artifacts.CreateArtifact(ctx, a)
}
