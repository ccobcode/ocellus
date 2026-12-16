package modelport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/secret"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// 模型端口把运行时配置 (期限, 重试) 交给适配器: 供应商挂住不返回时, 单次调用在配置的空闲超时内报错, 不会一直等到本轮的运行超时.
func TestThePortPassesTheRuntimeConfigToTheAdapter(t *testing.T) {
	st := openStore(t)
	key := make([]byte, 32)
	enc, err := secret.Encrypt(key, "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(done)
	ctx := context.Background()
	if _, err := st.SaveProvider(ctx, &store.LLMProvider{Name: "p", Kind: "openai", BaseURL: srv.URL, APIKeyEnc: enc,
		Models: []store.LLMModel{{ID: "m", Name: "m", IsDefault: true}}}, true); err != nil {
		t.Fatal(err)
	}
	port := &Port{Store: st, Key: key, LLM: LLMConfig{IdleTimeout: 200 * time.Millisecond, MaxRetries: -1}}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second) // 相当于本轮的运行超时
	defer cancel()
	profile, err := port.Resolve(ctx, "m")
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err = port.Stream(runCtx, loop.Request{Profile: profile}, func(loop.Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "went idle") {
		t.Fatalf("空闲超时报错: %v", err)
	}
	if d := time.Since(began); d > 3*time.Second {
		t.Fatalf("在配置的空闲超时内报错, 不拖到运行超时: %v", d)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("不是运行超时: %v", err)
	}
}

// 入口层不碰密钥: 保存供应商时模型端口加密 API Key (库里只有密文), nil 保留原密钥, 空串清掉; 查询模型时没给密钥就用已保存的 (在端口里解密).
func TestThePortOwnsTheEncryptionOfProviderKeys(t *testing.T) {
	st := openStore(t)
	key := make([]byte, 32)
	port := &Port{Store: st, Key: key}
	ctx := context.Background()
	str := func(s string) *string { return &s }

	saved, err := port.SaveProvider(ctx, &Provider{Name: "p", Kind: "openai", BaseURL: "http://x",
		Models: []Model{{ID: "m", Name: "m", IsDefault: true}}}, str("sk-secret"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := port.GetProvider(ctx, saved.ID)
	if err != nil || got.APIKeyEnc == "" || strings.Contains(got.APIKeyEnc, "sk-secret") {
		t.Fatalf("库里只该有密文: %+v %v", got, err)
	}
	if plain, err := secret.Decrypt(key, got.APIKeyEnc); err != nil || plain != "sk-secret" {
		t.Fatalf("密文应能用主密钥解开: %q %v", plain, err)
	}

	renamed := *saved
	renamed.Name = "renamed"
	if _, err := port.SaveProvider(ctx, &renamed, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := port.GetProvider(ctx, saved.ID); got.Name != "renamed" || got.APIKeyEnc == "" {
		t.Fatalf("nil 保留原来的密钥: %+v", got)
	}
	if _, err := port.SaveProvider(ctx, &renamed, str("")); err != nil {
		t.Fatal(err)
	}
	if got, _ := port.GetProvider(ctx, saved.ID); got.APIKeyEnc != "" {
		t.Fatalf("空串清掉密钥: %+v", got)
	}
}

// Stream 按画像里的供应商 id 取凭据: 两个供应商有同名的模型时, 用的是画像所属的那一家 (不按模型 id 重新解析);
// 这一轮的推理强度原样送到供应商.
func TestStreamTakesTheCredentialsOfTheProfilesProvider(t *testing.T) {
	st := openStore(t)
	key := make([]byte, 32)
	port := &Port{Store: st, Key: key}
	ctx := context.Background()
	serve := func(hits *atomic.Value) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			hits.Store(r.Header.Get("Authorization") + " " + string(body))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
		}))
	}
	var first, second atomic.Value
	one, two := serve(&first), serve(&second)
	defer one.Close()
	defer two.Close()
	save := func(name, url, apiKey string) *Provider {
		p, err := port.SaveProvider(ctx, &Provider{Name: name, Kind: "openai", BaseURL: url, Models: []Model{{ID: "m", Name: "m"}}}, &apiKey)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	save("one", one.URL, "sk-one")
	b := save("two", two.URL, "sk-two")
	if _, err := port.Stream(ctx, loop.Request{Profile: loop.Profile{Provider: b.ID, Format: "openai", Model: "m"}, Effort: "high"}, func(loop.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	got, _ := second.Load().(string)
	if first.Load() != nil || !strings.HasPrefix(got, "Bearer sk-two ") || !strings.Contains(got, `"reasoning_effort":"high"`) {
		t.Fatalf("用画像所属的供应商与它的密钥, 推理强度原样送到: first=%v second=%s", first.Load(), got)
	}
}

// 同一模型配在两个供应商下 (类型, 地址, 模型 id 与名称都相同, 只有供应商名称与密钥不同): "<供应商 id>:<模型 id>" 引用选哪家就用哪家的密钥,
// 解析出的画像拼回同一个引用 (子会话据此继承); 裸模型 id (Role 声明) 与供应商已删除的引用取首个列出该模型的供应商; 模型 id 自身可含冒号.
func TestAModelRefKeepsItsProviderWhenTwoProvidersListTheSameModel(t *testing.T) {
	st := openStore(t)
	port := &Port{Store: st, Key: make([]byte, 32)}
	ctx := context.Background()
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	save := func(name, apiKey string) *Provider {
		p, err := port.SaveProvider(ctx, &Provider{Name: name, Kind: "openai", BaseURL: srv.URL,
			Models: []Model{{ID: "gpt-x", Name: "GPT-X"}, {ID: "llama3:8b", Name: "Llama"}}}, &apiKey)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, b := save("账号 A", "sk-a"), save("账号 B", "sk-b")
	keyOf := func(ref string) string {
		t.Helper()
		pr, err := port.Resolve(ctx, ref)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		auth.Store("")
		if _, err := port.Stream(ctx, loop.Request{Profile: pr}, func(loop.Event) error { return nil }); err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		return auth.Load().(string)
	}
	for ref, want := range map[string]string{
		Ref(a.ID, "gpt-x"):     "Bearer sk-a",
		Ref(b.ID, "gpt-x"):     "Bearer sk-b",
		Ref(b.ID, "llama3:8b"): "Bearer sk-b",
		"gpt-x":                "Bearer sk-a",
		"llama3:8b":            "Bearer sk-a",
	} {
		if got := keyOf(ref); got != want {
			t.Errorf("%s: 用了 %q, 想要 %q", ref, got, want)
		}
	}
	if pr, err := port.Resolve(ctx, Ref(b.ID, "gpt-x")); err != nil || Ref(pr.Provider, pr.Model) != Ref(b.ID, "gpt-x") {
		t.Fatalf("画像拼回原引用: %+v %v", pr, err)
	}
	if err := port.DeleteProvider(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := keyOf(Ref(b.ID, "gpt-x")); got != "Bearer sk-a" {
		t.Fatalf("供应商删除后引用回落到仍列出该模型的供应商: %q", got)
	}
	if _, err := port.Resolve(ctx, Ref(a.ID, "nope")); err == nil {
		t.Fatal("没有供应商列出的模型应报错")
	}
}

// 画像里供应商行没填的项取格式的默认值, 填了的覆盖默认值 (导入的思考写法里空串是"没有", 也覆盖默认值).
func TestResolveFillsTheFormatDefaults(t *testing.T) {
	st := openStore(t)
	key := make([]byte, 32)
	port := &Port{Store: st, Key: key}
	ctx := context.Background()
	apiKey := "sk"
	no, none, betweenTools := false, "", "between_tools"
	for _, p := range []*Provider{
		{Name: "a", Kind: "anthropic", Models: []Model{{ID: "claude-plain"}, {ID: "claude-set", ContextWindow: 1_000_000, MaxTokens: 128_000,
			Images: &no, ThinkingOn: &none, ThinkingOff: &betweenTools}}},
		{Name: "o", Kind: "openai", Models: []Model{{ID: "gpt-plain"}, {ID: "gpt-set", ContextWindow: 400_000, MaxTokens: 32_000}}},
	} {
		if _, err := port.SaveProvider(ctx, p, &apiKey); err != nil {
			t.Fatal(err)
		}
	}
	for model, want := range map[string]loop.Profile{
		"claude-plain": {Format: "anthropic", Window: 200_000, MaxOutput: 64_000, Images: true, PDF: true, ThinkingOn: "adaptive"},
		"claude-set":   {Format: "anthropic", Window: 1_000_000, MaxOutput: 128_000, PDF: true, ThinkingOff: "between_tools"},
		"gpt-plain":    {Format: "openai", Window: 128_000},
		"gpt-set":      {Format: "openai", Window: 400_000, MaxOutput: 32_000},
	} {
		got, err := port.Resolve(ctx, model)
		if err != nil {
			t.Fatal(err)
		}
		want.Provider, want.Model = got.Provider, model
		if got != want || got.Provider == 0 {
			t.Errorf("%s: %+v, want %+v", model, got, want)
		}
	}
}

func TestProbingModelsUsesTheSavedKeyAndMarksUpstreamFailures(t *testing.T) {
	st := openStore(t)
	key := make([]byte, 32)
	port := &Port{Store: st, Key: key}
	ctx := context.Background()
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer sk-saved" {
			http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"m-1","object":"model"}]}`))
	}))
	defer srv.Close()
	saved, err := port.SaveProvider(ctx, &Provider{Name: "p", Kind: "openai", BaseURL: srv.URL,
		Models: []Model{{ID: "m", Name: "m", IsDefault: true}}}, func() *string { s := "sk-saved"; return &s }())
	if err != nil {
		t.Fatal(err)
	}

	models, err := port.ProbeModels(ctx, "openai", srv.URL, "", saved.ID)
	if err != nil || len(models) != 1 || models[0].ID != "m-1" {
		t.Fatalf("没给密钥用已保存的: %+v %v (Authorization %v)", models, err, auth.Load())
	}
	// 复用已存密钥时只发往已存地址, 请求方传入的地址不参与
	models, err = port.ProbeModels(ctx, "anthropic", "http://127.0.0.1:1", "", saved.ID)
	if err != nil || len(models) != 1 {
		t.Fatalf("复用已存密钥应发往已存地址: %+v %v", models, err)
	}
	_, err = port.ProbeModels(ctx, "openai", srv.URL, "sk-wrong", 0)
	var upstream *UpstreamError
	if !errors.As(err, &upstream) {
		t.Fatalf("供应商那边拒绝应是 UpstreamError: %v", err)
	}
	if _, err = port.ProbeModels(ctx, "openai", srv.URL, "", saved.ID+1000); err == nil || errors.As(err, &upstream) {
		t.Fatalf("查不到供应商不是 UpstreamError: %v", err)
	}
}
