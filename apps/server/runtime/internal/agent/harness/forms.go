package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 表单 Role 会话经 FormAdd 提交项, FormDone 结束; 表单状态由历史工具结果即时折叠 (见 Form).

const (
	formAddTool  = "FormAdd"
	formDoneTool = "FormDone"
)

var ErrNotForm = errors.New("the session is not a form session")

type formAddInput struct {
	Items []any `json:"items" jsonschema:"The form items to hand in, each one a JSON object that matches the item schema"`
}

type formRejection struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// formAddShown 记于 FormAdd 结果的 display, 供 Form 折叠时过滤被拒项.
type formAddShown struct {
	Accepted int             `json:"accepted"`
	Rejected []formRejection `json:"rejected"`
}

func formAddDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: formAddTool,
		Description: "Hand form items in to the user as you find them; call it as often as you like. Each item is checked against the item schema below: " +
			"the accepted ones join the form, the rejected ones come back with their index and the reason, so fix and resend them. " +
			"The user reviews the form after you call FormDone.",
	}, func(ctx context.Context, env tool.Env, in formAddInput) tool.Result {
		e, ok := env.(*sessionEnv)
		if !ok || e.r.Form == nil {
			return tool.Errorf("FormAdd belongs to the sessions of a form Role")
		}
		schema, err := loop.CompileInputSchema(e.r.Form.Item)
		if err != nil {
			return tool.Errorf("The form item schema does not compile: %v", err)
		}
		shown := formAddShown{Rejected: []formRejection{}}
		for i, item := range in.Items {
			raw, _ := json.Marshal(item)
			if reason := itemProblem(schema, raw); reason != "" {
				shown.Rejected = append(shown.Rejected, formRejection{Index: i, Reason: reason})
				continue
			}
			if e.r.Form.Validate != nil {
				if verr := e.r.Form.Validate(ctx, raw); verr != nil {
					shown.Rejected = append(shown.Rejected, formRejection{Index: i, Reason: verr.Error()})
					continue
				}
			}
			shown.Accepted++
		}
		display, _ := json.Marshal(shown)
		var b strings.Builder
		if len(shown.Rejected) == 0 {
			fmt.Fprintf(&b, "Accepted %d items.", shown.Accepted)
		} else {
			fmt.Fprintf(&b, "Accepted %d of %d items. Rejected:", shown.Accepted, len(in.Items))
			for _, r := range shown.Rejected {
				fmt.Fprintf(&b, "\n- items[%d]: %s", r.Index, r.Reason)
			}
		}
		return tool.Result{Output: b.String(), IsError: shown.Accepted == 0 && len(shown.Rejected) > 0, Display: display}
	})
}

func itemProblem(schema *loop.InputSchema, item json.RawMessage) string {
	err := schema.Check(item)
	var ie *loop.InputError
	if errors.As(err, &ie) {
		return strings.Join(ie.Problems, "; ")
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func formDoneDef() tool.Def {
	type input struct{}
	return tool.Typed(tool.Def{
		Name:        formDoneTool,
		Description: "Call this once the form is complete. The session ends right after this call: no further turn runs, and the user reviews the form.",
	}, func(_ context.Context, env tool.Env, _ input) tool.Result {
		if e, ok := env.(*sessionEnv); !ok || e.r.Form == nil {
			return tool.Errorf("FormDone belongs to the sessions of a form Role")
		}
		return tool.Result{Output: "The form is handed in. The session ends now.", EndRound: true}
	})
}

func formItemsText(f *role.Form) string {
	return fmt.Sprintf("\n\nItem schema:\n%s\n\nAn item whose `%s` equals an earlier item's replaces it.", f.Item, f.Key)
}

// FormStatus 为表单会话状态: running (未停止), done (已调 FormDone), failed (末轮出错), stopped (其余停止状态).
type FormStatus string

const (
	FormStatusRunning FormStatus = "running"
	FormStatusDone    FormStatus = "done"
	FormStatusFailed  FormStatus = "failed"
	FormStatusStopped FormStatus = "stopped"
)

type Form struct {
	SessionID   int64           `json:"session_id"`
	WorkspaceID int64           `json:"workspace_id"`
	Role        string          `json:"role"`
	Status      FormStatus      `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	EndedAt     *time.Time      `json:"ended_at,omitempty"`
	Key         string          `json:"key"`
	Schema      json.RawMessage `json:"schema"`
	// Items 按历史顺序折叠 FormAdd 接受项, 同 Key 后项原地替换前项.
	Items []json.RawMessage `json:"items"`
	Error string            `json:"error,omitempty"`
	// Seq 为读取表单前的末条消息 seq (无消息为 -1), 供控制台接续会话流.
	Seq int `json:"seq"`
}

// Form 折叠返回表单会话当前内容; 非表单 Role 会话返回 ErrNotForm.
func (h *Harness) Form(ctx context.Context, id int64) (*Form, error) {
	next, err := h.st.NextSeq(ctx, id)
	if err != nil {
		return nil, err
	}
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	r, ok := h.catalog.Role(s.Role)
	if !ok || r.Form == nil {
		return nil, ErrNotForm
	}
	calls, err := h.st.ToolOutcomes(ctx, id, []string{formAddTool, formDoneTool})
	if err != nil {
		return nil, err
	}
	f := &Form{SessionID: s.ID, WorkspaceID: s.WorkspaceID, Role: s.Role, CreatedAt: s.CreatedAt, Key: r.Form.Key, Schema: r.Form.Item,
		Items: []json.RawMessage{}, Seq: next - 1}
	done := false
	at := map[string]int{}
	for _, c := range calls {
		if c.IsError {
			continue
		}
		if c.Tool == formDoneTool {
			done = true
			continue
		}
		for _, item := range acceptedItems(c.Input, c.Display) {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(item, &fields)
			key := string(fields[f.Key])
			if i, seen := at[key]; seen {
				f.Items[i] = item
				continue
			}
			at[key] = len(f.Items)
			f.Items = append(f.Items, item)
		}
	}
	switch {
	case s.Status != session.Stopped:
		f.Status = FormStatusRunning
	case done:
		f.Status = FormStatusDone
	case s.ErroredAt != nil:
		f.Status, f.Error = FormStatusFailed, s.Error
	default:
		f.Status = FormStatusStopped
	}
	if f.Status != FormStatusRunning {
		rounds, err := h.st.LatestRound(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(rounds) > 0 {
			f.EndedAt = rounds[0].EndedAt
		}
	}
	return f, nil
}

func acceptedItems(input, display json.RawMessage) []json.RawMessage {
	var in struct {
		Items []json.RawMessage `json:"items"`
	}
	var shown formAddShown
	if json.Unmarshal(input, &in) != nil || json.Unmarshal(display, &shown) != nil {
		return nil
	}
	rejected := map[int]bool{}
	for _, r := range shown.Rejected {
		rejected[r.Index] = true
	}
	var out []json.RawMessage
	for i, item := range in.Items {
		if !rejected[i] {
			out = append(out, item)
		}
	}
	return out
}
