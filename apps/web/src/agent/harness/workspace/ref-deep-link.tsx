import { workspaceHref } from "@/lib/console";
import { useRouter, useSearchParams } from "@/navigation";

import * as React from "react";
import type { PluginMentionKind } from "@/agent/lib/mentions";
import { mentionTab } from "./mention-views";
import { useMentionViews } from "./plugin-mention-tag";
import { useOpenInWorkspace } from "@/window";

/** 构造带 ?ref= 深链参数的工作空间地址. */
export function refHref(workspaceID: number, kind: string, key: string, title = ""): string {
    const sp = new URLSearchParams({ ref: `${kind}:${key}` });
    if (title) sp.set("title", title);
    return workspaceHref(workspaceID, sp.toString());
}

export function useOpenRef(): (workspaceID: number, kind: string, key: string, title?: string) => void {
    const router = useRouter();
    return React.useCallback(
        (workspaceID, kind, key, title) => router.push(refHref(workspaceID, kind, key, title)),
        [router],
    );
}

/** 消费 ?ref=<kind>:<key> 查询参数在右侧文件区打开插件标签, 识别成功后再清除参数. */
export function RefDeepLink() {
    const router = useRouter();
    const open = useOpenInWorkspace();
    const kinds = useMentionViews();
    const search = useSearchParams();
    const ref = search.get("ref") ?? "";
    const title = search.get("title") ?? "";
    React.useEffect(() => {
        const at = ref.lastIndexOf(":");
        if (!open || at <= 0 || kinds.length === 0) return;
        const key = ref.slice(at + 1);
        const tab = mentionTab({ kind: ref.slice(0, at) as PluginMentionKind, key }, title || key);
        if (!tab) return;
        open(tab);
        const sp = new URLSearchParams(window.location.search);
        sp.delete("ref");
        sp.delete("title");
        const qs = sp.toString();
        router.replace(`${window.location.pathname}${qs ? `?${qs}` : ""}`);
    }, [ref, title, open, kinds, router]);
    return null;
}
