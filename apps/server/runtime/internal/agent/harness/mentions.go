package harness

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// @ 引用语法 @{种类:键} (支持 @{file:路径} 与插件条目 @{<插件>/<短名>:键}): 仅限当前工作空间, 输入正文保持原样, 内容在 RoundInput 内联.

var (
	fileMention  = regexp.MustCompile(`@\{file:([^{}\n]+)\}`)
	entryMention = regexp.MustCompile(`@\{([a-z][a-z0-9-]*/[a-z][a-z0-9-]*):([^{}\n]+)\}`)
)

const (
	maxMentionedFiles   = 10
	maxMentionedEntries = 10
	maxEntryBytes       = 20000
	mentionTimeout      = 10 * time.Second
	pluginLabelTimeout  = 3 * time.Second
)

// PluginMentions 为插件 @ 引用解析端口: PluginMention 返回显示名与内容 (字符串原样, 其余转 JSON);
// PluginMentionKinds 按稳定顺序返回已登记种类 (供 plugin-mentions 上下文领域展示写法).
type PluginMentions interface {
	PluginMention(ctx context.Context, workspaceID int64, kind, key string) (label string, content any, err error)
	PluginMentionKinds() []PluginMentionKind
}

// PluginMentionKind 描述插件登记的引用种类 (Kind 形如 <插件>/<短名>).
type PluginMentionKind struct{ Plugin, Kind, Label string }

type entryRef struct{ kind, key string }

func (r entryRef) plugin() bool { return strings.Contains(r.kind, "/") }

func (r entryRef) token() string { return "@{" + r.kind + ":" + r.key + "}" }

// plainMentions 将引用转为纯文本 (@路径 / @键).
func plainMentions(text string) string {
	text = fileMention.ReplaceAllString(text, "@$1")
	return entryMention.ReplaceAllString(text, "@$2")
}

// readableMentions 将引用转为标题用可读文本, 插件条目优先解析为 @显示名, 失败回退 @键.
func (h *Harness) readableMentions(workspaceID int64, text string) string {
	if h.plugins != nil {
		ctx, cancel := context.WithTimeout(background(), pluginLabelTimeout)
		defer cancel()
		labels := map[entryRef]string{}
		tried := 0
		for _, ref := range mentionedEntries(text) {
			if !ref.plugin() || tried >= maxMentionedEntries {
				continue
			}
			tried++
			if label, _, err := h.plugins.PluginMention(ctx, workspaceID, ref.kind, ref.key); err == nil && label != "" {
				labels[ref] = label
			}
		}
		text = entryMention.ReplaceAllStringFunc(text, func(m string) string {
			sm := entryMention.FindStringSubmatch(m)
			if label, ok := labels[entryRef{kind: sm[1], key: strings.TrimSpace(sm[2])}]; ok {
				return "@" + label
			}
			return m
		})
	}
	return plainMentions(text)
}

func mentionedFiles(text string) []string {
	var paths []string
	seen := map[string]bool{}
	for _, m := range fileMention.FindAllStringSubmatch(text, -1) {
		p := strings.TrimSpace(m[1])
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths
}

func mentionedEntries(text string) []entryRef {
	var refs []entryRef
	seen := map[entryRef]bool{}
	for _, m := range entryMention.FindAllStringSubmatch(text, -1) {
		ref := entryRef{kind: m[1], key: strings.TrimSpace(m[2])}
		if ref.key == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}
