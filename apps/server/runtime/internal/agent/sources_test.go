package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// consoleSources 是控制台的来源与输入种类的固定清单: 控制台的两张登记表写成 satisfies Record<Source, …> 与 Record<InputKind, …>,
// 后端加了领域或输入种类而控制台没登记, 类型检查就不过.
const consoleSources = "../../../../web/src/agent/feed/registries/names.ts"

// 后端的领域名 (片段的来源) 与输入种类同控制台的固定清单一致. OCELLUS_UPDATE_SOURCES=1 时按后端重写那个文件.
func TestConsoleSourcesMatchTheBackend(t *testing.T) {
	h := harness.New(harness.Deps{Snapshots: (&agentScope{}).snapshots()})
	sources, kinds := h.Sources(), session.InputKinds
	if os.Getenv("OCELLUS_UPDATE_SOURCES") == "1" {
		list := func(items []string) string { return `"` + strings.Join(items, `", "`) + `"` }
		text := fmt.Sprintf(`// 后端的领域名 (片段的 origin.source) 与输入种类 (消息的 meta.input), 由 internal/agent/sources_test.go 按后端写出, 不手改.

export const SOURCES = [%s] as const;
export type Source = (typeof SOURCES)[number];

export const INPUT_KINDS = [%s] as const;
export type InputKind = (typeof INPUT_KINDS)[number];
`, list(sources), list(kinds))
		if err := os.MkdirAll(filepath.Dir(consoleSources), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(consoleSources, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(consoleSources)
	if err != nil {
		t.Fatal(err)
	}
	listed := func(name string) []string {
		m := regexp.MustCompile(`(?s)` + name + ` = \[(.*?)\] as const`).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("%s is missing from %s", name, consoleSources)
		}
		var out []string
		for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(m[1], -1) {
			out = append(out, string(q[1]))
		}
		return out
	}
	if got := listed("SOURCES"); !slices.Equal(got, sources) {
		t.Errorf("console sources %v, backend %v (run with OCELLUS_UPDATE_SOURCES=1)", got, sources)
	}
	if got := listed("INPUT_KINDS"); !slices.Equal(got, kinds) {
		t.Errorf("console input kinds %v, backend %v (run with OCELLUS_UPDATE_SOURCES=1)", got, kinds)
	}
}
