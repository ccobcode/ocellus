package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

func TestToolPublishOutputStreamsToSessionFeed(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	streamTool := tool.Def{
		Name: "demo__stream",
		Call: func(ctx context.Context, env tool.Env, _ json.RawMessage) tool.Result {
			env.PublishOutput(ctx, "line 1\nline 2\n")
			close(started)
			<-release
			return tool.Text("done")
		},
	}
	model := &scriptModel{
		handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
			if step == 0 {
				return call("call-stream-1", "demo__stream", "{}"), nil
			}
			return text("all done"), nil
		},
	}
	e, _ := newEnvFull(t, openDB(t), model, Config{}, []tool.Def{streamTool}, mkRole("worker", "demo__stream"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{Role: "worker", WorkspaceID: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := e.h.Subscribe(ctx, s.ID, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "run stream"}); err != nil {
		t.Fatal(err)
	}
	<-started

	var gotOutput Feedback
	deadline := time.After(5 * time.Second)
	for gotOutput.Kind == "" {
		select {
		case fb := <-sub:
			if fb.Kind == "output" {
				gotOutput = fb
			}
		case <-deadline:
			close(release)
			t.Fatal("timed out waiting for streamed output frame")
		}
	}
	close(release)
	e.waitState(t, s.ID, session.Stopped)

	if gotOutput.ToolUseID == "" || gotOutput.Output != "line 1\nline 2\n" {
		t.Fatalf("unexpected output feedback: got %+v, want non-empty ToolUseID and Output=%q", gotOutput, "line 1\nline 2\n")
	}
	msgs, err := e.h.History(context.Background(), s.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	matched := false
	for _, m := range msgs {
		if strings.Contains(string(m.Parts), gotOutput.ToolUseID) {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("streamed ToolUseID %q not found in session tool_use history", gotOutput.ToolUseID)
	}
}
