package automator

import (
	"encoding/json"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// SetRetry 把规则失败与必须做成的步骤的重试改成固定的短间隔 (测试用); 返回恢复函数.
func SetRetry(attempts int, wait time.Duration) func() {
	d, p := deliverRetry, persistRetry
	deliverRetry = backoff.Policy{Initial: wait, Max: wait, Attempts: attempts}
	persistRetry = backoff.Policy{Initial: wait, Max: wait}
	return func() { deliverRetry, persistRetry = d, p }
}

// SetRuleTimeout 缩短一次规则动作的期限 (测试用); 返回恢复函数.
func SetRuleTimeout(d time.Duration) func() {
	old := ruleTimeout
	ruleTimeout = d
	return func() { ruleTimeout = old }
}

// testEvent 是测试用的领域事件: 种类由测试给, JSON 就是 data 本身.
type testEvent struct {
	kind string
	data any
}

func (e testEvent) EventKind() string { return e.kind }

func (e testEvent) MarshalJSON() ([]byte, error) { return json.Marshal(e.data) }

// Ingest 模拟内核发布了一条领域事件 (测试用).
func (e *Engine) Ingest(kind string, payload any) {
	e.OnDomainEvent(testEvent{kind: kind, data: payload})
}

// SetPassHook 设置每一遍开始时调用的口子 (测试往一遍里注入 panic); 返回恢复函数.
func SetPassHook(f func(name string)) func() {
	passHook.Store(&f)
	return func() { passHook.Store(nil) }
}

// SetPanicPause 缩短一遍 panic 之后的歇息 (测试用); 返回恢复函数.
func SetPanicPause(d time.Duration) func() {
	old := panicPause
	panicPause = d
	return func() { panicPause = old }
}

// SetHold 缩短超时之后再等多久 (stuckGrace) 与留着再投的退避 (测试用); 返回恢复函数.
func SetHold(grace, base, most time.Duration) func() {
	g, h := stuckGrace, holdBackoff
	stuckGrace, holdBackoff = grace, backoff.Policy{Initial: base, Max: most}
	return func() { stuckGrace, holdBackoff = g, h }
}
