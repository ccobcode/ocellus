package arch

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 选择器与语义徽标守卫:
// 1. 单选控件 (Segmented, SelectTrigger) 一律高 32px, 页面只传布局类, 不改尺寸.
// 2. 工具条下拉筛选用 FilterSelect, 不手写 "全部..." 选项.
// 3. 禁止原生 <select>.
// 4. 禁止一排 Button 切 variant 充当单选.
// 5. 底层 <Badge> 只允许出现在语义标签原语层.
// 6. 子页左上返回统一使用胶囊样式 <BackButton label={...} className={...chromeSurface...} />, 禁止手写 <ArrowLeft> 或无文案裸箭头.
// 7. 底部账号卡片 (<NavUser>) 仅挂载在父级外壳 ConsoleLayout, 子页面不挂底部账号卡片.

// selectorSizeHomes 是可以写单选控件尺寸的地方: 两个控件自己的定义, 和写明理由的例外 (分页条的每页条数随分页条用 h-7).
var selectorSizeHomes = map[string]bool{
	"packages/design/src/components/segmented.tsx": true,
	"packages/design/src/ui/select.tsx":            true,
	"packages/design/src/ui/table-pagination.tsx":  true,
}

// rawBadgeHomes 是可以直接用底层 <Badge> 的语义标签原语.
var rawBadgeHomes = map[string]bool{
	"packages/design/src/ui/badge.tsx":           true,
	"packages/design/src/components/bits.tsx":    true,
	"packages/design/src/components/status.tsx":  true,
	"apps/web/src/ocellus/components/status.tsx": true,
}

// backButtonHomes 是 <BackButton> 自己的定义: 只有它画 <ArrowLeft>.
var backButtonHomes = map[string]bool{
	"packages/design/src/components/page-header.tsx": true,
}

var navUserHomes = map[string]bool{
	"apps/web/src/ocellus/app/console-layout.tsx": true,
	"apps/web/src/ocellus/window/nav-user.tsx":    true,
}

var selectorSizeClass = regexp.MustCompile(`(?:^|\s)(?:[a-z0-9-]+:)*(h-\S+|min-h-\S+|p[xylr]?-\S+|gap-\S+|text-(?:2xs|xs|sm|base|md|lg)\b|\[&>\S+)`)
var handWrittenAllItem = regexp.MustCompile("<SelectItem\\b[^>]*>\\s*(?:\\{\\s*`)?(?:全部|All\\s)")
var rawNativeSelect = regexp.MustCompile(`<select\b`)
var rawArrowLeft = regexp.MustCompile(`<ArrowLeft\b`)
var variantToggleGroup = regexp.MustCompile(`variant=\{\s*[\w.]+\s*===\s*["'][^"']*["']\s*\?\s*["'](?:secondary|default)["']\s*:\s*["'](?:ghost|outline)["']\s*\}`)

func openTags(src string, names ...string) [][2]string {
	var out [][2]string
	re := regexp.MustCompile(`<(` + strings.Join(names, "|") + `)\b`)
	for _, loc := range re.FindAllStringIndex(src, -1) {
		depth, quote, end := 0, byte(0), len(src)
		for i := loc[0] + 1; i < len(src); i++ {
			c := src[i]
			if quote != 0 {
				if c == quote && src[i-1] != '\\' {
					quote = 0
				}
				continue
			}
			switch {
			case c == '"' || c == '\'' || c == '`':
				quote = c
			case c == '{':
				depth++
			case c == '}':
				depth--
			case c == '>' && depth == 0:
				end = i + 1
			}
			if end != len(src) {
				break
			}
		}
		line := strings.Count(src[:loc[0]], "\n") + 1
		out = append(out, [2]string{fmt.Sprint(line), src[loc[0]:end]})
	}
	return out
}

func classLiterals(tag string) string {
	i := strings.Index(tag, "className=")
	if i < 0 {
		return ""
	}
	rest := tag[i+len("className="):]
	if strings.HasPrefix(rest, `"`) {
		if j := strings.Index(rest[1:], `"`); j >= 0 {
			return rest[1 : 1+j]
		}
		return ""
	}
	depth := 0
	for j := 0; j < len(rest); j++ {
		if rest[j] == '{' {
			depth++
		} else if rest[j] == '}' {
			depth--
			if depth == 0 {
				rest = rest[:j]
				break
			}
		}
	}
	var lits []string
	for _, m := range regexp.MustCompile("\"([^\"]*)\"|'([^']*)'|`([^`]*)`").FindAllStringSubmatch(rest, -1) {
		lits = append(lits, m[1]+m[2]+m[3])
	}
	return strings.Join(lits, " ")
}

func selectorViolations(rel, src string) []string {
	var out []string
	if !selectorSizeHomes[rel] {
		for _, t := range openTags(src, "Segmented", "SelectTrigger") {
			if m := selectorSizeClass.FindStringSubmatch(classLiterals(t[1])); m != nil {
				out = append(out, fmt.Sprintf("%s: selector size overridden in page (%s); keep 32px height", t[0], m[1]))
			}
		}
	}
	for _, loc := range handWrittenAllItem.FindAllStringIndex(src, -1) {
		out = append(out, fmt.Sprintf("%d: hand-written 'All' SelectItem; use FilterSelect", strings.Count(src[:loc[0]], "\n")+1))
	}
	for _, loc := range rawNativeSelect.FindAllStringIndex(src, -1) {
		out = append(out, fmt.Sprintf("%d: raw <select>; use Select or FilterSelect", strings.Count(src[:loc[0]], "\n")+1))
	}
	for _, t := range openTags(src, "Button") {
		if variantToggleGroup.MatchString(t[1]) {
			out = append(out, fmt.Sprintf("%s: Button variant toggle used as single-select; use Segmented", t[0]))
		}
	}
	if !rawBadgeHomes[rel] {
		for _, t := range openTags(src, "Badge") {
			out = append(out, fmt.Sprintf("%s: raw <Badge> in page; use StatusBadge / EnabledBadge / SourceTag / CategoryTag / SeverityBadge / CountBadge or components/status.tsx", t[0]))
		}
	}
	for _, t := range openTags(src, "BackButton") {
		if !strings.Contains(t[1], "label=") || !strings.Contains(t[1], "chromeSurface") {
			out = append(out, fmt.Sprintf("%s: <BackButton> must pass label and chromeSurface pill style", t[0]))
		}
	}
	if !navUserHomes[rel] {
		for _, t := range openTags(src, "NavUser") {
			out = append(out, fmt.Sprintf("%s: <NavUser> is only allowed in parent ConsoleLayout, not in child pages", t[0]))
		}
	}
	if backButtonHomes[rel] {
		return out
	}
	for _, loc := range rawArrowLeft.FindAllStringIndex(src, -1) {
		out = append(out, fmt.Sprintf("%d: raw <ArrowLeft>; use <BackButton label={...} className={chromeSurface} />", strings.Count(src[:loc[0]], "\n")+1))
	}
	return out
}

func TestSelectorsFollowTheSelectorSpec(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	scanned := 0
	for _, dir := range []string{filepath.Join(root, "apps", "web", "src"), filepath.Join(root, "packages", "design", "src"), filepath.Join(root, "plugins", "motive", "web")} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if ext := filepath.Ext(path); ext != ".tsx" && ext != ".jsx" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			for _, v := range selectorViolations(rel, string(b)) {
				t.Errorf("%s:%s", rel, v)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 20 {
		t.Fatalf("only scanned %d TSX files; check scan root", scanned)
	}
}

func TestSelectorGuardRecognisesTheForbiddenPatterns(t *testing.T) {
	page := "apps/web/src/ocellus/app/pages/x.tsx"
	for _, bad := range []string{
		`<Segmented value={v} onChange={set} className="gap-0.5 p-0.5 [&>button]:h-6" />`,
		`<SelectTrigger aria-label="Kind" className="h-7 w-40 text-xs">`,
		`<SelectItem value={ALL}>全部组织</SelectItem>`,
		`<select id="x"><option value="1">One</option></select>`,
		`<Button size="sm" variant={stage === "all" ? "secondary" : "ghost"} onClick={() => setStage("all")}>`,
		`<Badge variant="outline">Custom</Badge>`,
		`<BackButton fallback="/hosts" />`,
		`<ArrowLeft className="size-4" />`,
	} {
		if len(selectorViolations(page, bad)) == 0 {
			t.Errorf("expected violation for %s", bad)
		}
	}
	for _, ok := range []string{
		`<Segmented value={tab} options={TABS} onChange={setTab} ariaLabel="View" className="w-fit shrink-0" />`,
		`<SelectTrigger aria-label="Lang" className="w-40">`,
		`<StatusBadge status="run" />`,
	} {
		if v := selectorViolations(page, ok); len(v) != 0 {
			t.Errorf("unexpected violation for %s: %v", ok, v)
		}
	}
	if v := selectorViolations("apps/web/src/ocellus/components/status.tsx", `<Badge variant="outline">TCP</Badge>`); len(v) != 0 {
		t.Errorf("ocellus/components/status.tsx may wrap <Badge>: %v", v)
	}
}
