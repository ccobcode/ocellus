package runtime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
	r.AddTool("where", runtime.TypedTool(runtime.ToolDef{ReadOnly: true}, func(_ context.Context, env runtime.ToolEnv, in struct {
		Panic bool `json:"panic,omitempty"`
	}) runtime.ToolResult {
		if in.Panic {
			panic("boom")
		}
		return runtime.TextResult(fmt.Sprintf("%d %d %v", env.SessionID(), env.WorkspaceID(), env.Workspace().Root() == nil))
	}))
	r.AddTool("write", runtime.TypedTool(runtime.ToolDef{}, func(context.Context, runtime.ToolEnv, struct{}) runtime.ToolResult {
		return runtime.TextResult("written")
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

	// 会话外只能调用插件的只读工具：内置工具与会写的工具不在其列，入参照样校验，工具崩溃只坏这一次调用
	var names []string
	for _, d := range host.ReadTools() {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, " "); got != "stub__ping stub__where" {
		t.Fatalf("read tools = %q", got)
	}
	for _, c := range []struct {
		tool, input, want string
		failed            bool
	}{
		{"stub__where", `{}`, "0 7 true", false},
		{"stub__where", ``, "0 7 true", false},
		{"stub__where", `{"nope":1}`, "unexpected parameter `nope`", true},
		{"stub__where", `{"panic":true}`, "failed internally: boom", true},
		{"stub__write", `{}`, "No such tool", true},
		{"Read", `{}`, "No such tool", true},
	} {
		if res := host.CallReadTool(ctx, 7, c.tool, json.RawMessage(c.input)); res.IsError != c.failed || !strings.Contains(res.Output, c.want) {
			t.Errorf("%s %s = %+v, want %q", c.tool, c.input, res, c.want)
		}
	}
}

func TestSealerKeepsHostCredentialsWithTheRuntimeKey(t *testing.T) {
	const credential = "123456789:AAE"
	a, err := runtime.NewSealer(runtime.Secrets{AuthSecret: "one-auth-secret-0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := a.Seal(credential)
	if err != nil || strings.Contains(sealed, credential) {
		t.Fatalf("got %q %v", sealed, err)
	}
	if plain, err := a.Open(sealed); err != nil || plain != credential {
		t.Fatalf("got %q %v", plain, err)
	}
	b, err := runtime.NewSealer(runtime.Secrets{AuthSecret: "two-auth-secret-0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := b.Open(sealed); err == nil {
		t.Fatalf("another key opens it as %q", plain)
	}
}
