package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// fallbackModel: 默认模型 1:a 额度不足, 由 2:b 接替 (bFails 时 b 也以请求有误失败); 记下每次 (非起标题) 调用用的模型.
type fallbackModel struct {
	bFails bool
	mu     sync.Mutex
	used   []string
}

func (m *fallbackModel) Resolve(_ context.Context, ref string) (loop.Profile, error) {
	if ref == "2:b" {
		return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, nil
	}
	return loop.Profile{Provider: 1, Model: "a", Window: 200_000}, nil
}

func (m *fallbackModel) Fallback(_ context.Context, from loop.Profile, cause error, _ int) (loop.Profile, string, bool) {
	if from.Model != "a" || cause == nil {
		return loop.Profile{}, "", false
	}
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, "billing", true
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
	if m.bFails {
		return loop.Reply{}, &loop.FailedRequest{Err: errors.New("the conversation is too long"), Provider: 2, Model: "b", Status: 400, Cause: "invalid_request"}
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
	var replaced []*loop.Replaced
	for _, msg := range msgs {
		var meta loop.MessageMeta
		if msg.Role == "assistant" && json.Unmarshal(msg.Meta, &meta) == nil {
			if meta.Model != "b" || meta.Provider != 2 {
				t.Fatalf("回复记的是接替模型: %+v", meta)
			}
			replies = append(replies, msg.Seq)
			replaced = append(replaced, meta.Replaced)
		}
	}
	if len(replaced) != 2 || replaced[0] == nil || *replaced[0] != (loop.Replaced{Provider: 1, Model: "a", Cause: "billing"}) || replaced[1] != nil {
		t.Fatalf("只有接替后的第一条回复记下接替了谁, 为什么: %+v", replaced)
	}
	list, err := e.h.FailedRequests(ctx, FailedRequestQuery{SessionID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 2 || len(list) != 1 || list[0].Seq != replies[0] || list[0].Cause != "billing" || list[0].Model != "a" {
		t.Fatalf("被接替的失败请求关联到接替后的第一条回复 %v: %+v", replies, list)
	}
}

// 接替上来的模型也失败时, 错误消息记下失败的接替模型与它接替的模型, 控制台据此说明这一轮为什么用了另一个模型.
func TestAFailedTakeoverNamesTheModelItReplaced(t *testing.T) {
	m := &fallbackModel{bFails: true}
	e, _ := newEnvFull(t, openDB(t), m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "api_error" || got.ErrorModel != "b" {
		t.Fatalf("以接替模型的错误结束: end=%s model=%q", got.EndReason, got.ErrorModel)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	last := msgs[len(msgs)-1]
	var meta loop.MessageMeta
	if last.Kind != kindError || json.Unmarshal(last.Meta, &meta) != nil || meta.Model != "b" || meta.Provider != 2 ||
		meta.Replaced == nil || *meta.Replaced != (loop.Replaced{Provider: 1, Model: "a", Cause: "billing"}) {
		t.Fatalf("错误消息记下 b 接替了额度不足的 a: %s %s", last.Kind, last.Meta)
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

func (m *goneModel) Fallback(_ context.Context, from loop.Profile, cause error, _ int) (loop.Profile, string, bool) {
	if errors.Is(cause, errNoTitle) { // 起标题的旁路调用失败也会来问
		return loop.Profile{}, "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, cause)
	if !m.replace || from.Provider != 9 || from.Model != "ghost" {
		return loop.Profile{}, "", false
	}
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, "billing", true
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

// auxModel: 旁路调用 (Complete) 的模型端口. 模型 a 先冷却 (cooling) 或调用时失败 (fail), 由 b 接替; 记下每次调用用的模型与接替询问.
type auxModel struct {
	cooling, fail, replace bool
	mu                     sync.Mutex
	used                   []string
	asked                  []error
	tokens                 []int
}

func (m *auxModel) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Provider: 1, Model: "a", Window: 200_000, ThinkingOff: "disabled"}, nil
}

func (m *auxModel) Fallback(_ context.Context, from loop.Profile, cause error, tokens int) (loop.Profile, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked, m.tokens = append(m.asked, cause), append(m.tokens, tokens)
	if from.Model != "a" || !m.replace || cause == nil && !m.cooling {
		return loop.Profile{}, "", false
	}
	m.cooling = true
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000, ThinkingOff: "disabled"}, "server", true
}

func (m *auxModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	m.mu.Lock()
	m.used = append(m.used, req.Profile.Model)
	m.mu.Unlock()
	if req.Profile.Model == "a" && m.fail {
		return loop.Reply{}, &loop.FailedRequest{Err: errors.New("insufficient_quota"), Model: "a", Status: 429, Cause: "billing"}
	}
	return loop.Reply{Stop: loop.StopEnd, Parts: []loop.Part{{Type: "text", Text: "ok from " + req.Profile.Model}}, Usage: loop.Usage{Input: 7}}, nil
}

// 旁路调用 (会话标题, WebFetch 抽取) 与会话轮次一样绕开故障的模型: 调用前该模型在冷却中就直接换用接替模型, 调用失败且原因可接替时接替一次再调;
// 接替只管这一次调用: 不记失败请求, 不改会话的模型, 用量记接替模型; 没有可接替的模型时报原来的错误, 并且只调了一次.
func TestACompletionGoesAroundAFailingModel(t *testing.T) {
	for _, c := range []struct {
		name string
		m    *auxModel
		want string // 回复
		used []string
	}{
		{"cooling before the call", &auxModel{cooling: true, replace: true}, "ok from b", []string{"b"}},
		{"failing, replaced once", &auxModel{fail: true, replace: true}, "ok from b", []string{"a", "b"}},
		{"failing, nothing to take over", &auxModel{fail: true}, "", []string{"a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := openDB(t)
			e, _ := newEnvFull(t, db, c.m, Config{}, nil, mkRole("chat"))
			ctx := context.Background()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := e.h.Complete(ctx, Completion{SessionID: s.ID, Kind: "caller", Prompt: strings.Repeat("draft ", 100)})
			if (err == nil) != (c.want != "") || out != c.want || (err != nil && !strings.Contains(err.Error(), "insufficient_quota")) {
				t.Fatalf("回复 %q, 错误 %v", out, err)
			}
			c.m.mu.Lock()
			defer c.m.mu.Unlock()
			if !slices.Equal(c.m.used, c.used) {
				t.Fatalf("调用的模型: %v, want %v", c.m.used, c.used)
			}
			for _, tokens := range c.m.tokens {
				if tokens < 100 {
					t.Fatalf("接替询问带着提示词的 token 估算: %v", c.m.tokens)
				}
			}
			if len(c.m.asked) == 0 || c.m.asked[0] != nil {
				t.Fatalf("先问一次调用前的检查 (cause 为 nil): %v", c.m.asked)
			}
			if list, err := e.h.FailedRequests(ctx, FailedRequestQuery{SessionID: s.ID}); err != nil || len(list) != 0 {
				t.Fatalf("旁路调用不记失败请求: %+v, %v", list, err)
			}
			if got, err := e.h.st.Session(ctx, s.ID); err != nil || got.Model != "" {
				t.Fatalf("会话的模型不动: %q, %v", got.Model, err)
			}
			var model string
			if err := db.QueryRow(`SELECT model FROM agent_usage WHERE session_id = $1 ORDER BY id DESC LIMIT 1`, s.ID).Scan(&model); c.want != "" && (err != nil || model != "b") {
				t.Fatalf("用量记接替的模型: %q, %v", model, err)
			}
		})
	}
}
