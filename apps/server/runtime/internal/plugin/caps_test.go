package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

type captureRegistrar struct{ r *Registrar }

func (p *captureRegistrar) ID() string { return "capture" }
func (p *captureRegistrar) Register(r *Registrar) error {
	p.r = r
	r.AddAutomator(contrib.Automator{ID: "flow"})
	return nil
}

// recordingHost records capability calls in memory.
type recordingHost struct {
	artifacts []contrib.Artifact
	wakes     []string
	changed   []string
}

func (h *recordingHost) CreateArtifact(_ context.Context, a *contrib.Artifact) error {
	a.ID, a.Ref = int64(len(h.artifacts)+1), fmt.Sprintf("artifact:%d", len(h.artifacts)+1)
	h.artifacts = append(h.artifacts, *a)
	return nil
}

func (h *recordingHost) Owner(context.Context, int64) (*contrib.Owner, error) { return nil, nil }

func (h *recordingHost) WorkspaceExists(context.Context, int64) (bool, error) { return true, nil }

func (h *recordingHost) Scope(int64, int64, string) (*contrib.AutomatorScope, error) {
	return nil, errors.New("no workspace view in this test")
}

func (h *recordingHost) DataChanged(pluginID string, workspaceID int64) {
	h.changed = append(h.changed, fmt.Sprintf("%s@%d", pluginID, workspaceID))
}

func (h *recordingHost) Wake(_ context.Context, automatorID string, workspaceID, _ int64) error {
	h.wakes = append(h.wakes, fmt.Sprintf("%s@%d", automatorID, workspaceID))
	return nil
}

type capabilityEnv struct{ workspaceID int64 }

func (e capabilityEnv) SessionID() int64                                     { return 1 }
func (e capabilityEnv) WorkspaceID() int64                                   { return e.workspaceID }
func (capabilityEnv) OutputLimit() int                                       { return 30_000 }
func (capabilityEnv) LastSeen(context.Context, string) (string, bool, error) { return "", false, nil }
func (capabilityEnv) PublishOutput(context.Context, string)                  {}
func (e capabilityEnv) Workspace() tool.Workspace                            { return nil }

// Host capabilities dispatch to the plugin port in the caller's workspace:
// automator.wake is available in both plugin routes and tool calls; session.stop and session.notify are refused inside automator.invoke;
// removed goal/task capabilities are unknown.
func TestCapabilitiesDispatchToTheHostPortInTheCallsWorkspace(t *testing.T) {
	host := &recordingHost{}
	capture := &captureRegistrar{}
	if _, _, err := AssembleWith(Options{Host: host}, registry(t), capture); err != nil {
		t.Fatal(err)
	}
	r, ctx := capture.r, context.Background()
	inTool := toolScope(r, capabilityEnv{workspaceID: 7}, nil)

	created, err := inTool.Call(ctx, "artifact.create", json.RawMessage(`{"workspace_id":99,"media_type":"text/plain","source":"tool:1","content":"aGVsbG8="}`))
	if err != nil {
		t.Fatal(err)
	}
	if a := created.(*contrib.Artifact); a.WorkspaceID != 7 || a.Ref != "artifact:1" || len(a.Content) != 0 || string(host.artifacts[0].Content) != "hello" {
		t.Fatalf("产物存在调用所在的工作空间, 回答不带内容: %+v / %+v", a, host.artifacts)
	}
	if _, err := inTool.Call(ctx, "automator.wake", json.RawMessage(`{"automator":"flow","workspace_id":99}`)); err != nil || len(host.wakes) != 1 || host.wakes[0] != "capture:flow@7" {
		t.Fatalf("automator.wake works in tool calls: %v %v", err, host.wakes)
	}
	inRoute := &callScope{r: r, workspaceID: 7, canWake: true}
	if _, err := inRoute.Call(ctx, "automator.wake", json.RawMessage(`{"automator":"flow","workspace_id":99}`)); err != nil || len(host.wakes) != 2 || host.wakes[1] != "capture:flow@7" {
		t.Fatalf("automator.wake works in plugin routes: %v %v", err, host.wakes)
	}
	if _, err := workspaceScope(r, 7).Call(ctx, "automator.wake", json.RawMessage(`{"automator":"flow"}`)); err == nil || !strings.Contains(err.Error(), "plugin routes and tool calls") {
		t.Fatalf("automator.wake is refused outside routes and tool calls: %v", err)
	}
	inInvoke := &callScope{r: r, workspaceID: 7, scope: &contrib.AutomatorScope{}}
	if _, err := inInvoke.Call(ctx, "session.stop", json.RawMessage(`{"session_id":1}`)); err == nil || !strings.Contains(err.Error(), "automator.invoke") {
		t.Fatalf("session.stop refused inside automator.invoke: %v", err)
	}
	if _, err := inInvoke.Call(ctx, "session.notify", json.RawMessage(`{"session_id":1,"text":"hi"}`)); err == nil || !strings.Contains(err.Error(), "automator.invoke") {
		t.Fatalf("session.notify refused inside automator.invoke: %v", err)
	}
	if _, err := workspaceScope(r, 0).Call(ctx, "artifact.create", json.RawMessage(`{}`)); err == nil {
		t.Fatal("没有调用工作空间上下文时不能自报工作空间")
	}
	if _, err := inTool.Call(ctx, "data.changed", json.RawMessage(`{"workspace_id":99}`)); err != nil || len(host.changed) != 1 || host.changed[0] != "capture@7" {
		t.Fatalf("data.changed 报调用所在的工作空间: %v %v", err, host.changed)
	}
	if _, err := workspaceScope(r, 0).Call(ctx, "data.changed", json.RawMessage(`{}`)); err == nil {
		t.Fatal("没有工作空间的调用里 data.changed 报错")
	}
	for _, gone := range []string{"goal.create", "goal.get", "task.create", "task.get", "toolCalls", "toolCall", "goal", "task", "wake",
		"workspace.get", "artifact.get", "editor.read", "git.status", "session.data.get", "session.data.patch", "session", "history", "historyBefore", "complete", "audit.createFact"} {
		if _, err := inTool.Call(ctx, gone, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "unknown host capability") {
			t.Errorf("%s 不是宿主能力: %v", gone, err)
		}
	}
}

// Every capability name is <domain>.<action> and dispatches without reporting unknown host capability.
func TestEveryCapabilityNameIsDomainDotAction(t *testing.T) {
	want := []string{"artifact.create", "automator.wake", "data.changed", "session.get", "session.history", "session.notify", "session.stop", "session.usage", "team.list", "tool_call.get", "tool_call.list"}
	if got := slices.Sorted(maps.Keys(capabilities)); !slices.Equal(got, want) {
		t.Fatalf("能力表 = %v", got)
	}
	capture := &captureRegistrar{}
	if _, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), capture); err != nil {
		t.Fatal(err)
	}
	scope := &callScope{r: capture.r, workspaceID: 7, canWake: true}
	for _, name := range want {
		if _, err := scope.Call(context.Background(), name, json.RawMessage(`{}`)); err != nil && strings.Contains(err.Error(), "unknown host capability") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
