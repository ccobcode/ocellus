package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// retryBoard 声明一个 Automator: 开关打开时建一个 planner 会话 (没有输入, 不跑轮) 并报它的重试计划.
type retryBoard struct{}

func (retryBoard) ID() string { return "rb" }

func (retryBoard) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "planner", Prompt: "plan"})
	next := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	r.AddAutomator(automator.Automator{ID: "flow", Rules: []automator.Rule{{Name: "on", On: automator.OnWake(),
		Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			return []automator.Action{
				{Type: automator.ActionStartSession, Label: "planner", Role: r.RoleName("planner"), Title: "计划"},
				{Type: automator.ActionSetRetry, Label: "planner", Attempt: 2, Max: 3, NextAt: &next},
			}, nil
		}}}})
	return nil
}

// 会话接口带着 Automator 报来的重试计划 (retry_plan): 顶层会话带, 它的子会话与不属于 Automator 的会话为 null.
func TestSessionsCarryTheRetryPlanTheirAutomatorReported(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(ctx, Deps{DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{retryBoard{}}, nil),
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) { return WorkspaceInfo{Exists: id == 7}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	req := moduleRequester(t, m)
	tm := teamOf(t, m, 7, "rb:flow", "")
	wakeTeam(t, m, tm)
	const plan = `"retry_plan":{"attempt":2,"max":3,"next_at":"2026-11-10T09:30:00Z"}`
	var planner int64
	waitUntil(t, "planner 带着重试计划", func() bool {
		_, data := req("GET", "/sessions?workspace_id=7&top_level=true", nil)
		var page struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
		}
		if json.Unmarshal(data, &page) != nil || len(page.Items) != 1 || !strings.Contains(string(data), plan) {
			return false
		}
		planner = page.Items[0].ID
		return true
	})
	child := &session.Session{WorkspaceID: 7, ParentSessionID: &planner, RootSessionID: planner, Depth: 1, Role: "rb:planner", Status: session.Stopped}
	if err := m.Store.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	if code, data := req("GET", "/sessions/"+itoa(planner), nil); code != http.StatusOK || !strings.Contains(string(data), plan) {
		t.Fatalf("会话详情带着计划: %d %s", code, data)
	}
	if code, data := req("GET", "/sessions/"+itoa(child.ID), nil); code != http.StatusOK || !strings.Contains(string(data), `"retry_plan":null`) {
		t.Fatalf("子会话没有计划: %d %s", code, data)
	}
}
