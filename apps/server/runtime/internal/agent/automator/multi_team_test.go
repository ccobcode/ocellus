package automator_test

import (
	"context"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

type multiPlugin struct {
	mu      sync.Mutex
	events  []string
	refused []string
}

func (*multiPlugin) ID() string { return "mp" }

func (p *multiPlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "alpha", Prompt: "alpha"})
	r.AddRole(role.Role{Name: "beta", Prompt: "beta"})
	onDispatch := automator.Rule{
		Name: "on-dispatch",
		On:   automator.OnDomain("mp.dispatch"),
		Do: func(_ context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			p.mu.Lock()
			p.events = append(p.events, s.Team().Name+":dispatch")
			p.mu.Unlock()
			if s.Team().Name == "Auto A" {
				return []automator.Action{
					{Type: automator.ActionStartSession, Label: "bad-role", Role: "mp:beta", Input: "forbidden"},
					{Type: automator.ActionStartSession, Label: "ok-role", Role: "mp:alpha", Input: "run"},
				}, nil
			}
			return []automator.Action{
				{Type: automator.ActionStartSession, Label: "ok-role", Role: "mp:beta", Input: "run"},
			}, nil
		},
	}
	onFailed := automator.Rule{
		Name: "on-failed",
		On:   automator.OnActionFailed(),
		Do: func(_ context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var f automator.ActionFailure
			_ = ev.Decode(&f)
			p.mu.Lock()
			p.refused = append(p.refused, s.Team().Name+":"+f.Type)
			p.mu.Unlock()
			return nil, nil
		},
	}
	rules := []automator.Rule{onDispatch, onFailed}
	r.AddAutomator(automator.Automator{ID: "a", Name: "Auto A", Roles: []string{r.RoleName("alpha")}, Rules: rules})
	r.AddAutomator(automator.Automator{ID: "b", Name: "Auto B", Roles: []string{r.RoleName("beta")}, Rules: rules})
	return nil
}

// Intra-team role boundary and team-targeted domain event routing:
//  1. A team can only start_session for its own roles (Auto A cannot schedule mp:beta).
//  2. Domain events carrying team_id route only to that team; TeamsForPlugin lists sibling teams in the workspace.
func TestMultiTeamIntraTeamRoleBoundaryAndTeamScopedEvents(t *testing.T) {
	st, ctx := setup(t), context.Background()
	mp := &multiPlugin{}
	h, eng := startWith(t, st, mp, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()

	teams, err := eng.Teams(ctx, 7)
	if err != nil || len(teams) != 2 {
		t.Fatalf("always-on workspace teams: %+v %v", teams, err)
	}
	teamA, teamB := teams[0], teams[1]

	// Team A receives a targeted event, tries mp:beta (refused) and mp:alpha (allowed).
	eng.Ingest("mp.dispatch", map[string]any{"workspace_id": 7, "team_id": teamA.ID})
	waitFor(t, "Team A processed dispatch and refused cross-team role", func() bool {
		mp.mu.Lock()
		nRef := len(mp.refused)
		mp.mu.Unlock()
		return labelSession(t, st, teamA.ID, "ok-role") > 0 && nRef == 1 && pendingEvents(t, rawDB(t)) == 0
	})
	if labelSession(t, st, teamA.ID, "bad-role") != 0 {
		t.Fatal("Auto A must not create session with Auto B's role")
	}
	if labelSession(t, st, teamB.ID, "ok-role") != 0 {
		t.Fatal("event targeted at Team A must not wake Team B")
	}
	mp.mu.Lock()
	refused := append([]string(nil), mp.refused...)
	events := append([]string(nil), mp.events...)
	mp.mu.Unlock()
	if len(refused) != 1 || refused[0] != "Auto A:start_session" {
		t.Fatalf("expected Auto A cross-team role refused, got %v", refused)
	}
	if len(events) != 1 || events[0] != "Auto A:dispatch" {
		t.Fatalf("expected only Auto A to receive team-targeted event, got %v", events)
	}

	// Scope.TeamsForPlugin lists both teams for the plugin.
	scopeA := eng.ScopeOf(7, teamA.ID, teamA.AutomatorID)
	listedTeams, err := scopeA.TeamsForPlugin(ctx, "", nil)
	if err != nil || len(listedTeams) != 2 {
		t.Fatalf("Scope.TeamsForPlugin: %+v %v", listedTeams, err)
	}
}
