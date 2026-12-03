package procenv

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// 第三方进程的环境只有白名单加上显式给的: 密钥类的变量一律不继承, 显式给的同名时盖过继承的.
func TestInheritedIsTheAllowlistPlusExtra(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("DATABASE_URL", "postgres://u:p@h/db")
	t.Setenv("LANG", "zh_CN.UTF-8")
	t.Setenv("HOME", "/host/home")
	env := Inherited(map[string]string{"HOME": "/plugin/home", "OCELLUS_PLUGIN_ID": "p"})
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if _, leaked := got["OPENAI_API_KEY"]; leaked {
		t.Error("OPENAI_API_KEY leaked")
	}
	if _, leaked := got["DATABASE_URL"]; leaked {
		t.Error("DATABASE_URL leaked")
	}
	if got["PATH"] != os.Getenv("PATH") || got["LANG"] != "zh_CN.UTF-8" || got["HOME"] != "/plugin/home" || got["OCELLUS_PLUGIN_ID"] != "p" {
		t.Errorf("env: %v", got)
	}
	for k := range got {
		if !slices.Contains(inherited, k) && k != "OCELLUS_PLUGIN_ID" {
			t.Errorf("%s is outside the allowlist", k)
		}
	}
	if !slices.IsSorted(env) {
		t.Errorf("not sorted: %v", env)
	}
}
