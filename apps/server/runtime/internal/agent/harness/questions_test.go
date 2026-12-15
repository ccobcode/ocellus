package harness

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
)

const questionInput = `{"questions":[{"question":"Which database?","header":"Database","options":[{"label":"PostgreSQL","description":"Shared service"},{"label":"SQLite","description":"Local file"}],"multiSelect":false}]}`

func TestAskUserQuestionResumesOriginalCall(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	model := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("ask", "AskUserQuestion", questionInput), nil
		}
		return text("continued"), nil
	}}
	e, _ := newEnvFull(t, db, model, Config{DefaultRoundTimeout: 300 * time.Millisecond}, nil, mkRole("worker", "AskUserQuestion"))
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	var q *question.Request
	waitFor(t, "question is suspended", func() bool {
		list, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusOpen)
		ss, _ := e.h.Session(ctx, s.ID)
		if len(list) != 1 || ss == nil || !ss.Suspended() {
			return false
		}
		q = list[0]
		return ss.DeadlineAt == nil
	})
	time.Sleep(350 * time.Millisecond)
	a := question.Answers{"Which database?": "PostgreSQL"}
	if _, err := e.h.AnswerUserQuestion(ctx, q.ID, a, "user"); err != nil {
		t.Fatal(err)
	}
	done := e.waitRoundsDone(t, s.ID, 1)
	if done.EndReason != "natural" || !strings.Contains(e.historyText(t, s.ID), `"Which database?":"PostgreSQL"`) {
		t.Fatalf("answer did not resume tool: %+v\n%s", done, e.historyText(t, s.ID))
	}
	if _, err := e.h.AnswerUserQuestion(ctx, q.ID, a, "user"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := e.h.AnswerUserQuestion(ctx, q.ID, question.Answers{"Which database?": "SQLite"}, "user"); !errors.Is(err, question.ErrConflict) {
		t.Fatalf("conflicting response: %v", err)
	}
	if list, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusOpen); len(list) != 0 {
		t.Fatal("answered question remains in inbox")
	}
}

func TestAskUserQuestionCancellation(t *testing.T) {
	ctx := context.Background()
	e, _ := newEnvFull(t, openDB(t), &scriptModel{handler: func(_ string, _ loop.Request, _ int) (loop.Reply, error) {
		return call("ask", "AskUserQuestion", questionInput), nil
	}}, Config{}, nil, mkRole("worker", "AskUserQuestion"))
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "go"})
	var q *question.Request
	waitFor(t, "question", func() bool {
		list, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusOpen)
		ss, _ := e.h.Session(ctx, s.ID)
		if len(list) != 1 || !ss.Suspended() {
			return false
		}
		q = list[0]
		return true
	})
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.AnswerUserQuestion(ctx, q.ID, question.Answers{"Which database?": "SQLite"}, "user"); !errors.Is(err, question.ErrConflict) {
		t.Fatalf("late answer: %v", err)
	}
	list, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusCancelled)
	if len(list) != 1 {
		t.Fatal("cancelled question was not settled")
	}
}

func TestAskUserQuestionSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	e, cat := newEnvFull(t, openDB(t), &scriptModel{handler: func(_ string, _ loop.Request, _ int) (loop.Reply, error) {
		return call("ask", "AskUserQuestion", questionInput), nil
	}}, Config{}, nil, mkRole("worker", "AskUserQuestion"))
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "go"})
	var q *question.Request
	waitFor(t, "question suspended", func() bool {
		list, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusOpen)
		ss, _ := e.h.Session(ctx, s.ID)
		if len(list) != 1 || !ss.Suspended() {
			return false
		}
		q = list[0]
		return true
	})
	e.h.Close(ctx)
	// Harness 已关闭, 内存里没有在等的单元: 回答直接落库, 重启后续跑.
	if _, err := e.st.AnswerUserQuestion(ctx, q.ID, question.Answers{"Which database?": "SQLite"}, "alice"); err != nil {
		t.Fatal(err)
	}
	h, err := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("resumed"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	if err := h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	next := &env{h: h, st: e.st}
	done := next.waitRoundsDone(t, s.ID, 1)
	if done.EndReason != "natural" || !strings.Contains(next.historyText(t, s.ID), `"Which database?":"SQLite"`) {
		t.Fatalf("lost answer after restart: %+v", done)
	}
}
