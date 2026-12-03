package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// Artifact 逐字节保存原始内容, 宿主算 hash 与引用; 工作空间删除时一起删.
func TestArtifactIsStoredByteExactAndGoesWithItsWorkspace(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	content := []byte(`{"text":"\u0000"}`)
	a := &session.Artifact{WorkspaceID: 7, MediaType: "application/json", Source: "test", Content: content}
	if err := st.CreateArtifact(ctx, a); err != nil {
		t.Fatal(err)
	}
	wantHash := fmt.Sprintf("%x", sha256.Sum256(content))
	if a.ID <= 0 || a.Ref != fmt.Sprintf("artifact:%d", a.ID) || a.SHA256 != wantHash || a.Size != len(content) {
		t.Fatalf("Artifact 元数据: %+v", a)
	}
	var got []byte
	if err := st.q.QueryRowContext(ctx, `SELECT content FROM agent_artifacts WHERE workspace_id=7 AND id=$1`, a.ID).Scan(&got); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("原始字节必须逐字保留: %q %v", got, err)
	}
	if err := st.DeleteWorkspaceArtifacts(ctx, 7); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_artifacts WHERE id=$1`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("工作空间清理后不应保留 Artifact: %d %v", n, err)
	}
}
