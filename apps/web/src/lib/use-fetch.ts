import {
    hashKey,
    notifyManager,
    type Query,
    QueryClient,
    type QueryObserverOptions,
    skipToken,
    useQueries,
    useQuery,
} from "@tanstack/react-query";
import * as React from "react";
import { apiJSON, HttpError, ok } from "./api";
import type { Page } from "./types";

export { isNotFound } from "./api";

export const errText = (err: unknown) => (err instanceof Error ? err.message : String(err));

export interface FetchState<T> {
    data: T | null;
    total: number;
    loading: boolean;
    error: string | null;
    /** 底层错误对象 (宿主请求失败为带状态码的 HttpError). */
    failure: Error | null;
    reload: () => void;
}

type Loaded<T> = { data: T | null; total?: number };
export type Loader<T> = (key: string, signal: AbortSignal) => Promise<Loaded<T>>;

type Entry = { data: unknown; total: number };
type Key = [string, string | null];
type Options = QueryObserverOptions<Entry, Error, Entry, Entry, Key>;

/** 全局查询缓存: 键为 [share, key], 写操作经 refetchWhere 按 URL 前缀失效. */
export const queryClient = new QueryClient({
    defaultOptions: {
        queries: {
            retry: false,
            staleTime: 2000,
            gcTime: 5 * 60_000,
            networkMode: "always",
            refetchOnWindowFocus: false,
            refetchOnReconnect: false,
        },
    },
});

const cache = queryClient.getQueryCache();

/** 记录同一微任务轮内发起的查询, 避免同轮重复 reload/refetchWhere 并发请求. */
const fresh = new WeakSet<Query>();
cache.subscribe((e) => {
    if (e.type !== "updated" || e.action.type !== "fetch") return;
    const q = e.query;
    fresh.add(q);
    queueMicrotask(() => fresh.delete(q));
});

/** 标记手动 reload 发起的请求元数据, 使其在已有数据时也进入加载态. */
const explicit = new WeakSet<object>();
const explicitNow = (q: Query | undefined) =>
    q !== undefined && q.state.fetchStatus !== "idle" && q.state.fetchMeta !== null && explicit.has(q.state.fetchMeta);

const SPECIAL = /[.+?^${}()|[\]\\]/g;
const patterns = new Map<string, RegExp>();

/** 按路径段判断 url 是否落在 prefix 之下, prefix 中单段 "*" 匹配任意路径段. */
export function under(url: string, prefix: string): boolean {
    let re = patterns.get(prefix);
    if (!re) {
        const body = prefix
            .split("*")
            .map((part) => part.replace(SPECIAL, "\\$&"))
            .join("[^/?]+");
        re = new RegExp(`^${body}${/[/?]$/.test(prefix) ? "" : "(?=$|[/?])"}`);
        patterns.set(prefix, re);
    }
    return re.test(url);
}

/** 写操作完成后需失效的 URL 前缀列表 (见 under). */
export type Refetch = readonly string[];

/** 静默重取匹配前缀的活跃查询, 其余匹配缓存标记为过期. */
export function refetchWhere(prefixes: Refetch) {
    void queryClient.invalidateQueries({
        predicate: (q) => {
            const url = q.queryKey[1];
            return typeof url === "string" && !fresh.has(q) && prefixes.some((p) => under(url, p));
        },
    });
}

/** 手动触发显式加载态的刷新, 取消同键在途请求 (同微任务轮已发起的除外). */
function refetchNow(hash: string) {
    const query = cache.get(hash);
    if (!query || fresh.has(query)) return;
    const meta = {};
    explicit.add(meta);
    query.fetch(undefined, { cancelRefetch: true, meta }).catch(() => {});
}

function queryOf(share: string, key: string | null, load: Loader<unknown>): Options {
    return {
        queryKey: [share, key],
        queryFn:
            key === null
                ? skipToken
                : async ({ signal }) => {
                      const res = await load(key, signal);
                      return { data: res.data, total: res.total ?? 0 };
                  },
    };
}

/** keepError: 重取期间保留错误; keepPrevious: 换键后在新数据返回前保留上一份数据. */
export interface FetchOptions<T = unknown> {
    keepError?: boolean;
    keepPrevious?: boolean;
    /** 轮询间隔 (ms, false 关闭), 仅用于变更流未覆盖的进度刷新; 页面隐藏时暂停. */
    refetchInterval?: number | false | ((data: T | null) => number | false);
}

/** 统一读取内核: 负责竞态中止, 缓存共享与显式 reload 加载态. */
export function useAsync<T>(
    key: string | null,
    load: Loader<T>,
    { keepError = false, keepPrevious = false, refetchInterval, share }: FetchOptions<T> & { share?: string } = {},
): FetchState<T> {
    const own = React.useId();
    const hash = hashKey([share ?? own, key]);
    const loadRef = React.useRef<Loader<unknown>>(load);
    loadRef.current = load;
    const options: Options = {
        ...queryOf(share ?? own, key, (k, signal) => loadRef.current(k, signal)),
        ...(share ? {} : { gcTime: 0 }),
        refetchInterval:
            typeof refetchInterval === "function"
                ? (query) => refetchInterval(((query.state.data as Entry | undefined)?.data ?? null) as T | null)
                : refetchInterval,
    };
    const q = useQuery(options);
    // 显式 reload 顶替在途请求时 useQuery 状态不变, 通过订阅缓存事件同步加载态.
    const reloading = React.useSyncExternalStore(
        React.useCallback(
            (fn: () => void) => {
                const notify = notifyManager.batchCalls(fn);
                return cache.subscribe((e) => {
                    if (e.type === "updated" && e.query.queryHash === hash) notify();
                });
            },
            [hash],
        ),
        () => explicitNow(cache.get(hash)),
    );
    const reload = React.useMemo(() => {
        const fn = () => {
            if (key !== null) refetchNow(hash);
        };
        return fn;
    }, [hash, key]);

    // keepError 在空数据重取期间保留同键上一次错误.
    const kept = React.useRef<{ hash: string; failure: Error } | null>(null);
    if (q.error) kept.current = { hash, failure: q.error };
    else if (!q.isFetching) kept.current = null;
    // 同键始终保留最近数据, 换键仅在 keepPrevious 时跨键保留.
    const last = React.useRef<{ hash: string; entry: Entry } | null>(null);
    if (key === null) last.current = null;
    else if (q.data !== undefined) last.current = { hash, entry: q.data };
    const shown = last.current && (keepPrevious || last.current.hash === hash) ? last.current.entry : null;

    if (key === null) return { data: null, total: 0, loading: false, error: null, failure: null, reload };
    const failure = keepError
        ? (q.error ?? (kept.current?.hash === hash ? kept.current.failure : null))
        : q.isFetching
          ? null
          : q.error;
    return {
        data: (shown?.data ?? null) as T | null,
        total: shown?.total ?? 0,
        loading: q.data !== undefined ? reloading : q.status === "pending",
        error: failure ? errText(failure) : null,
        failure,
        reload,
    };
}

const FETCH = "fetch";

const loadURL: Loader<unknown> = async (url, signal) => {
    const res = await apiJSON<unknown>(url, { signal });
    if (!ok(res)) throw new HttpError(res.code, res.message);
    return { data: res.data ?? null };
};

export const fetchQuery = (url: string): Options => queryOf(FETCH, url, loadURL);

export const loadPage: Loader<unknown[]> = async (url, signal) => {
    const res = await apiJSON<Page<unknown>>(url, { signal });
    if (!ok(res)) throw new HttpError(res.code, res.message);
    return { data: res.data?.items ?? [], total: res.data?.total ?? 0 };
};

/** 同步读取查询缓存中已有数据 (未命中返回 undefined). */
export function cachedData<T>(url: string): T | undefined {
    return queryClient.getQueryData<Entry>([FETCH, url])?.data as T | undefined;
}

export function useFetch<T>(path: string | null, options: FetchOptions<T> = {}): FetchState<T> {
    return useAsync<T>(path || null, loadURL as Loader<T>, { ...options, share: FETCH });
}

export interface FetchManyState<T> {
    data: (T | null)[];
    loading: boolean;
    error: string | null;
    reload: () => void;
}

export function useFetchMany<T>(paths: readonly string[]): FetchManyState<T> {
    const queries = useQueries({ queries: paths.map(fetchQuery) });
    const joined = paths.join("\n");
    const reload = React.useMemo(() => {
        const urls = joined ? joined.split("\n") : [];
        const fn = () => {
            for (const url of urls) refetchNow(hashKey([FETCH, url]));
        };
        return fn;
    }, [joined]);
    const next = queries.map((q) => (q.data?.data ?? null) as T | null);
    const last = React.useRef(next);
    if (next.length !== last.current.length || next.some((d, i) => d !== last.current[i])) last.current = next;
    const failed = queries.find((q) => q.error)?.error;
    // 读取 q.isFetching 以在 reload 进出在途时触发重渲染.
    const loading = queries.some((q, i) =>
        q.data === undefined
            ? q.status === "pending"
            : q.isFetching && explicitNow(cache.get(hashKey([FETCH, paths[i]]))),
    );
    return {
        data: last.current,
        loading,
        error: failed ? errText(failed) : null,
        reload,
    };
}

/** 命令式单次读取, 绕过查询缓存; 失败抛出 HttpError. */
export async function fetchOnce<T>(path: string): Promise<T | null> {
    const res = await apiJSON<T>(path);
    if (!ok(res)) throw new HttpError(res.code, res.message);
    return res.data ?? null;
}
