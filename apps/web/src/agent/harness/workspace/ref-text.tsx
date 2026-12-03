import * as React from "react";
import { usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { useRefEntry } from "@/agent/lib/refs";
import type { PluginMentionKind } from "@/agent/lib/mentions";
import { FeedWorkspace } from "./attachments";
import { PluginMentionTag } from "./plugin-mention-tag";

function compile(pattern: string): RegExp | null {
    try {
        return new RegExp(pattern);
    } catch {
        return null;
    }
}

export interface RefMatcher {
    kind: PluginMentionKind;
    re: RegExp;
}

/** 返回声明了 pattern 的插件引用种类及其编译正则. */
export function useRefMatchers(): RefMatcher[] {
    const kinds = usePluginMentionKinds();
    return React.useMemo(
        () =>
            kinds
                .filter((k) => k.pattern)
                .map((k) => ({ kind: k.kind, re: compile(k.pattern ?? "") }))
                .filter((m): m is RefMatcher => m.re !== null),
        [kinds],
    );
}

/** 将匹配到的短词解析为插件引用标签, 未查到条目时按原文本回退显示. */
export function RefWord({ kind, word, fallback }: { kind: PluginMentionKind; word: string; fallback?: string }) {
    const workspaceID = React.useContext(FeedWorkspace);
    const { entry, missing } = useRefEntry(workspaceID, kind, word);
    if (!entry || missing) return <>{fallback ?? word}</>;
    return <PluginMentionTag kind={kind} entryKey={word} />;
}
