package workspace

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 写法同 docker 的 --env-file: 注释与空行跳过, 不合规的行跳过并报出第一处, 值原样, 同名的后写的赢.
func TestSandboxEnvParsesLikeDockerEnvFiles(t *testing.T) {
	e := &SandboxEnv{}
	if e.Vars(1) != nil {
		t.Fatal("没设过时没有变量")
	}
	text := "# 代理\n\nPROXY_URL=http://u:p@gw:823\n  TOKEN=\"quoted\"\nnot a var\n1BAD=x\nPROXY_URL=http://u:p@gw:900\nEMPTY=\n"
	if _, _, err := sandbox.ParseEnv(text); err == nil || !strings.Contains(err.Error(), "line 5") {
		t.Fatalf("要报出第一处不合规的行: %v", err)
	}
	e.Set(text)
	if got := strings.Join(e.Vars(1), "|"); got != `PROXY_URL=http://u:p@gw:900|TOKEN="quoted"|EMPTY=` {
		t.Fatalf("变量: %s", got)
	}
	if got := strings.Join(e.Names(1), ","); got != "PROXY_URL,TOKEN,EMPTY" {
		t.Fatalf("名字: %s", got)
	}
}

// 变量注入每一条命令, 改完下一条命令生效; 系统提示里只写名字, 不写值.
func TestSandboxEnvReachesEveryCommandAndOnlyNamesReachThePrompt(t *testing.T) {
	p := &Provider{Root: t.TempDir(), Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	env := &p.Env
	env.Set("PROXY_URL=http://secret@gw:1")
	if env := p.Environment(1); !strings.Contains(env, "PROXY_URL") || strings.Contains(env, "secret") {
		t.Fatalf("系统提示只写名字: %q", env)
	}
	if env := (&Provider{Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}).Environment(1); strings.Contains(env, "环境变量") {
		t.Fatalf("没有变量时一个字都不多: %q", env)
	}
	w, err := p.Open(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	run := func() string {
		var out bytes.Buffer
		if res := w.Box().Run(context.Background(), sandbox.Exec{Command: `printf %s "$PROXY_URL"`, Out: &out}); res.Err != nil || res.ExitCode != 0 {
			t.Fatalf("执行: %+v", res)
		}
		return out.String()
	}
	if got := run(); got != "http://secret@gw:1" {
		t.Fatalf("命令拿到的变量: %q", got)
	}
	env.Set("PROXY_URL=http://other@gw:2")
	if got := run(); got != "http://other@gw:2" {
		t.Fatalf("改完下一条命令生效: %q", got)
	}
	// 工作空间自己的一份不与全局合并: 系统提示与命令都只带它.
	env.SetWorkspace(1, "TOKEN=t")
	if got := run(); got != "" {
		t.Fatalf("工作空间有自己的一份时不带全局的: %q", got)
	}
	if env := p.Environment(1); !strings.Contains(env, "TOKEN") || strings.Contains(env, "PROXY_URL") {
		t.Fatalf("系统提示只写工作空间的变量名: %q", env)
	}
	env.ClearWorkspace(1)
	if got := run(); got != "http://other@gw:2" {
		t.Fatalf("改回跟随后带全局的: %q", got)
	}
}
