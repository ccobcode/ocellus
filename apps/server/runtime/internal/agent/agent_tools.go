package agent

import (
	"context"
	"encoding/json"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

const (
	listedMost       = 50
	descriptionRunes = 200
)

func listResult[T any](workspaceID int64, items []T) tool.Result {
	total := len(items)
	if total > listedMost {
		items = items[total-listedMost:]
	}
	out := map[string]any{"items": items, "total": total}
	if workspaceID > 0 {
		out["workspace_id"] = workspaceID
	}
	return toolJSON(out)
}

func agentTools(a *agentScope) []tool.Def {
	return []tool.Def{teamListDef(a)}
}

func teamListDef(a *agentScope) tool.Def {
	return tool.Typed(tool.Def{
		Name:        teamListTool,
		Description: "List all available working teams in this session's workspace (id, key, name, description, template). Read-only.",
		ReadOnly:    true,
	}, func(ctx context.Context, env tool.Env, _ struct{}) tool.Result {
		eng, err := a.engine()
		if err != nil {
			return tool.Errorf("%v", err)
		}
		ws := env.WorkspaceID()
		teams, err := eng.Teams(ctx, ws)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		type item struct {
			ID          int64  `json:"id"`
			Key         string `json:"key"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Template    string `json:"template,omitempty"`
		}
		items := make([]item, 0, len(teams))
		for _, tm := range teams {
			if !tm.Available {
				continue
			}
			items = append(items, item{
				ID: tm.ID, Key: tm.Key, Name: tm.Name, Description: clip.Runes(tm.Description, descriptionRunes),
				Template: tm.Template,
			})
		}
		return listResult(ws, items)
	})
}

func toolJSON(v any) tool.Result {
	raw, err := json.Marshal(v)
	if err != nil {
		return tool.Errorf("%v", err)
	}
	return tool.Text(string(raw))
}
