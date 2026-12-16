package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// fallbackModel: 默认模型 1:a 额度不足, 由 2:b 接替; 记下每次 (非起标题) 调用用的模型.
type fallbackModel struct {
	mu   sync.Mutex
	used []string
}

func (m *fallbackModel) Resolve(_ context.Context, ref string) (loop.Profile, error) {
	if ref == "2:b" {
		return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, nil
	}
	return loop.Profile{Provider: 1, Model: "a", Window: 200_000}, nil
}

func (m *fallbackModel) Fallback(_ context.Context, from loop.Profile, cause error, _ int) (loop.Profile, bool) {
	if from.Model != "a" || cause == nil {
		return loop.Profile{}, false
	}
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, true
}

func (m *fallbackModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	m.mu.Lock()
	m.used = append(m.used, req.Profile.Model)
	m.mu.Unlock()
	if req.Profile.Model == "a" {
		return loop.Reply{}, &loop.FailedRequest{Err: errors.New("insufficient_quota"), Model: "a", Status: 429, Cause: "billing"}
	}
	return loop.Reply{Stop: loop.StopEnd, Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
}

// 模型故障由别的模型接替后, 会话锁定到接替模型: 会话模型改成接替模型的引用, 之后各轮直接用它, 不再回去试原模型;
// 被接替的失败请求照常记下, 关联到接替模型产出的那条回复.
func TestASessionStaysOnTheModelThatTookOver(t *testing.T) {
	db := openDB(t)
	m := &fallbackModel{}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" || got.Model != "2:b" {
		t.Fatalf("接替后正常结束并锁定到 2:b: end=%s model=%q", got.EndReason, got.Model)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	m.mu.Lock()
	used := append([]string(nil), m.used...)
	m.mu.Unlock()
	if len(used) != 3 || used[0] != "a" || used[1] != "b" || used[2] != "b" {
		t.Fatalf("第一轮 a 失败后 b 接替, 第二轮直接 b: %v", used)
	}

	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	var replies []int
	for _, msg := range msgs {
		var meta loop.MessageMeta
		if msg.Role == "assistant" && json.Unmarshal(msg.Meta, &meta) == nil {
			if meta.Model != "b" || meta.Provider != 2 {
				t.Fatalf("回复记的是接替模型: %+v", meta)
			}
			replies = append(replies, msg.Seq)
		}
	}
	list, err := e.h.FailedRequests(ctx, FailedRequestQuery{SessionID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 2 || len(list) != 1 || list[0].Seq != replies[0] || list[0].Cause != "billing" || list[0].Model != "a" {
		t.Fatalf("被接替的失败请求关联到接替后的第一条回复 %v: %+v", replies, list)
	}
}

// goneModel: 会话记下的 9:ghost 已不在任何供应商下 (Resolve 报错); replace 为真时由 2:b 接替, 并记下接替询问带来的错误与上下文估算.
type goneModel struct {
	replace bool
	mu      sync.Mutex
	used    []string
	asked   []error
}

var errGhostGone = errors.New("the model is no longer provided")

func (m *goneModel) Resolve(_ context.Context, ref string) (loop.Profile, error) {
	switch ref {
	case "9:ghost":
		return loop.Profile{}, errGhostGone
	case "2:b":
		return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, nil
	}
	return loop.Profile{Provider: 1, Model: "a", Window: 200_000}, nil
}

func (m *goneModel) Fallback(_ context.Context, from loop.Profile, cause error, _ int) (loop.Profile, bool) {
	if errors.Is(cause, errNoTitle) { // 起标题的旁路调用失败也会来问
		return loop.Profile{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, cause)
	if !m.replace || from.Provider != 9 || from.Model != "ghost" {
		return loop.Profile{}, false
	}
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, true
}

func (m *goneModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	m.mu.Lock()
	m.used = append(m.used, store.ModelRef(req.Profile.Provider, req.Profile.Model))
	m.mu.Unlock()
	return loop.Reply{Stop: loop.StopEnd, Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
}

// 会话记下的模型没了, 轮次起点就另选一个 (与接替同一套选择) 照常开轮, 并把会话锁定过去, 之后各轮直接用它.
func TestASessionWhoseModelIsGoneMovesToAnotherModel(t *testing.T) {
	db := openDB(t)
	m := &goneModel{replace: true}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one", Model: "9:ghost"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" || got.Model != "2:b" {
		t.Fatalf("另选模型后正常结束并锁定到 2:b: end=%s model=%q", got.EndReason, got.Model)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.used) != 2 || m.used[0] != "2:b" || m.used[1] != "2:b" {
		t.Fatalf("两轮都用 2:b: %v", m.used)
	}
	var withCause []error // 轮内每次调用前的检查 (cause 为 nil) 不算
	for _, cause := range m.asked {
		if cause != nil {
			withCause = append(withCause, cause)
		}
	}
	if len(withCause) != 1 || !errors.Is(withCause[0], errGhostGone) {
		t.Fatalf("只在第一轮起点带着解析的错误询问接替: %v", m.asked)
	}
}

// 没有可选的模型时仍以解析的错误结束这一轮, 会话记下的模型不动; Role 声明的模型没了 (会话自己没记下模型) 也不另选, 不把会话锁到别处.
func TestASessionWhoseModelIsGoneEndsWithTheErrorWhenNothingTakesOver(t *testing.T) {
	declared := mkRole("declared")
	declared.Model = "9:ghost"
	for _, c := range []struct {
		name, role, model, want string
		replace                 bool
	}{
		{"nothing to take over", "chat", "9:ghost", "9:ghost", false},
		{"the role declares the gone model", "declared", "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &goneModel{replace: c.replace}
			e, _ := newEnvFull(t, openDB(t), m, Config{}, nil, mkRole("chat"), declared)
			ctx := context.Background()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: c.role, Input: "one", Model: c.model})
			if err != nil {
				t.Fatal(err)
			}
			if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "api_error" || got.Model != c.want {
				t.Fatalf("以解析的错误结束, 会话的模型不动: end=%s model=%q", got.EndReason, got.Model)
			}
			msgs, _ := e.h.History(ctx, s.ID, -1, 100)
			var texts []string
			for _, msg := range msgs {
				if msg.Kind == kindError {
					texts = append(texts, string(msg.Parts))
				}
			}
			if len(texts) != 1 || !strings.Contains(texts[0], errGhostGone.Error()) {
				t.Fatalf("错误消息带着解析的错误: %v", texts)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if len(m.used) != 0 {
				t.Fatalf("没调用模型: %v", m.used)
			}
		})
	}
}
