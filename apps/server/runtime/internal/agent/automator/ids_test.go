package automator_test

import (
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// Automator 的 id 与规则名限定字符集, 拼键用的分隔符都在字符集之外 —— 不会有两组不同的 (id, 规则名) 拼出同一把键.
func TestAutomatorIDsAndRuleNamesAreRestrictedToAKeySafeCharset(t *testing.T) {
	rule := func(name string) automator.Rule {
		return automator.Rule{Name: name, On: automator.OnDomain("t.x"), Do: actions()}
	}
	for _, id := range []string{"x", "a:", ":x", "a:b:c", "A:x", "a:X", "a:x/y", "a:x|y", "a:x y", "a:x#1", "a:x@1", "a:-x", "1a:x", "a_b:x", "a:汉字"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: id}); err == nil {
			t.Errorf("id %q 应被拒绝", id)
		}
	}
	for _, id := range []string{"a:x", "audit:audit", "a-b:c_d-9", "p:0"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: id}); err != nil {
			t.Errorf("id %q 应被接受: %v", id, err)
		}
	}
	for _, name := range []string{"b/c", "b|c", "b:c", "b c", "B", ".b", "-b", "b#1", "b@1", "规则"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x", Rules: []automator.Rule{rule(name)}}); err == nil {
			t.Errorf("规则名 %q 应被拒绝", name)
		}
	}
	for _, name := range []string{"b", "report-after-planner", "a_b", "9x"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x", Rules: []automator.Rule{rule(name)}}); err != nil {
			t.Errorf("规则名 %q 应被接受: %v", name, err)
		}
	}
	// ("p:a", "b/c") 与 ("p:a/b", "c") 按 "/" 拼出的是同一把 "p:a/b/c" —— 两组都被拒绝.
	if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "p:a", Rules: []automator.Rule{rule("b/c")}}); err == nil {
		t.Error(`("p:a", "b/c") 应被拒绝`)
	}
	if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "p:a/b", Rules: []automator.Rule{rule("c")}}); err == nil {
		t.Error(`("p:a/b", "c") 应被拒绝`)
	}
}

// 装配时校验: Plugin 声明的 Automator 短 id 带非法字符, 在装配阶段就报错.
func TestAssembleRejectsAAutomatorIDWithForbiddenCharacters(t *testing.T) {
	for _, short := range []string{"a/b", "a|b", "A", "a:b", "a b"} {
		_, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), badIDPlugin{short})
		if err == nil {
			t.Errorf("短 id %q 应在装配时被拒绝", short)
		}
	}
	if _, automators, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), badIDPlugin{"ok_id-1"}); err != nil || len(automators) != 1 || automators[0].ID != "badid:ok_id-1" {
		t.Errorf("合法的短 id: %v, %v", automators, err)
	}
}

// 规则名在装配时校验 (NewEngine 也校验): 坏名字在 Plugin 装配阶段就报出来, 指明是哪个 Plugin 的哪个 Automator.
func TestAssembleRejectsARuleNameWithForbiddenCharacters(t *testing.T) {
	reg := builtinRegistry(t)
	for _, name := range []string{"b/c", "b|c", "B", "b c", ""} {
		if _, _, err := plugin.AssembleWith(plugin.Options{}, reg, badRulePlugin{name}); err == nil {
			t.Errorf("规则名 %q 应在装配时被拒绝", name)
		}
	}
}

type badRulePlugin struct{ rule string }

func (badRulePlugin) ID() string { return "badrule" }
func (p badRulePlugin) Register(r *plugin.Registrar) error {
	r.AddAutomator(automator.Automator{ID: "ok", Rules: []automator.Rule{{Name: p.rule, On: automator.OnDomain("t.x"), Do: actions()}}})
	return nil
}

type badIDPlugin struct{ short string }

func (badIDPlugin) ID() string { return "badid" }
func (p badIDPlugin) Register(r *plugin.Registrar) error {
	r.AddAutomator(automator.Automator{ID: p.short})
	return nil
}

// Automator 的 id 必填且全局唯一, 在装配时校验; roles 允许 agent 与任意合法的 <plugin>:<name> Role.
func TestAutomatorIDsAreRequiredAndUnique(t *testing.T) {
	if _, err := automator.NewEngine(nil, nil, automator.Automator{Name: "no id"}); err == nil {
		t.Error("缺 id 应报错")
	}
	if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x"}, automator.Automator{ID: "a:x", Name: "again"}); err == nil {
		t.Error("id 重复应报错")
	}
	if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x"}, automator.Automator{ID: "a:y"}); err != nil {
		t.Errorf("不同的 id: %v", err)
	}
	for _, bad := range []string{"", "worker", "a:", "a", ":x"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x", Roles: []string{bad}}); err == nil {
			t.Errorf("roles 里的 %q 格式不合法, 应报错", bad)
		}
	}
	for _, ok := range []string{"a:worker", "b:worker", "agent"} {
		if _, err := automator.NewEngine(nil, nil, automator.Automator{ID: "a:x", Roles: []string{ok}}); err != nil {
			t.Errorf("合法的 Role %q: %v", ok, err)
		}
	}
	if _, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), undeclaredRolePlugin{}); err == nil {
		t.Error("roles 里没有声明的 Role 应在装配时报错")
	}
}

type undeclaredRolePlugin struct{}

func (undeclaredRolePlugin) ID() string { return "ur" }
func (undeclaredRolePlugin) Register(r *plugin.Registrar) error {
	r.AddAutomator(automator.Automator{ID: "x", Roles: []string{r.RoleName("ghost")}})
	return nil
}
