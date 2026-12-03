package agent

import (
	"context"
	"fmt"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// pluginMentions 将插件登记的 @ 引用种类实时桥接至 Harness, 随目录原地重装配即时生效.
type pluginMentions struct{ catalog contrib.Catalog }

func (m pluginMentions) PluginMention(ctx context.Context, workspaceID int64, kind, key string) (string, any, error) {
	k, ok := m.catalog.Mention(kind)
	if !ok {
		return "", nil, fmt.Errorf("no plugin registers the mention kind %s (the plugin may be disabled or uninstalled)", kind)
	}
	entries, err := k.Resolve(ctx, workspaceID, []string{key})
	if err != nil {
		return "", nil, err
	}
	e := entries[key]
	if e == nil {
		return "", nil, fmt.Errorf("no %s", key)
	}
	if e.Content != nil {
		return e.Label, e.Content, nil
	}
	// 插件仅提供基础元信息时回退返回 MentionItem
	item := e.MentionItem
	item.Key = key
	return e.Label, item, nil
}

func (m pluginMentions) PluginMentionKinds() []harness.PluginMentionKind {
	kinds := m.catalog.Mentions()
	out := make([]harness.PluginMentionKind, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, harness.PluginMentionKind{Plugin: k.Plugin, Kind: k.Kind, Label: k.Label.Default()})
	}
	return out
}
