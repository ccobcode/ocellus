package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// Home overview returns workspace and failed-session readings; workspace includes expert count.
func TestOverviewHasWorkspaceAndSessionReadings(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Catalog: cat, Overview: func(context.Context) (*OverviewCounts, error) {
		return &OverviewCounts{Workspaces: 3, Running: 2, RunningIDs: []int64{7, 8}, FailedSessions: 1}, nil
	}})
	w := do(h, "GET", "/overview", "")
	want := `{"code":200,"message":"success","data":{` +
		`"workspace":{"total":3,"running":2,"running_ids":[7,8],"experts":1},` +
		`"session":{"failed":1}}}`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("概况: %d\n%s\n想要\n%s", w.Code, w.Body.String(), want)
	}
	empty := newHandler(t, Deps{})
	if w := do(empty, "GET", "/overview", ""); !strings.Contains(w.Body.String(), `"running_ids":[],"experts":0`) {
		t.Fatalf("没有在跑的工作空间时是空数组: %s", w.Body.String())
	}
	broken := newHandler(t, Deps{Overview: func(context.Context) (*OverviewCounts, error) { return nil, errors.New("库坏了") }})
	if w := do(broken, "GET", "/overview", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("读不出来: %d", w.Code)
	}
}
