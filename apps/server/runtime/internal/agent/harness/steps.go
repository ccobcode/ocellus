package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

// 每个会话独立维护步骤清单, 状态独立于会话生命周期; 单轮结束时全员 completed 的清单整份删除.

func stepCreateDef() tool.Def {
	type input struct {
		Subject     string         `json:"subject" jsonschema:"Step title"`
		Description string         `json:"description,omitempty" jsonschema:"Step details"`
		ActiveForm  string         `json:"activeForm,omitempty" jsonschema:"Label shown while the step is in progress"`
		Metadata    map[string]any `json:"metadata,omitempty"`
	}
	return tool.Typed(tool.Def{
		Name:        "StepCreate",
		Description: "Create a step in this session's list. The initial status is pending. Returns the step id. When a message round ends, the entire list is deleted if all its steps are completed; otherwise the whole list is retained.",
	}, func(_ context.Context, env tool.Env, in input) tool.Result {
		e := env.(*sessionEnv)
		if strings.TrimSpace(in.Subject) == "" {
			return tool.Errorf("subject must not be empty")
		}
		t := &session.Step{SessionID: e.s.ID, Subject: in.Subject, Description: in.Description, ActiveForm: in.ActiveForm, Metadata: in.Metadata}
		if err := e.h.st.CreateStep(background(), t); err != nil {
			return tool.Errorf("Could not create the step: %v", err)
		}
		e.h.publishSteps(e.s.ID)
		return tool.Text(fmt.Sprintf("Step #%d created successfully: %s", t.ID, t.Subject))
	})
}

type stepUpdateInput struct {
	StepID       tool.ID        `json:"stepId" jsonschema:"Step id"`
	Status       *string        `json:"status,omitempty"`
	Subject      *string        `json:"subject,omitempty"`
	Description  *string        `json:"description,omitempty"`
	ActiveForm   *string        `json:"activeForm,omitempty"`
	Owner        *string        `json:"owner,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	AddBlocks    []tool.ID      `json:"addBlocks,omitempty" jsonschema:"Ids of the steps this step blocks"`
	AddBlockedBy []tool.ID      `json:"addBlockedBy,omitempty" jsonschema:"Ids of the steps that block this step"`
}

func (stepUpdateInput) RefineSchema(s *jsonschema.Schema) {
	s.Properties["status"].Enum = []any{session.StepPending, session.StepInProgress, session.StepCompleted, "deleted"}
}

func stepUpdateDef() tool.Def {
	return tool.Typed(tool.Def{
		Name:        "StepUpdate",
		Description: "Update a step in this session's list. Only supplied fields change. Status is pending, in_progress or completed; deleted removes the step. Dependencies are linked on both steps. Metadata keys are merged; a null value removes a key.",
	}, func(_ context.Context, env tool.Env, in stepUpdateInput) tool.Result {
		e := env.(*sessionEnv)
		id := int(in.StepID)
		t, err := e.h.st.Step(background(), e.s.ID, id)
		if err != nil {
			return tool.Errorf("No step %d", id)
		}
		if in.Status != nil && *in.Status == "deleted" {
			if err := e.h.st.DeleteStep(background(), e.s.ID, id); err != nil {
				return tool.Errorf("Could not delete the step: %v", err)
			}
			e.h.publishSteps(e.s.ID)
			return tool.Text(fmt.Sprintf("Deleted step #%d", id))
		}
		patch := store.StepPatch{Subject: in.Subject, Description: in.Description, ActiveForm: in.ActiveForm, Status: in.Status, Owner: in.Owner, Metadata: in.Metadata}
		for _, v := range in.AddBlocks {
			patch.AddBlocks = append(patch.AddBlocks, int(v))
		}
		for _, v := range in.AddBlockedBy {
			patch.AddBlockedBy = append(patch.AddBlockedBy, int(v))
		}
		if patch.Subject != nil && strings.TrimSpace(*patch.Subject) == "" {
			return tool.Errorf("subject must not be empty")
		}
		err = e.h.st.UpdateStep(background(), e.s.ID, id, patch)
		if err != nil {
			return tool.Errorf("Could not update the step: %v", err)
		}
		e.h.publishSteps(e.s.ID)
		if in.Status != nil {
			t.Status = *in.Status
		}
		return tool.Text(fmt.Sprintf("Updated step #%d (%s)", t.ID, t.Status))
	})
}

func stepListDef() tool.Def {
	return tool.Typed(tool.Def{
		Name:        "StepList",
		Description: "List this session's steps with their status, owner and incomplete dependencies.",
		ReadOnly:    true,
	}, func(_ context.Context, env tool.Env, _ struct{}) tool.Result {
		e := env.(*sessionEnv)
		steps, err := e.h.st.Steps(background(), e.s.ID)
		if err != nil {
			return tool.Errorf("Could not read the plan: %v", err)
		}
		if len(steps) == 0 {
			return tool.Text("No steps found")
		}
		open := map[int]bool{}
		for _, t := range steps {
			if t.Status != session.StepCompleted {
				open[t.ID] = true
			}
		}
		var b strings.Builder
		for _, t := range steps {
			fmt.Fprintf(&b, "#%d [%s] %s", t.ID, t.Status, t.Subject)
			if t.Owner != "" {
				fmt.Fprintf(&b, " (owner: %s)", t.Owner)
			}
			var blocked []string
			for _, d := range t.BlockedBy {
				if open[d] {
					blocked = append(blocked, "#"+strconv.Itoa(d))
				}
			}
			if len(blocked) > 0 {
				fmt.Fprintf(&b, " (blocked by %s)", strings.Join(blocked, ", "))
			}
			b.WriteByte('\n')
		}
		return tool.Text(strings.TrimSpace(b.String()))
	})
}

func stepGetDef() tool.Def {
	type input struct {
		StepID tool.ID `json:"stepId" jsonschema:"Step id"`
	}
	return tool.Typed(tool.Def{
		Name:        "StepGet",
		Description: "Read one step in full by id (description, status, dependencies).",
		ReadOnly:    true,
	}, func(_ context.Context, env tool.Env, in input) tool.Result {
		e := env.(*sessionEnv)
		id := int(in.StepID)
		t, err := e.h.st.Step(background(), e.s.ID, id)
		if errors.Is(err, store.ErrNotFound) {
			return tool.Text("null")
		}
		if err != nil {
			return tool.Errorf("No step %d", id)
		}
		out, _ := json.MarshalIndent(map[string]any{
			"id": t.ID, "subject": t.Subject, "description": t.Description, "status": t.Status,
			"activeForm": t.ActiveForm, "blocks": t.Blocks, "blockedBy": t.BlockedBy,
			"owner": t.Owner, "metadata": t.Metadata,
		}, "", "  ")
		return tool.Text(string(out))
	})
}

func (h *Harness) publishSteps(sessionID int64) {
	if steps, err := h.st.Steps(background(), sessionID); err == nil {
		h.say(Feedback{Kind: "steps", SessionID: sessionID, Steps: steps})
	}
}
