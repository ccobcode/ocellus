package runtime_test

import (
	"context"
	"testing"

	"github.com/ccobcode/ocellus/runtime"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

type stubPlugin struct{}

func (stubPlugin) ID() string { return "stub" }

func (stubPlugin) Register(r *runtime.Registrar) error {
	r.AddTool("ping", runtime.TypedTool(runtime.ToolDef{
		Description: "Health ping tool.",
		ReadOnly:    true,
	}, func(_ context.Context, _ runtime.ToolEnv, _ struct{}) runtime.ToolResult {
		return runtime.TextResult("pong")
	}))
	return nil
}

func TestOpenRegistersBuiltinPluginAndServesHandlers(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	secrets, err := runtime.PrepareSecrets(homeDir, runtime.Secrets{})
	if err != nil {
		t.Fatalf("PrepareSecrets: %v", err)
	}
	host, err := runtime.Open(ctx, runtime.Options{
		Home:        homeDir,
		DatabaseURL: storetest.Database(t),
		AuthSecret:  secrets.AuthSecret,
		Builtins:    []runtime.Plugin{stubPlugin{}},
		Changes:     runtime.NewChangesHub(),
		LookupWorkspace: func(context.Context, int64) (runtime.WorkspaceInfo, error) {
			return runtime.WorkspaceInfo{Exists: true, Name: "ws"}, nil
		},
	})
	if err != nil {
		t.Fatalf("runtime.Open: %v", err)
	}
	defer host.Close(ctx)

	if host.AgentHandler() == nil || host.EditorHandler() == nil || host.PluginsHandler() == nil {
		t.Fatal("expected non-nil runtime HTTP handlers")
	}
}
