package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

const MaxArtifactBytes = 32 << 20

var ErrArtifactInvalid = errors.New("invalid artifact")

// CreateArtifact 校验并持久化原始内容, 自动计算 SHA256, Size 与 Ref.
func (s *Store) CreateArtifact(ctx context.Context, a *session.Artifact) error {
	if a == nil || a.WorkspaceID <= 0 || strings.TrimSpace(a.MediaType) == "" || len(a.Content) > MaxArtifactBytes {
		return ErrArtifactInvalid
	}
	a.SHA256 = fmt.Sprintf("%x", sha256.Sum256(a.Content))
	a.Size = len(a.Content)
	err := s.q.QueryRowContext(ctx, `
INSERT INTO agent_artifacts (workspace_id, media_type, sha256, source, content)
VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`,
		a.WorkspaceID, a.MediaType, a.SHA256, a.Source, rawBytes(a.Content)).Scan(&a.ID, &a.CreatedAt)
	if err == nil {
		a.Ref = fmt.Sprintf("artifact:%d", a.ID)
	}
	return err
}

func (s *Store) DeleteWorkspaceArtifacts(ctx context.Context, workspaceID int64) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM agent_artifacts WHERE workspace_id=$1`, workspaceID)
	return err
}
