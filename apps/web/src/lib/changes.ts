import * as React from "react";
import { followStream } from "./sse";
import { queryClient, type Refetch, refetchWhere } from "./use-fetch";

/** 全局变更流客户端 (见 @docs/runtime/changes.md): 隐藏期间暂存失效前缀, 恢复可见时合并重取. */

export interface Fact {
    topic: string;
    id?: number;
    workspace?: number;
    plugin?: string;
    what?: string[];
}

interface Frame {
    reset?: boolean;
    facts?: Fact[];
}

export const touches = (fact: Fact, ...what: string[]) =>
    !fact.what?.length || what.some((w) => fact.what?.includes(w));

type Mapper = (fact: Fact) => Refetch | undefined;
type Listener = (fact: Fact) => void;

const mappers = new Map<string, Set<Mapper>>();
const listeners = new Map<string, Set<Listener>>();

function add<T>(table: Map<string, Set<T>>, topic: string, item: T): () => void {
    let set = table.get(topic);
    if (!set) {
        set = new Set();
        table.set(topic, set);
    }
    set.add(item);
    return () => {
        set.delete(item);
    };
}

/** 登记主题到失效 URL 前缀的映射 (在领域 API 模块顶层调用). */
export function onFact(topic: string, mapper: Mapper): () => void {
    return add(mappers, topic, mapper);
}

/** 组件挂载期间即时订阅变更事实 (忽略页面隐藏状态, 适用于后台通知). */
export function useFact(topic: string, handler: Listener, active = true) {
    const ref = React.useRef(handler);
    ref.current = handler;
    React.useEffect(() => {
        if (active) return add(listeners, topic, (f) => ref.current(f));
    }, [topic, active]);
}

type Refocuser = () => Refetch | undefined;
const refocusers = new Set<Refocuser>();

/** 登记窗口回到前台时需刷新的 URL 前缀 (用于宿主外的文件变更). */
export function onRefocus(mapper: Refocuser): () => void {
    refocusers.add(mapper);
    return () => {
        refocusers.delete(mapper);
    };
}

/** 防抖窗口回到前台与可见性切换的连续触发. */
let refocusedAt = 0;

function refocus() {
    if (document.hidden || Date.now() - refocusedAt < 1000) return;
    refocusedAt = Date.now();
    for (const m of refocusers) {
        const prefixes = m();
        if (prefixes) deferred.push(...prefixes);
    }
    flush();
}

let deferred: string[] = [];
let deferredReset = false;

function refetchAll() {
    void queryClient.invalidateQueries();
}

function flush() {
    if (document.hidden) return;
    if (deferredReset) refetchAll();
    else if (deferred.length) refetchWhere([...new Set(deferred)]);
    deferred = [];
    deferredReset = false;
}

// 首次连接的首帧 reset 跳过全量重取; 重连首帧与积压后补发的 reset 触发全量重取.
function receive(frame: Frame, initial: boolean) {
    if (frame.reset) {
        if (initial) return;
        deferredReset = true;
        flush();
        return;
    }
    for (const fact of frame.facts ?? []) {
        for (const l of listeners.get(fact.topic) ?? []) l(fact);
        for (const m of mappers.get(fact.topic) ?? []) {
            const prefixes = m(fact);
            if (prefixes) deferred.push(...prefixes);
        }
    }
    flush();
}

let started = false;

/** 启动全局变更流连接 (单例) 并返回停止函数. */
export function startChanges(): () => void {
    if (started) return () => {};
    started = true;
    const onVisible = () => {
        flush();
        refocus();
    };
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("focus", refocus);
    let opened = 0;
    let framed = false;
    const stop = followStream(
        () => "/api/v1/changes",
        (data) => {
            const initial = opened === 1 && !framed;
            framed = true;
            try {
                receive(JSON.parse(data) as Frame, initial);
            } catch {
                // 忽略无法解析的帧.
            }
        },
        () => {
            opened++;
            framed = false;
        },
    );
    return () => {
        started = false;
        stop();
        document.removeEventListener("visibilitychange", onVisible);
        window.removeEventListener("focus", refocus);
    };
}
