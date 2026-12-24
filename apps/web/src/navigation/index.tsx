import { entries } from "./entries";
import * as React from "react";
import {
    UNSAFE_createBrowserHistory as createBrowserHistory,
    unstable_HistoryRouter as HistoryRouter,
    type NavigateFunction,
    Link as RouterLink,
    useLocation,
    useNavigate,
    useNavigationType,
    useSearchParams as useRouteSearchParams,
} from "react-router";
import { emitter } from "@/lib/emitter";
import { leavingLosesEdits } from "@/lib/exit-guard";

const history = createBrowserHistory({ v5Compat: true });

function historyIdx(): number {
    const idx = (window.history.state as { idx?: unknown } | null)?.idx;
    return typeof idx === "number" && Number.isFinite(idx) ? idx : 0;
}

/** 会丢掉未保存改动的跳转停在这里等确认，值是照原样继续它的函数。替换地址是页面自己的重定向（已删除、退出登录），不问。 */
export const leaving = emitter<() => void>();

const here = () => ({ idx: historyIdx(), pathname: history.location.pathname });
let shown = here();
let agreed = false;
const asks = (pathname: string) => !agreed && pathname !== shown.pathname && leavingLosesEdits();

const push = history.push.bind(history);
history.push = (to, state) => {
    if (asks(history.encodeLocation(to).pathname)) leaving.emit(() => push(to, state));
    else push(to, state);
};

const listen = history.listen.bind(history);
history.listen = (listener) =>
    listen((update) => {
        // 后退与前进在地址变了之后才得知：先退回原处，确认后再走同样的步数
        if (update.action === "POP" && asks(update.location.pathname)) {
            const steps = historyIdx() - shown.idx;
            history.go(-steps);
            leaving.emit(() => {
                agreed = true;
                history.go(steps);
            });
            return;
        }
        agreed = false;
        shown = here();
        // 新开的历史条目不继承同一位置上旧条目的记录；须早于新页面首次渲染，故挂在 history 而非副作用里
        if (update.action === "PUSH") entries.forget(shown.idx);
        listener(update);
    });

window.history.scrollRestoration = "manual";
window.addEventListener("pagehide", () => entries.save());

/** 内容晚到时等页面长够再滚的最长时间；读者自己先动了就不再滚。 */
const RESTORE_MS = 5000;
const READER_MOVES = ["wheel", "touchstart", "keydown", "pointerdown"] as const;

function restoreScroll(top: number): () => void {
    const reach = () => document.documentElement.scrollHeight - window.innerHeight >= top;
    window.scrollTo(0, top);
    if (reach()) return () => {};
    const stop = () => {
        observer.disconnect();
        clearTimeout(timer);
        for (const type of READER_MOVES) window.removeEventListener(type, stop, true);
    };
    const observer = new ResizeObserver(() => {
        window.scrollTo(0, top);
        if (reach()) stop();
    });
    const timer = setTimeout(stop, RESTORE_MS);
    observer.observe(document.body);
    for (const type of READER_MOVES) window.addEventListener(type, stop, { capture: true, passive: true });
    return stop;
}

/** 整页滚动位置随历史条目走：打开新地址从头开始，后退与前进回到离开时的位置，同一路径只换查询参数时不动。 */
function ScrollKeeper() {
    const location = useLocation();
    const { pathname } = location;
    const type = useNavigationType();
    const at = React.useRef(-1);
    const shown = React.useRef("");
    // biome-ignore lint/correctness/useExhaustiveDependencies: 同一路径换历史条目时也要记下新条目
    React.useLayoutEffect(() => {
        at.current = historyIdx();
        const samePath = shown.current === pathname;
        shown.current = pathname;
        if (type === "POP") return restoreScroll(entries.at(at.current).top ?? 0);
        if (!samePath) window.scrollTo(0, 0);
    }, [location, pathname, type]);
    React.useEffect(() => {
        const note = () => {
            entries.at(at.current).top = window.scrollY;
        };
        window.addEventListener("scroll", note, { passive: true });
        return () => window.removeEventListener("scroll", note);
    }, []);
    return null;
}

export function NavigationRouter({ children }: { children: React.ReactNode }) {
    return (
        <HistoryRouter history={history}>
            <ScrollKeeper />
            {children}
        </HistoryRouter>
    );
}

/** 就地打开站内链接的接管者（会话页的副栏）；返回 false 表示不接管，照常跳转。 */
export const LinkTarget = React.createContext<((href: string) => boolean) | null>(null);

/** 站内链接：普通点击在应用内跳转，带修饰键与中键的点击交给浏览器（新标签页，新窗口）；外链保持原生 <a>。 */
export function Link({ href, onClick, ...props }: React.ComponentProps<"a"> & { href: string }) {
    const openHere = React.useContext(LinkTarget);
    if (/^https?:\/\//.test(href)) return <a href={href} onClick={onClick} {...props} />;
    return (
        <RouterLink
            to={href}
            {...props}
            onClick={(e) => {
                onClick?.(e);
                if (e.defaultPrevented || e.button !== 0 || props.target) return;
                if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                if (openHere?.(href)) e.preventDefault();
            }}
        />
    );
}

export function useRouter() {
    const current = useNavigate();
    const navigate = React.useRef<NavigateFunction>(current);
    navigate.current = current;
    return React.useMemo(
        () => ({
            push: (href: string) => void navigate.current(href),
            replace: (href: string) => void navigate.current(href, { replace: true }),
        }),
        [],
    );
}

export const usePathname = () => useLocation().pathname;
export const useSearchParams = () => useRouteSearchParams()[0];

/** 以查询参数为唯一来源的筛选值：读取 URL，写入时替换当前历史条目，取缺省值时删除该参数。
 * 写入基于调用时的地址，同一处理函数内连续写多个参数互不覆盖。 */
export function useSearchParam<T extends string = string>(name: string, initial = "" as T): [T, (next: T) => void] {
    const router = useRouter();
    const params = useSearchParams();
    const set = React.useCallback(
        (next: T) => {
            const sp = new URLSearchParams(window.location.search);
            if (next === initial) sp.delete(name);
            else sp.set(name, next);
            const qs = sp.toString();
            const path = window.location.pathname;
            router.replace(qs ? `${path}?${qs}` : path);
        },
        [name, initial, router],
    );
    return [(params.get(name) as T | null) ?? initial, set];
}

/** 检索框的一对值：draft 是正在输入的字，query 是已生效并写进地址的词。 */
export function useSearchQuery(name = "q") {
    const [query, setQuery] = useSearchParam(name);
    const [draft, setDraft] = React.useState(query);
    React.useEffect(() => setDraft(query), [query]);
    return { draft, setDraft, query, setQuery };
}

/** 边输入边筛选的检索词：输入即时生效并同步进地址，后退回来时还在。 */
export function useLiveSearch(name = "q"): [string, (next: string) => void] {
    const [query, setQuery] = useSearchParam(name);
    const [text, setText] = React.useState(query);
    const written = React.useRef(query);
    // 只在地址被别处改动（后退、点链接）时跟随，自己写回的旧值不覆盖正在输入的字。
    React.useEffect(() => {
        if (query === written.current) return;
        written.current = query;
        setText(query);
    }, [query]);
    const set = React.useCallback(
        (next: string) => {
            written.current = next;
            setText(next);
            setQuery(next);
        },
        [setQuery],
    );
    return [text, set];
}

/** 不进地址的页面状态（列表的页码与排序）按历史条目存取，后退回来时还在（见 @ocellus/design 的 useKeptState）。 */
export const keptState = {
    read: (name: string): unknown => entries.at(historyIdx()).values[name],
    write: (name: string, value: unknown) => {
        entries.at(historyIdx()).values[name] = value;
    },
};
