package loop

import (
	"context"
	"errors"
	"testing"
)

var (
	modelA = Profile{Provider: 1, Model: "a", Window: 200_000, MaxOutput: 8_000}
	modelB = Profile{Provider: 2, Model: "b", Window: 200_000, MaxOutput: 8_000}
)

// models 列出脚本收到的每次请求用的模型.
func models(s *script) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reqs {
		out = append(out, r.Profile.Model)
	}
	return out
}

// 调用失败且没流出内容时问接替模型, 按新画像重发; 接替成功只通知一次, 消息记的是实际产出它的供应商与模型.
func TestAFailedCallHandsOverToTheFallbackModel(t *testing.T) {
	quota := &FailedRequest{Err: errors.New("quota"), Cause: "billing"}
	m := &script{fn: func(req Request, _ int) (Reply, error) {
		if req.Profile.Model == "a" {
			return Reply{}, quota
		}
		return say("from b"), nil
	}}
	var asked []error
	var switched []Profile
	r := runRound(t, m, func(s *Spec) {
		s.Profile = modelA
		s.Fallback = func(_ context.Context, from Profile, cause error, tokens int) (Profile, string, bool) {
			asked = append(asked, cause)
			if tokens <= 0 {
				t.Errorf("问接替时带上当前上下文估算: %d", tokens)
			}
			return modelB, "billing", from == modelA && cause != nil
		}
		s.OnSwitch = func(to Profile) { switched = append(switched, to) }
	})
	if r.res.End != EndNatural {
		t.Fatalf("接替后正常结束: %+v", r.res)
	}
	if got := models(m); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("先 a 后 b: %v", got)
	}
	if len(asked) != 2 || asked[0] != nil || !errors.Is(asked[1], quota) {
		t.Fatalf("调用前问一次, 失败后带着错误再问一次: %v", asked)
	}
	if len(switched) != 1 || switched[0] != modelB {
		t.Fatalf("接替成功通知一次: %+v", switched)
	}
	last := r.saved[len(r.saved)-1]
	if last.Meta == nil || last.Meta.Model != "b" || last.Meta.Provider != 2 {
		t.Fatalf("回复记的是接替模型: %+v", last.Meta)
	}
	if rp := last.Meta.Replaced; rp == nil || *rp != (Replaced{Provider: 1, Model: "a", Cause: "billing"}) {
		t.Fatalf("回复记下接替了谁, 为什么: %+v", rp)
	}
}

// 调用前发现原模型不可用 (冷却中) 直接换, 不先发一次注定失败的请求; 回复照样记下接替了谁与冷却原因.
func TestACallSkipsAModelThatIsCoolingDown(t *testing.T) {
	m := &script{fn: func(Request, int) (Reply, error) { return say("ok"), nil }}
	var switched []Profile
	r := runRound(t, m, func(s *Spec) {
		s.Profile = modelA
		s.Fallback = func(_ context.Context, from Profile, _ error, _ int) (Profile, string, bool) {
			return modelB, "auth", from == modelA
		}
		s.OnSwitch = func(to Profile) { switched = append(switched, to) }
	})
	if got := models(m); len(got) != 1 || got[0] != "b" || len(switched) != 1 {
		t.Fatalf("只发给 b: %v %+v", got, switched)
	}
	if rp := r.saved[len(r.saved)-1].Meta.Replaced; rp == nil || rp.Model != "a" || rp.Cause != "auth" {
		t.Fatalf("回复记下被接替的 a 与冷却原因: %+v", rp)
	}
}

// emitting 先流出一段正文再失败.
type emitting struct{ calls int }

func (e *emitting) Stream(_ context.Context, _ Request, on func(Event) error) (Reply, error) {
	e.calls++
	_ = on(Event{Kind: "text", Text: "par"})
	return Reply{}, &FailedRequest{Err: errors.New("cut"), Cause: "network"}
}

// 已经流出内容的失败不接替 (订阅方收到了半截正文); 已试过的模型不再回去试, 用最后一个错误结束.
func TestAFallbackNeverRepeatsOutputOrModels(t *testing.T) {
	e := &emitting{}
	var withCause int
	r := runRound(t, e, func(s *Spec) {
		s.Fallback = func(_ context.Context, _ Profile, cause error, _ int) (Profile, string, bool) {
			if cause != nil {
				withCause++
			}
			return modelB, "network", cause != nil
		}
	})
	if r.res.End != EndAPIError || e.calls != 1 || withCause != 0 {
		t.Fatalf("流出内容后直接失败: %+v calls=%d asked=%d", r.res, e.calls, withCause)
	}

	down := &FailedRequest{Err: errors.New("down"), Cause: "server"}
	m := &script{fn: func(Request, int) (Reply, error) { return Reply{}, down }}
	r = runRound(t, m, func(s *Spec) {
		s.Profile = modelA
		s.Fallback = func(_ context.Context, from Profile, cause error, _ int) (Profile, string, bool) {
			if cause == nil {
				return Profile{}, "", false
			}
			if from == modelA {
				return modelB, "server", true
			}
			return modelA, "server", true
		}
	})
	if got := models(m); r.res.End != EndAPIError || len(got) != 2 {
		t.Fatalf("a, b 各试一次后失败: %+v %v", r.res, got)
	}
	var fr *FailedRequest
	if !errors.As(r.res.Err, &fr) || fr.Replaced == nil || fr.Replaced.Model != "a" || fr.Replaced.Cause != "server" {
		t.Fatalf("接替模型也失败时, 错误记下它接替的是 a: %+v", fr)
	}
}
