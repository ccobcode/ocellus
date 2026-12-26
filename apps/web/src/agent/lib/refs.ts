import { queryOptions, skipToken, useQueries } from "@tanstack/react-query";
import * as React from "react";
import { apiJSON, ok } from "@/lib/api";
import { type Fact, onFact, touches } from "@/lib/changes";
import { type Loader, queryClient, type Refetch, useAsync } from "@/lib/use-fetch";

/** 引用标签（@{种类:键}）批量解析与缓存（runtime/internal/agent/api/refs.go）：16ms 合批，按变更流前缀失效；覆盖 workspace，session 与插件种类。 */

const AGENT = "/api/v1/agent";
const SHARE = "refs";
const MAX_REFS = 100;
const FRAME_MS = 16;

export interface RefEntry {
    label: string;
    hint?: string;
    meta?: unknown;
}

export type RefMap = Record<string, RefEntry | null>;

const scoped = (kind: string) => kind.includes("/");
const readable = (kind: string) => scoped(kind) || kind === "workspace" || kind === "session";

function refKey(workspaceID: number, kind: string, key: string): string | null {
    if (!readable(kind)) return null;
    const ws = scoped(kind) ? workspaceID : 0;
    if (scoped(kind) && ws <= 0) return null;
    return `${SHARE}/${ws}/${kind}/${encodeURIComponent(key)}`;
}

function parseKey(k: string): { workspaceID: number; ref: string } {
    const rest = k.slice(SHARE.length + 1);
    const slash = rest.indexOf("/");
    const last = rest.lastIndexOf("/");
    return {
        workspaceID: Number(rest.slice(0, slash)),
        ref: `${rest.slice(slash + 1, last)}:${decodeURIComponent(rest.slice(last + 1))}`,
    };
}

function splitRef(ref: string): { kind: string; key: string } {
    const i = ref.indexOf(":");
    return { kind: ref.slice(0, i), key: ref.slice(i + 1) };
}

const labels = new Map<string, string>();

function noteLabel(ref: string, entry: RefEntry | null | undefined) {
    if (entry) labels.set(ref, entry.label);
}

type Waiter = { resolve: (entry: RefEntry | null) => void; reject: (err: Error) => void };
let pending = new Map<number, Map<string, Waiter[]>>();
let timer: ReturnType<typeof setTimeout> | undefined;

function flushReads() {
    timer = undefined;
    const batch = pending;
    pending = new Map();
    for (const [workspaceID, waiters] of batch) {
        const refs = [...waiters.keys()];
        for (let i = 0; i < refs.length; i += MAX_REFS)
            void readBatch(workspaceID, refs.slice(i, i + MAX_REFS), waiters);
    }
}

/** 批量解析引用；已确认缺失（null）正常 resolve，插件失败或缺失键则 reject 供下次重试。 */
async function readBatch(workspaceID: number, refs: string[], waiters: Map<string, Waiter[]>) {
    const params = new URLSearchParams();
    if (workspaceID > 0) params.set("workspace", String(workspaceID));
    for (const ref of refs) params.append("ref", ref);
    try {
        const res = await apiJSON<{ refs: RefMap }>(`${AGENT}/refs?${params}`);
        if (!ok(res)) throw new Error(res.message || `HTTP ${res.code}`);
        const got = res.data?.refs ?? {};
        for (const ref of refs) {
            const entry = got[ref];
            for (const w of waiters.get(ref) ?? []) {
                if (entry !== undefined) w.resolve(entry);
                else w.reject(new Error(`could not read ${ref}`));
            }
            noteLabel(ref, entry);
        }
    } catch (err) {
        const e = err instanceof Error ? err : new Error(String(err));
        for (const ref of refs) for (const w of waiters.get(ref) ?? []) w.reject(e);
    }
}

/** 按帧合并引用读取；不随单个组件卸载中止以免影响同批等待者。 */
const loadRef: Loader<RefEntry> = (k) =>
    new Promise((resolve, reject) => {
        const { workspaceID, ref } = parseKey(k);
        let waiters = pending.get(workspaceID);
        if (!waiters) {
            waiters = new Map();
            pending.set(workspaceID, waiters);
        }
        const list = waiters.get(ref) ?? [];
        list.push({ resolve: (entry) => resolve({ data: entry }), reject });
        waiters.set(ref, list);
        if (timer === undefined) timer = setTimeout(flushReads, FRAME_MS);
    });

export interface RefState {
    entry: RefEntry | null;
    missing: boolean;
}

export function useRefEntry(workspaceID: number, kind: string, key: string): RefState {
    const k = refKey(workspaceID, kind, key);
    const s = useAsync<RefEntry>(k, loadRef, { share: SHARE });
    return { entry: s.data, missing: k !== null && !s.loading && s.error === null && s.data === null };
}

export function refQuery(workspaceID: number, kind: string, key: string) {
    const k = refKey(workspaceID, kind, key);
    return queryOptions({
        queryKey: [SHARE, k] as [string, string | null],
        queryFn:
            k === null
                ? skipToken
                : async () => ({ data: (await loadRef(k, new AbortController().signal)).data, total: 0 }),
    });
}

export function useRefEntries(
    workspaceID: number,
    refs: readonly { kind: string; key: string }[],
): readonly (RefEntry | null)[] {
    const entries = useQueries({
        queries: refs.map((r) => refQuery(workspaceID, r.kind, r.key)),
        combine: (results) => results.map((r) => (r.data as { data?: RefEntry | null } | undefined)?.data ?? null),
    });
    const sig = JSON.stringify(entries);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 按内容（sig）换，内容没变时留着同一个数组
    return React.useMemo(() => entries, [sig]);
}

export function seedRefs(workspaceID: number, refs: RefMap | undefined) {
    for (const [ref, entry] of Object.entries(refs ?? {})) {
        const { kind, key } = splitRef(ref);
        const k = refKey(workspaceID, kind, key);
        if (k === null) continue;
        queryClient.setQueryData([SHARE, k], { data: entry, total: 0 });
        noteLabel(ref, entry);
    }
}

/** 缓存检索结果供编辑区立即显示名称；不覆盖已有缓存且置 updatedAt=0 以便按需补拉完整 meta。 */
export function rememberRefs(workspaceID: number, kind: string, items: readonly (RefEntry & { key: string })[]) {
    for (const item of items) {
        const k = refKey(workspaceID, kind, item.key);
        if (k === null) continue;
        if (queryClient.getQueryData([SHARE, k]) === undefined)
            queryClient.setQueryData(
                [SHARE, k],
                { data: { label: item.label, hint: item.hint }, total: 0 },
                { updatedAt: 0 },
            );
        noteLabel(`${kind}:${item.key}`, item);
    }
}

export const refLabel = (kind: string, key: string): string | undefined => labels.get(`${kind}:${key}`);

/** 变更流失效规则：插件数据变更失效该插件对应前缀，工作空间与会话行变更失效各自的引用。 */
export const refFacts: Record<string, (f: Fact) => Refetch | undefined> = {
    plugin: (f) => (f.plugin ? [`${SHARE}/${f.workspace ?? "*"}/${f.plugin}`] : undefined),
    workspaces: () => [`${SHARE}/0/workspace`],
    session: (f) => (touches(f, "row") ? [`${SHARE}/0/session/${f.id ?? ""}`] : undefined),
};
for (const [topic, prefixes] of Object.entries(refFacts)) onFact(topic, prefixes);
