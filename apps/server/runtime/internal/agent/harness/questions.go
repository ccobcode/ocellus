package harness

import (
	"context"
	"encoding/json"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

// askInput 沿用 Claude Code AskUserQuestion 的字段说明与条数约束.
type askInput question.Input

func (askInput) RefineSchema(s *jsonschema.Schema) {
	questions := s.Properties["questions"]
	questions.Description = "Questions to ask the user (1-4 questions)"
	questions.MinItems, questions.MaxItems = jsonschema.Ptr(1), jsonschema.Ptr(4)
	q := questions.Items.Properties
	q["question"].Description = `The complete question to ask the user. Should be clear, specific, and end with a question mark. Example: "Which library should we use for date formatting?" If multiSelect is true, phrase it accordingly, e.g. "Which features do you want to enable?"`
	q["header"].Description = `Very short label displayed as a chip/tag (max 12 chars). Examples: "Auth method", "Library", "Approach".`
	q["options"].Description = "The available choices for this question. Must have 2-4 options. Each option should be a distinct, mutually exclusive choice (unless multiSelect is enabled). There should be no 'Other' option, that will be provided automatically."
	q["options"].MinItems, q["options"].MaxItems = jsonschema.Ptr(2), jsonschema.Ptr(4)
	q["multiSelect"].Description = "Set to true to allow the user to select multiple options instead of just one. Use when choices are not mutually exclusive."
	q["multiSelect"].Default = json.RawMessage(`false`)
	o := q["options"].Items.Properties
	o["label"].Description = "The display text for this option that the user will see and select. Should be concise (1-5 words) and clearly describe the choice."
	o["description"].Description = "Explanation of what this option means or what will happen if chosen. Useful for providing context about trade-offs or implications."
}

func askUserQuestionDef() tool.Def {
	return tool.Typed(tool.Def{
		Name:        "AskUserQuestion",
		Description: "Ask the user questions during execution to clarify requirements, gather preferences, or choose between approaches. Provide 1–4 questions, each with 2–4 options. Users can always provide a custom answer. Set multiSelect when multiple options can apply. This tool waits for the user's answers. Tool permissions are handled separately by the runtime.",
	}, func(ctx context.Context, env tool.Env, in askInput) tool.Result {
		e := env.(*sessionEnv)
		q, err := e.h.st.CreateUserQuestion(ctx, e.s.ID, loop.ToolUseIDFrom(ctx), question.Input(in))
		if err != nil {
			return tool.Errorf("%v", err)
		}
		return tool.Result{Pending: &tool.Wait{Kind: waitQuestion, IDs: []int64{q.ID}}}
	})
}

// AnswerUserQuestion 记录提问答复并唤醒会话; 非待答状态返回 question.ErrConflict.
func (h *Harness) AnswerUserQuestion(ctx context.Context, id int64, answers question.Answers, by string) (*question.Request, error) {
	q, err := h.st.AnswerUserQuestion(ctx, id, answers, by)
	if err != nil {
		return nil, err
	}
	h.wake(q.SessionID)
	return q, nil
}
