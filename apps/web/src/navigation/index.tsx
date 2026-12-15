import * as React from "react";
import {
    UNSAFE_createBrowserHistory as createBrowserHistory,
    unstable_HistoryRouter as HistoryRouter,
    type NavigateFunction,
    Link as RouterLink,
    useLocation,
    useNavigate,
    useSearchParams as useRouteSearchParams,
} from "react-router";

/** 路由层级过渡类型 (传入 React.addTransitionType, 供 window/page-motion 选择动画). */
export type Relation = "drill-in" | "drill-out" | "layer-open" | "layer-close";

/** relation 覆盖自动推导的过渡类型; null 跳过过渡. */
export type NavigationOptions = { relation?: Relation | null };

/** 路由层级坐标: layer 区分独立层 (如设置), depth 为嵌套深度, view 区分同深度视图. */
export interface Place {
    layer: boolean;
    depth: number;
    view: string;
}

let placeOf = (url: URL): Place => ({ layer: false, depth: 0, view: url.pathname });

export function definePlaces(fn: (url: URL) => Place) {
    placeOf = fn;
}

const urlOf = (href: string) => new URL(href, window.location.href);

function relationOf(from: string, to: string): Relation | null {
    const a = placeOf(urlOf(from));
    const b = placeOf(urlOf(to));
    if (a.layer !== b.layer) return b.layer ? "layer-open" : "layer-close";
    if (a.depth !== b.depth) return b.depth > a.depth ? "drill-in" : "drill-out";
    return null;
}

function historyIdx(): number {
    const idx = (window.history.state as { idx?: unknown } | null)?.idx;
    return typeof idx === "number" && Number.isFinite(idx) ? idx : 0;
}

const visited: string[] = [];

/** 仅当上一条历史为同层父级或更浅页面时允许退回历史 (跳过同级切换与独立层). */
function upIsBack(parent: string): boolean {
    const before = visited[historyIdx() - 1];
    if (!before) return false;
    const from = placeOf(urlOf(before));
    const to = placeOf(urlOf(parent));
    if (from.layer) return false;
    return from.depth <= to.depth && (from.view === to.view || from.depth < placeOf(urlOf(window.location.href)).depth);
}

/** 上一条可退回历史并非 parent 本身时返回 true (用于显示通用 "返回" 文案). */
export function upLeavesForElsewhere(parent: string): boolean {
    if (!upIsBack(parent)) return false;
    const from = placeOf(urlOf(visited[historyIdx() - 1]));
    const to = placeOf(urlOf(parent));
    return from.depth !== to.depth || from.view !== to.view;
}

/** 打开层前的历史索引, 关闭层时直接回退至此以跳过层内子切换. */
let layerEntry: number | null = null;
let popping: { relation?: Relation | null } | null = null;

const hrefOf = (at: { pathname: string; search: string }) => at.pathname + at.search;

function noteLayer(relation: Relation | null, fromIdx: number) {
    if (relation === "layer-open") layerEntry = fromIdx;
    else if (relation === "layer-close") layerEntry = null;
}

function go(navigate: NavigateFunction, href: string, replace: boolean, options?: NavigationOptions) {
    const relation = options?.relation !== undefined ? options.relation : relationOf(hrefOf(window.location), href);
    noteLayer(relation, historyIdx());
    popping = null;
    if (!relation) {
        void navigate(href, { replace });
        return;
    }
    React.startTransition(() => {
        React.addTransitionType(relation);
        void navigate(href, { replace });
    });
}

function goDelta(navigate: NavigateFunction, delta: number, relation?: Relation | null) {
    popping = { relation };
    void navigate(delta);
}

/** 浏览器原生后退同步提交; 应用内历史回退延后至下一任务并以带 relation 的 Transition 提交以播放过渡. */
const history = createBrowserHistory({ v5Compat: true });
let here = hrefOf(history.location);
visited[historyIdx()] = here;
const listen = history.listen.bind(history);
history.listen = (listener) =>
    listen((update) => {
        const from = here;
        here = hrefOf(update.location);
        if (update.action === "PUSH") visited.length = historyIdx();
        visited[historyIdx()] = here;
        if (update.action !== "POP") return listener(update);
        const inApp = popping;
        popping = null;
        const relation = inApp?.relation !== undefined ? inApp.relation : relationOf(from, here);
        const toIdx = historyIdx();
        noteLayer(relation, update.delta === null ? toIdx : toIdx - update.delta);
        if (!inApp || !relation) return listener(update);
        setTimeout(() =>
            React.startTransition(() => {
                React.addTransitionType(relation);
                listener(update);
            }),
        );
    });

export function NavigationRouter({ children }: { children: React.ReactNode }) {
    return <HistoryRouter history={history}>{children}</HistoryRouter>;
}

/** 站内链接统一在应用内跳转 (含修饰键点击, 供分栏接管), 外链保持原生 <a>. */
export function Link({ href, onClick, ...props }: React.ComponentProps<"a"> & { href: string }) {
    const navigate = useNavigate();
    if (/^https?:\/\//.test(href)) return <a href={href} onClick={onClick} {...props} />;
    return (
        <RouterLink
            to={href}
            {...props}
            onClick={(e) => {
                onClick?.(e);
                if (e.defaultPrevented || e.button !== 0) return;
                const modified = e.metaKey || e.ctrlKey || e.shiftKey || e.altKey;
                if (!modified && !relationOf(hrefOf(window.location), href)) return;
                e.preventDefault();
                go(navigate, href, false);
            }}
        />
    );
}

export function useRouter() {
    const current = useNavigate();
    const navigate = React.useRef(current);
    navigate.current = current;
    return React.useMemo(
        () => ({
            push: (href: string, options?: NavigationOptions) => go(navigate.current, href, false, options),
            replace: (href: string, options?: NavigationOptions) => go(navigate.current, href, true, options),
            back: (delta = -1) => goDelta(navigate.current, delta),
            /** 回到 href: 上一条历史正是 href 时后退一步 (不留重复条目), 否则替换当前条目. */
            backTo: (href: string) => {
                if (visited[historyIdx() - 1] === href) goDelta(navigate.current, -1);
                else go(navigate.current, href, true);
            },
            /** 返回上级 (drill-out): 上一条历史来自父级或更浅页时直接后退以保留状态, 否则跳转至 parent. */
            up: (parent: string) => {
                if (upIsBack(parent)) goDelta(navigate.current, -1, "drill-out");
                else go(navigate.current, parent, false, { relation: "drill-out" });
            },
            /** 关闭层并一次回退至入层前的历史条目; 缺失入口记录时替换至 fallback. */
            closeLayer: (fallback: string) => {
                const current = historyIdx();
                if (layerEntry !== null && current > layerEntry)
                    goDelta(navigate.current, layerEntry - current, "layer-close");
                else go(navigate.current, fallback || "/", true, { relation: "layer-close" });
            },
        }),
        [],
    );
}

export const usePathname = () => useLocation().pathname;
export const useSearchParams = () => useRouteSearchParams()[0];

/** 以查询参数为唯一来源的筛选值: 读取 URL, 写入时替换当前历史条目, 空值删除该参数.
 * 写入基于调用时的地址, 同一处理函数内连续写多个参数互不覆盖. */
export function useSearchParam(name: string): [string, (next: string) => void] {
    const router = useRouter();
    const params = useSearchParams();
    const set = React.useCallback(
        (next: string) => {
            const sp = new URLSearchParams(window.location.search);
            if (next) sp.set(name, next);
            else sp.delete(name);
            const qs = sp.toString();
            const path = window.location.pathname;
            router.replace(qs ? `${path}?${qs}` : path);
        },
        [name, router],
    );
    return [params.get(name) ?? "", set];
}
