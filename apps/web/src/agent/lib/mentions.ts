export type PluginMentionKind = `${string}/${string}`;

export const isPluginKind = (kind: string): kind is PluginMentionKind => kind.includes("/");

/** 正文渲染专用种类映射 (含短名别名, 冲突保留先登记者); 输入与服务端仅认完整名. */
export function renderMentionKinds(kinds: readonly PluginMentionKind[]): ReadonlyMap<string, PluginMentionKind> {
    const registered = new Map<string, PluginMentionKind>();
    for (const kind of kinds) {
        registered.set(kind, kind);
        const alias = kind.slice(kind.indexOf("/") + 1);
        if (!registered.has(alias)) registered.set(alias, kind);
    }
    return registered;
}

export type MentionRef = { kind: "file"; path: string } | { kind: PluginMentionKind; key: string };

/** 引用全局正则 (仅用于 replace/matchAll): 组 1/2 为插件种类与键, 组 3 为文件路径. */
export const MENTION = /@\{(?:([a-z][a-z0-9-]*\/[a-z][a-z0-9-]*):([^{}\n]+)|file:([^{}\n]+))\}/g;

export function refOf(m: RegExpMatchArray): MentionRef {
    if (m[3]) return { kind: "file", path: m[3] };
    return { kind: m[1] as PluginMentionKind, key: m[2] };
}

export function mentionToken(ref: MentionRef): string {
    if (ref.kind === "file") return `@{file:${ref.path}}`;
    return `@{${ref.kind}:${ref.key}}`;
}

export const fileName = (path: string) => path.split("/").filter(Boolean).at(-1) ?? path;

/** 将引用令牌转为纯文本 @路径 或 @名称/键 (用于队列与预览). */
export function plainMentions(
    text: string,
    labelOf?: (kind: PluginMentionKind, key: string) => string | undefined,
): string {
    return text.replace(MENTION, (_, kind?: string, key?: string, path?: string) => {
        if (path) return `@${path}`;
        const label = kind && key && isPluginKind(kind) ? labelOf?.(kind, key) : undefined;
        return `@${label ?? key}`;
    });
}

export const MENTION_SCOPES = ["file"] as const;
export type CoreScope = (typeof MENTION_SCOPES)[number];
export type MentionScope = CoreScope | PluginMentionKind;

/** 解析光标前的 @查询 或 @类型:查询; 冒号前非已知类型时整段作为查询 (如 @10.0.0.1:22). */
export function mentionQuery(
    text: string,
    caret: number,
    pluginScopes: readonly string[] = [],
): { start: number; scope: MentionScope | null; query: string } | null {
    const m = /(^|\s)@([^\s@]*)$/.exec(text.slice(0, caret));
    // 跳过已成型的 @{...} 引用令牌
    if (!m || m[2].startsWith("{")) return null;
    const raw = m[2];
    const start = caret - raw.length - 1;
    const i = raw.indexOf(":");
    const scope = i > 0 ? raw.slice(0, i) : "";
    if ((MENTION_SCOPES as readonly string[]).includes(scope) || pluginScopes.includes(scope)) {
        return { start, scope: scope as MentionScope, query: raw.slice(i + 1) };
    }
    return { start, scope: null, query: raw };
}

export function leadingCommand(text: string, names: ReadonlySet<string>): string | null {
    const m = /^\/([^\s/]+)(?=\s|$)/.exec(text);
    return m && names.has(m[1]) ? m[1] : null;
}
