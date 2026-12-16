package modelport

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

func failed(cause string) error { return &loop.FailedRequest{Err: errors.New(cause), Cause: cause} }

// 默认模型是模型优先级的第一个; 没排进优先级的模型按供应商与模型的配置顺序排在后面, 失效的引用不算.
func TestTheDefaultModelIsTheFirstInThePriority(t *testing.T) {
	st := openStore(t)
	port := &Port{Store: st, Key: make([]byte, 32)}
	ctx := context.Background()
	key := "sk"
	a, err := port.SaveProvider(ctx, &Provider{Name: "A", Kind: "openai", Models: []Model{{ID: "a1"}, {ID: "a2"}}}, &key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := port.SaveProvider(ctx, &Provider{Name: "B", Kind: "openai", Models: []Model{{ID: "b1"}}}, &key)
	if err != nil {
		t.Fatal(err)
	}
	def := func() string {
		t.Helper()
		pr, err := port.Resolve(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		return Ref(pr.Provider, pr.Model)
	}
	if got := def(); got != Ref(a.ID, "a1") {
		t.Fatalf("没排优先级时取第一个供应商的第一个模型: %s", got)
	}
	port.SetPriority([]string{"99:gone", Ref(b.ID, "b1"), Ref(a.ID, "a1")})
	if got := def(); got != Ref(b.ID, "b1") {
		t.Fatalf("失效引用跳过, 取优先级第一个: %s", got)
	}
	all, _ := st.Providers(ctx)
	var refs []string
	for _, c := range order(all, port.priorityList()) {
		refs = append(refs, c.ref())
	}
	if want := []string{Ref(b.ID, "b1"), Ref(a.ID, "a1"), Ref(a.ID, "a2")}; !slices.Equal(refs, want) {
		t.Fatalf("排序 %v, 想要 %v", refs, want)
	}
}

// 模型故障时由别的模型接替: 别名相同的优先 (哪怕优先级更低), 其余按优先级从高到低; 冷却中, 没有 API Key 与
// 上下文窗口装不下的跳过; 请求本身有误不接替. 冷却期内新的调用在发出前就换走; 供应商改了配置 (如换 Key) 即解除冷却.
func TestAFailingModelHandsOverToTheSameAliasThenThePriority(t *testing.T) {
	st := openStore(t)
	port := &Port{Store: st, Key: make([]byte, 32)}
	ctx := context.Background()
	key, none := "sk", ""
	save := func(name string, apiKey *string, models ...Model) *Provider {
		t.Helper()
		p, err := port.SaveProvider(ctx, &Provider{Name: name, Kind: "openai", Models: models}, apiKey)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := save("A", &key, Model{ID: "opus", Name: "Opus"}, Model{ID: "mini", Name: "Mini", ContextWindow: 8_000})
	b := save("B", &key, Model{ID: "anthropic/opus", Name: "Opus"})
	c := save("C", &none, Model{ID: "opus", Name: "Opus"})
	d := save("D", &key, Model{ID: "gpt", Name: "GPT"})
	aOpus, aMini, bOpus, dGPT := Ref(a.ID, "opus"), Ref(a.ID, "mini"), Ref(b.ID, "anthropic/opus"), Ref(d.ID, "gpt")
	port.SetPriority([]string{aOpus, dGPT, aMini, bOpus, Ref(c.ID, "opus")})

	profile := func(ref string) loop.Profile {
		t.Helper()
		pr, err := port.Resolve(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		return pr
	}
	next := func(from string, cause error, tokens int) string {
		t.Helper()
		pr, ok := port.Fallback(ctx, profile(from), cause, tokens)
		if !ok {
			return ""
		}
		return Ref(pr.Provider, pr.Model)
	}

	if got := next(aOpus, nil, 0); got != "" {
		t.Fatalf("没冷却的模型调用前不换: %q", got)
	}
	if got := next(aOpus, failed("billing"), 0); got != bOpus {
		t.Fatalf("额度不足先换同别名 (C 没有 Key 跳过): %q", got)
	}
	if got := next(bOpus, failed("rate_limit"), 0); got != dGPT {
		t.Fatalf("同别名都不可用时按优先级 (A 的 Opus 冷却中): %q", got)
	}
	if got := next(aOpus, nil, 0); got != dGPT {
		t.Fatalf("冷却中的模型在调用前就换走: %q", got)
	}
	if got := next(dGPT, failed("invalid_request"), 0); got != "" {
		t.Fatalf("请求本身有误不接替: %q", got)
	}
	if got := next(dGPT, nil, 0); got != "" {
		t.Fatalf("不接替的错误不冷却: %q", got)
	}
	if got := next(dGPT, failed("server"), 10_000); got != "" {
		t.Fatalf("上下文窗口装不下的模型不接替: %q", got)
	}
	if got := next(dGPT, nil, 0); got != aMini {
		t.Fatalf("窗口够用时可以接替: %q", got)
	}
	if _, err := port.SaveProvider(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	if got := next(aOpus, nil, 0); got != "" {
		t.Fatalf("供应商改了配置即解除冷却: %q", got)
	}
}
