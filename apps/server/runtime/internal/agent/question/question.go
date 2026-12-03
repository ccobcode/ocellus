// Package question 定义 AskUserQuestion 工具的提问, 回答与状态契约.
package question

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	StatusOpen      = "open"
	StatusAnswered  = "answered"
	StatusCancelled = "cancelled"
)

var ErrInvalid = errors.New("invalid question")
var ErrConflict = errors.New("question is no longer awaiting an answer")

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}
type Question struct {
	Question    string   `json:"question"`
	Header      string   `json:"header"`
	Options     []Option `json:"options"`
	MultiSelect bool     `json:"multiSelect"`
}
type Input struct {
	Questions []Question `json:"questions"`
}
type Answers map[string]string

type Request struct {
	ID          int64      `json:"id"`
	WorkspaceID int64      `json:"workspace_id"`
	SessionID   int64      `json:"session_id"`
	ToolUseID   string     `json:"tool_use_id"`
	Questions   []Question `json:"questions"`
	Status      string     `json:"status"`
	Answers     Answers    `json:"answers,omitempty"`
	AnsweredBy  string     `json:"answered_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
}

func (in Input) Validate() error {
	if len(in.Questions) < 1 || len(in.Questions) > 4 {
		return fmt.Errorf("%w: provide 1–4 questions", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, q := range in.Questions {
		if strings.TrimSpace(q.Question) == "" || strings.TrimSpace(q.Header) == "" || seen[q.Question] {
			return fmt.Errorf("%w: question text must be unique and header must be present", ErrInvalid)
		}
		seen[q.Question] = true
		if len(q.Options) < 2 || len(q.Options) > 4 {
			return fmt.Errorf("%w: provide 2–4 options per question", ErrInvalid)
		}
		labels := map[string]bool{}
		for _, o := range q.Options {
			if strings.TrimSpace(o.Label) == "" || strings.TrimSpace(o.Description) == "" || labels[o.Label] {
				return fmt.Errorf("%w: options need unique labels and descriptions", ErrInvalid)
			}
			labels[o.Label] = true
		}
	}
	return nil
}

func (r *Request) ValidateAnswers(a Answers) error {
	if len(a) != len(r.Questions) {
		return fmt.Errorf("%w: answer every question", ErrInvalid)
	}
	for _, q := range r.Questions {
		if strings.TrimSpace(a[q.Question]) == "" {
			return fmt.Errorf("%w: missing answer for %q", ErrInvalid, q.Question)
		}
	}
	return nil
}
