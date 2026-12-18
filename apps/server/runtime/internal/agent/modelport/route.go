package modelport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// choice 为一个可调用的模型 (供应商 + 其下的模型).
type choice struct {
	prov *store.LLMProvider
	m    *store.LLMModel
}

func (c choice) ref() string { return store.ModelRef(c.prov.ID, c.m.ID) }

// alias 为模型别名 (未填时为模型 id); 别名相同的模型互为接替.
func (c choice) alias() string {
	if n := strings.TrimSpace(c.m.Name); n != "" {
		return n
	}
	return c.m.ID
}

// order 按模型优先级 (模型引用, 从高到低) 排列全部模型: 未列出的模型按供应商顺序与供应商内顺序排在其后,
// 失效与重复引用忽略. 首项即默认模型.
func order(all []*store.LLMProvider, priority []string) []choice {
	var listed []choice
	byRef := map[string]choice{}
	for _, p := range all {
		for i := range p.Models {
			c := choice{p, &p.Models[i]}
			if _, dup := byRef[c.ref()]; !dup {
				byRef[c.ref()] = c
				listed = append(listed, c)
			}
		}
	}
	out := make([]choice, 0, len(listed))
	taken := map[string]bool{}
	for _, ref := range priority {
		if c, ok := byRef[ref]; ok && !taken[ref] {
			taken[ref] = true
			out = append(out, c)
		}
	}
	for _, c := range listed {
		if !taken[c.ref()] {
			out = append(out, c)
		}
	}
	return out
}

// 故障模型的冷却时长: 鉴权失败持续到供应商配置变更 (见 cooldown.updated); 其余 (含额度不足, 充值后几分钟内自动回到原模型) 为暂时故障.
const (
	coolAuth  = 24 * time.Hour
	coolOther = 5 * time.Minute
)

// cooldown 为模型故障后的冷却期与故障原因; updated 为冷却时供应商的修改时间, 供应商随后被修改 (如换了 API Key) 即解除冷却.
type cooldown struct {
	until   time.Time
	updated time.Time
	cause   string
}

// Fault 为冷却中模型的故障原因 (loop.FailureCauses 之一) 与预计恢复时间, 供控制台标出.
type Fault struct {
	Cause string    `json:"cause"`
	Until time.Time `json:"until"`
}

// failure 归类可由其他模型接替的故障, 返回原因与冷却时长: 鉴权, 额度, 限流, 服务端, 网络, 超时, 残缺响应 (重试已用尽),
// 以及模型不存在 (404); 请求本身有误 (参数, 上下文超窗) 换模型也会失败, 不接替.
func failure(err error) (string, time.Duration, bool) {
	if errors.Is(err, errModelGone) {
		return "", coolOther, true
	}
	var fr *loop.FailedRequest
	if !errors.As(err, &fr) {
		return "", 0, false
	}
	switch fr.Cause {
	case "auth":
		return fr.Cause, coolAuth, true
	case "billing", "rate_limit", "server", "network", "timeout", "malformed":
		return fr.Cause, coolOther, true
	}
	if fr.Status == http.StatusNotFound {
		return fr.Cause, coolOther, true
	}
	return "", 0, false
}

// SetPriority 更新模型优先级 (运行设置 model.priority).
func (p *Port) SetPriority(priority []string) {
	p.mu.Lock()
	p.priority = slices.Clone(priority)
	p.mu.Unlock()
}

func (p *Port) priorityList() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.priority
}

func (p *Port) cool(c choice, d time.Duration, cause string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cooling == nil {
		p.cooling = map[string]cooldown{}
	}
	p.cooling[c.ref()] = cooldown{until: time.Now().Add(d), updated: c.prov.UpdatedAt, cause: cause}
}

// fault 返回模型的冷却记录; 到期或供应商已修改时清除记录并返回 false.
func (p *Port) fault(c choice) (cooldown, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cd, ok := p.cooling[c.ref()]
	if !ok {
		return cooldown{}, false
	}
	if time.Now().Before(cd.until) && cd.updated.Equal(c.prov.UpdatedAt) {
		return cd, true
	}
	delete(p.cooling, c.ref())
	return cooldown{}, false
}

// Fault 报告供应商下的模型是否在冷却 (故障) 中.
func (p *Port) Fault(prov *Provider, m *Model) (Fault, bool) {
	cd, ok := p.fault(choice{prov, m})
	return Fault{Cause: cd.cause, Until: cd.until}, ok
}

// Recover 解除模型 (模型引用, 见 Resolve) 的冷却, 下次调用直接用它: 用户手动恢复或在会话里选定该模型时调用.
// 没有模型在冷却时直接返回, 不读库.
func (p *Port) Recover(ctx context.Context, ref string) error {
	p.mu.Lock()
	idle := len(p.cooling) == 0
	p.mu.Unlock()
	if idle {
		return nil
	}
	prov, m, err := p.model(ctx, ref)
	if err != nil {
		return err
	}
	p.mu.Lock()
	delete(p.cooling, choice{prov, m}.ref())
	p.mu.Unlock()
	return nil
}

// anyCooling 不读库判断是否可能有模型处于冷却期, 供每次调用前的检查快速放行.
func (p *Port) anyCooling(ref string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.cooling[ref]
	return ok
}

// Fallback 选出接替 from 的模型, 并返回接替原因 (from 的故障原因). cause 非空时为 from 刚发生的调用错误: 可接替的故障 (见 failure) 先将 from 冷却,
// 其余错误不接替; from 已不在任何供应商下 (Resolve 报的 errModelGone) 时没有可冷却的, 直接选出接替. cause 为空时为调用前检查: from 不在冷却期内则不接替.
// 接替顺序为与 from 别名相同的模型在前, 其余在后, 各按模型优先级从高到低; 跳过冷却中, 缺 API Key,
// 以及上下文窗口不大于 tokens (当前上下文 token 估算, 0 不限) 的模型. 无可用模型时返回 false.
func (p *Port) Fallback(ctx context.Context, from loop.Profile, cause error, tokens int) (loop.Profile, string, bool) {
	fromRef := store.ModelRef(from.Provider, from.Model)
	var why string
	var cool time.Duration
	if cause != nil {
		w, d, ok := failure(cause)
		if !ok {
			return loop.Profile{}, "", false
		}
		why, cool = w, d
	} else if !p.anyCooling(fromRef) {
		return loop.Profile{}, "", false
	}
	all, err := p.Store.Providers(ctx)
	if err != nil {
		slog.Warn("list the model providers for a fallback", "err", err)
		return loop.Profile{}, "", false
	}
	ordered := order(all, p.priorityList())
	alias := from.Model
	if i := slices.IndexFunc(ordered, func(c choice) bool { return c.ref() == fromRef }); i >= 0 {
		if cool > 0 {
			p.cool(ordered[i], cool, why)
		} else if cd, ok := p.fault(ordered[i]); ok {
			why = cd.cause
		} else {
			return loop.Profile{}, "", false
		}
		alias = ordered[i].alias()
	}
	same := func(c choice) bool { return c.alias() == alias }
	for _, pass := range []func(choice) bool{same, func(c choice) bool { return !same(c) }} {
		for _, c := range ordered {
			if _, down := p.fault(c); !pass(c) || c.ref() == fromRef || c.prov.APIKeyEnc == "" || down {
				continue
			}
			pr, err := profileOf(c.prov, c.m)
			if err != nil || tokens > 0 && pr.Window <= tokens {
				continue
			}
			return pr, why, true
		}
	}
	return loop.Profile{}, "", false
}
