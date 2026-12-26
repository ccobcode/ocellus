import * as React from "react";
import {
    ArrowDown,
    Box,
    ChevronsDown,
    ChevronsUp,
    List,
    Maximize2,
    Rotate3D,
    Pin,
    PanelRightOpen,
    Pause,
    Play,
    ChevronRight,
    SlidersHorizontal,
    Waypoints,
    X,
    ZoomIn,
    ZoomOut,
} from "lucide-react";
import {
    Button,
    DesignLink,
    fillPage,
    GraphFrame,
    GraphHead,
    GraphHeadRow,
    GraphHeadSub,
    GraphScene,
    GraphSkeleton,
    GraphStage,
    GraphToolButton,
    GraphTools,
    HeaderAction,
    graphCard,
    graphStageMessage,
    ListEmpty,
    ListLineFacts,
    LiveEye,
    MenuEmpty,
    Popover,
    PopoverContent,
    PopoverTrigger,
    Segmented,
    Skeleton,
    cn,
    searchWidth,
} from "@ocellus/design";
import {
    changeText,
    defaultFocusGoal,
    graphChanges,
    highlightByFlow,
    mergeChanges,
    nodeKey,
    referenceLinks,
    referenceSprings,
    SCENE_CONFIG,
    selectGraph,
} from "./graph-model";
import { kindLabel, shortID } from "./kind-meta";
import {
    hasPendingGraphLocate,
    nodeHref,
    provideGraphLocate,
    provideGraphTrace,
    publishGraphTrace,
    useTeamState,
    useGraph,
    useSinceLast,
} from "./data";
import { automatorOff, displayNodeOf, isNewSince, nodeDisplayState } from "./workbench-model";
import { matchesSearch, searchQuery, titleStarts } from "./search-model";
import { SearchField } from "./search-field";
import { NodeView } from "./node-view";
import { LaneLayout } from "./graph3d/layout";
import { CATS, LENSES, NONE, catCards, laneOrder, lensCards, lensOf, readGraph, seconds } from "./chain-model";
import { ListView, stampS } from "./list-view";
import { TraceButton } from "./trace-button";
import { Shape, nodeStatus, toneText } from "./node-mark";
import { lookOf } from "./look";
import { ChipButton } from "./bits";
import { t } from "./i18n";

/** 默认隐藏的辅助节点种类（在"显示"菜单按需展开；goal_review 连同 Automator 登记的系统任务一起开关）。 */
const EXTRA_KINDS = [
    {
        kind: "log",
        get label() {
            return kindLabel("log");
        },
    },
    {
        kind: "resource",
        get label() {
            return kindLabel("resource");
        },
    },
    {
        kind: "goal_review",
        get label() {
            return t("graph.reviewsAndSyntheses");
        },
    },
];
const isExtra = (kind) => EXTRA_KINDS.some((extra) => extra.kind === kind);
const FRESH_MS = 30000;
/** 视图选项（用 getter 延迟读取当前语言）。 */
const VIEWS = [
    {
        value: "3d",
        get label() {
            return t("graph.view.3d");
        },
        icon: Box,
    },
    {
        value: "list",
        get label() {
            return t("graph.view.list");
        },
        icon: List,
    },
];

/** 三维场景容器：管理 GraphScene 生命周期与状态透传（节点与布局由 RelationChainPane 计算）。 */
function GlobalView({ placed, sceneView, freshKeys, fly, onSelect, onOpen, onStub }) {
    const containerRef = React.useRef(null);
    const sceneRef = React.useRef(null);
    const savedScene = React.useRef(null);
    const [sceneError, setSceneError] = React.useState(null);
    const [rotate, setRotate] = React.useState(true);
    const [pinned, setPinned] = React.useState(false);
    // 经 ref 转发回调，避免回调函数变化重建 WebGL 上下文。
    const latest = React.useRef({});
    latest.current = { onSelect, onOpen, onStub };
    const hasNodes = placed.nodes.length > 0;
    React.useEffect(() => {
        if (!hasNodes || !containerRef.current) return undefined;
        let scene;
        try {
            scene = new GraphScene(
                containerRef.current,
                { ...SCENE_CONFIG, text: { aria: t("scene.aria"), fresh: t("scene.new") } },
                {
                    onSelect: (key) => latest.current.onSelect(key),
                    onOpen: (key) => latest.current.onOpen(key),
                    onStub: (lane) => latest.current.onStub(lane),
                    onError: () => setSceneError(t("scene.contextLost")),
                },
            );
        } catch (failure) {
            setSceneError(t("graph.sceneFailed", { error: failure?.message ?? failure }));
            return undefined;
        }
        sceneRef.current = scene;
        return () => {
            savedScene.current = scene.snapshot();
            scene.dispose();
            sceneRef.current = null;
        };
    }, [hasNodes]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 场景随 hasNodes 重建，建好之后要再交一次
    React.useEffect(() => {
        const scene = sceneRef.current;
        if (!scene) return;
        const saved = savedScene.current;
        scene.setGraph(
            saved
                ? { ...placed, nodes: placed.nodes.map((node) => ({ ...node, ...saved.positions.get(node.key) })) }
                : placed,
        );
        if (saved) {
            scene.restore(saved);
            savedScene.current = null;
        }
    }, [placed, hasNodes]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 场景随 hasNodes 重建，建好之后要再交一次
    React.useEffect(() => {
        sceneRef.current?.setFocus(sceneView);
        setPinned(Boolean(sceneRef.current?.physics.nodes.get(sceneView.focus)?.pinned));
    }, [sceneView, placed, hasNodes]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 场景随 hasNodes 重建，建好之后要再交一次
    React.useEffect(() => {
        if (sceneRef.current) sceneRef.current.rotateDrag = rotate;
    }, [rotate, hasNodes]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 场景随 hasNodes 重建，建好之后要再交一次
    React.useEffect(() => {
        sceneRef.current?.setFresh(freshKeys);
    }, [freshKeys, hasNodes]);
    const flown = React.useRef(null);
    React.useEffect(() => {
        if (!fly || flown.current === fly || !placed.nodes.some((node) => node.key === fly.key)) return;
        flown.current = fly;
        sceneRef.current?.focusNode(fly.key);
    }, [fly, placed]);

    return (
        <GraphStage>
            {sceneError ? (
                <div className={graphStageMessage}>
                    <ListEmpty kind="error" message={sceneError} />
                </div>
            ) : hasNodes ? (
                <div ref={containerRef} className="absolute inset-0" />
            ) : (
                <div className={graphStageMessage}>
                    <ListEmpty kind="filtered" />
                </div>
            )}
            {hasNodes && !sceneError ? (
                <GraphTools hint={t(rotate ? "graph.rotateHint" : "graph.panHint")}>
                    <GraphToolButton label={t("graph.rotate")} active={rotate} onClick={() => setRotate(!rotate)}>
                        <Rotate3D />
                    </GraphToolButton>
                    {sceneView.focus ? (
                        <GraphToolButton
                            label={t("graph.pin")}
                            active={pinned}
                            onClick={() => {
                                setPinned(sceneRef.current.physics.togglePin(sceneView.focus));
                                sceneRef.current.invalidate();
                            }}
                        >
                            <Pin />
                        </GraphToolButton>
                    ) : null}
                    <GraphToolButton label={t("graph.zoomIn")} onClick={() => sceneRef.current?.zoomBy(1.3)}>
                        <ZoomIn />
                    </GraphToolButton>
                    <GraphToolButton label={t("graph.zoomOut")} onClick={() => sceneRef.current?.zoomBy(1 / 1.3)}>
                        <ZoomOut />
                    </GraphToolButton>
                    <GraphToolButton label={t("graph.fit")} onClick={() => sceneRef.current?.fit()}>
                        <Maximize2 />
                    </GraphToolButton>
                </GraphTools>
            ) : null}
        </GraphStage>
    );
}

/** 全局视图回放时间条：按节点创建时间刻度逐帧回放（拖至最右返回实时，支持方向键单步跳转）。 */
function TimeBar({ times, goals, at, playing, onScrub, onPlay }) {
    const t0 = times[0];
    const t1 = times[times.length - 1];
    const span = Math.max(1, t1 - t0);
    const label = at == null ? t("graph.live") : stampS(at, Date.now() / 1000);
    const step = (event) => {
        const dir = { ArrowRight: 1, ArrowUp: 1, ArrowLeft: -1, ArrowDown: -1 }[event.key];
        if (!dir) return;
        event.preventDefault();
        const now = at ?? t1;
        onScrub((dir > 0 ? times.find((ts) => ts > now) : times.findLast((ts) => ts < now)) ?? (dir > 0 ? t1 : t0));
    };
    return (
        <div className="flex h-11 shrink-0 items-center gap-2.5 border-t border-border text-xs text-muted-foreground @2xl:px-4 @max-2xl:px-3">
            <button
                type="button"
                aria-label={playing ? t("graph.pause") : t("graph.replay")}
                title={playing ? t("graph.pause") : t("graph.replay")}
                onClick={onPlay}
                className="grid size-7 shrink-0 place-items-center rounded-md bg-fill text-foreground hover:bg-fill-strong [&_svg]:size-[13px]"
            >
                {playing ? <Pause /> : <Play />}
            </button>
            <div className="relative h-7 min-w-20 flex-1">
                <div aria-hidden className="pointer-events-none absolute inset-x-0 top-[13px] h-px bg-border" />
                {[...new Set(times.map((ts) => Math.round(((ts - t0) / span) * 400) / 4))].map((left) => (
                    <i
                        key={left}
                        aria-hidden
                        className="pointer-events-none absolute top-[9px] h-2.5 w-px bg-input"
                        style={{ left: `${left}%` }}
                    />
                ))}
                {goals.map((ts) => (
                    <i
                        key={`g${ts}`}
                        aria-hidden
                        className="pointer-events-none absolute top-[9px] h-2.5 w-0.5 bg-foreground"
                        style={{ left: `${((ts - t0) / span) * 100}%` }}
                    />
                ))}
                <input
                    type="range"
                    min={t0}
                    max={t1}
                    step={1}
                    value={at ?? t1}
                    aria-label={t("graph.time")}
                    aria-valuetext={label}
                    onChange={(event) => onScrub(Number(event.target.value))}
                    onKeyDown={step}
                    className="absolute inset-0 h-7 w-full cursor-pointer appearance-none bg-transparent outline-none [&::-moz-range-thumb]:h-5 [&::-moz-range-thumb]:w-[3px] [&::-moz-range-thumb]:rounded-sm [&::-moz-range-thumb]:border-0 [&::-moz-range-thumb]:bg-live [&::-moz-range-track]:bg-transparent [&::-webkit-slider-runnable-track]:h-7 [&::-webkit-slider-thumb]:mt-1 [&::-webkit-slider-thumb]:h-5 [&::-webkit-slider-thumb]:w-[3px] [&::-webkit-slider-thumb]:appearance-none [&::-webkit-slider-thumb]:rounded-sm [&::-webkit-slider-thumb]:bg-live"
                />
            </div>
            {/* 固定宽度避免实时与回放时间戳切换引起时间条抖动 */}
            <span
                className={cn(
                    "w-[8.5rem] shrink-0 truncate tabular-nums text-foreground @max-2xl:w-auto",
                    at != null && "font-medium",
                )}
            >
                {label}
            </span>
        </div>
    );
}

function ToolbarPopover({ label, icon: Icon, children }) {
    return (
        <Popover>
            <PopoverTrigger asChild>
                <HeaderAction icon={Icon}>{label}</HeaderAction>
            </PopoverTrigger>
            <PopoverContent
                align="end"
                aria-label={label}
                className="flex w-[360px] flex-col gap-3 overscroll-contain px-4 py-3.5 text-xs text-foreground [scrollbar-gutter:stable] [&>*]:shrink-0 [&_h4]:text-xs [&_h4]:font-medium"
            >
                {children}
            </PopoverContent>
        </Popover>
    );
}

const Rows = ({ one, children }) => (
    <div
        className={cn(
            "grid gap-x-3 gap-y-1.5",
            one ? "grid-cols-1" : "grid-cols-[repeat(auto-fit,minmax(min(100%,9rem),1fr))]",
        )}
    >
        {children}
    </div>
);
const Row = ({ children }) => {
    const [icon, ...text] = React.Children.toArray(children);
    return (
        <span className="inline-flex min-w-0 items-start gap-2 [&>svg]:mt-px">
            {icon}
            <span className="min-w-0 flex-1 [&>span]:ml-1.5">{text}</span>
        </span>
    );
};
const Hint = ({ children }) => <span className="text-muted-foreground">{children}</span>;

function LineSample({ dashed = false }) {
    return (
        <svg
            aria-hidden
            viewBox="0 0 28 8"
            className={cn("h-2 w-7 shrink-0", dashed ? "text-muted-foreground" : "text-foreground")}
        >
            <path d="M1 4H22" stroke="currentColor" strokeWidth="1.5" strokeDasharray={dashed ? "3 2.5" : undefined} />
            <path d="M21 1.25 27 4l-6 2.75z" fill="currentColor" />
        </svg>
    );
}

function Legend() {
    return (
        <>
            <h4>{t("legend.shapes")}</h4>
            <Rows>
                {["goal", "host", "asset", "hypothesis", "task", "library", "finding"].map((kind) => (
                    <Row key={kind}>
                        <Shape node={{ kind, state: "valid" }} />
                        {kindLabel(kind)}
                    </Row>
                ))}
                {EXTRA_KINDS.map(({ kind, label }) => (
                    <Row key={kind}>
                        <Shape node={{ kind, state: "valid" }} />
                        {kind === "goal_review" ? t("graph.review") : label}
                        <Hint>{t("legend.hidden")}</Hint>
                    </Row>
                ))}
            </Rows>
            <h4>{t("legend.colors")}</h4>
            <Rows one>
                <Row>
                    <Shape node={{ kind: "task", state: "in_progress" }} />
                    {t("legend.inProgress")}
                </Row>
                <Row>
                    <Shape node={{ kind: "hypothesis", state: "invalid" }} />
                    {t("legend.failed")}
                </Row>
                <Row>
                    <Shape node={{ kind: "goal", state: "met" }} />
                    {t("legend.met")}
                </Row>
                <Row>
                    <Shape node={{ kind: "task", state: "abandoned" }} />
                    {t("legend.abandoned")}
                </Row>
                <Row>
                    <Shape node={{ kind: "task", state: "completed" }} />
                    {t("legend.other")}
                </Row>
            </Rows>
            <h4>{t("legend.lines")}</h4>
            <Hint>{t("legend.flow")}</Hint>
            <Rows one>
                <Row>
                    <LineSample />
                    {t("legend.solid")}
                </Row>
                <Row>
                    <LineSample dashed />
                    {t("legend.dashed")}
                </Row>
                <Row>
                    <LineSample dashed />
                    {t("legend.dashedSelected")}
                    <Hint>{t("legend.whenSelected")}</Hint>
                </Row>
            </Rows>
        </>
    );
}

function Option({ title, hint, stacked, children }) {
    return (
        <div className={cn("flex gap-2.5", stacked ? "flex-col" : "items-center justify-between")}>
            <span className="flex min-w-0 flex-col">
                {title}
                {hint ? <small className="text-2xs text-muted-foreground">{hint}</small> : null}
            </span>
            {children}
        </div>
    );
}

function GraphSearch({ data, m, folded, onPick, inputRef }) {
    const [query, setQuery] = React.useState("");
    const [open, setOpen] = React.useState(false);
    const [index, setIndex] = React.useState(0);
    const results = React.useMemo(() => {
        const text = searchQuery(query);
        if (!text) return [];
        return data.nodes
            .filter((node) => matchesSearch(node, text))
            .sort((a, b) => Number(titleStarts(b, text)) - Number(titleStarts(a, text)))
            .slice(0, 8);
    }, [query, data]);
    const at = Math.min(index, Math.max(0, results.length - 1));
    const pick = (node) => {
        onPick(node.id);
        setQuery("");
        setOpen(false);
    };
    return (
        <SearchField
            value={query}
            label={t("graph.searchNodes")}
            inputRef={inputRef}
            className={searchWidth}
            onBlur={(event) => !event.currentTarget.contains(event.relatedTarget) && setOpen(false)}
            onFocus={() => setOpen(true)}
            onChange={(text) => {
                setQuery(text);
                setIndex(0);
                setOpen(true);
            }}
            onKeyDown={(event) => {
                if (event.key === "ArrowDown") setIndex(Math.min(at + 1, results.length - 1));
                else if (event.key === "ArrowUp") setIndex(Math.max(at - 1, 0));
                else if (event.key === "Enter" && results[at]) pick(results[at]);
                else if (event.key === "Escape") {
                    setQuery("");
                    event.currentTarget.blur();
                } else return;
                event.preventDefault();
                event.stopPropagation();
            }}
        >
            {open && query.trim() ? (
                <div
                    role="listbox"
                    aria-label={t("graph.results")}
                    className="popover-surface absolute right-0 top-9 z-40 max-h-[340px] w-[min(380px,calc(100cqw-4rem))] overflow-y-auto rounded-lg p-1"
                >
                    {results.length ? (
                        results.map((node, i) => {
                            const model = m.nodes.get(node.id) ?? node;
                            const shown = displayNodeOf(model, model.kind === "task" ? m.lastDispatch(model.id) : null);
                            const status = nodeStatus(shown);
                            return (
                                <button
                                    key={node.id}
                                    type="button"
                                    role="option"
                                    aria-selected={i === at}
                                    onClick={() => pick(node)}
                                    className="flex w-full items-start gap-2.5 rounded-sm px-2.5 py-2 text-left hover:bg-fill aria-selected:bg-fill"
                                >
                                    <Shape node={shown} className="mt-[3px]" />
                                    <span className="flex min-w-0 flex-col">
                                        <span className="truncate text-xs text-foreground">{node.title}</span>
                                        <ListLineFacts
                                            className="text-2xs"
                                            facts={[
                                                kindLabel(node.kind),
                                                status ? { text: status, className: toneText(shown) } : "",
                                                {
                                                    text: node.short_id ?? `#${shortID(node.id)}`,
                                                    className: "font-mono",
                                                },
                                                folded(node.id) ? t("graph.folded") : "",
                                            ]}
                                        />
                                    </span>
                                </button>
                            );
                        })
                    ) : (
                        <MenuEmpty />
                    )}
                </div>
            ) : null}
        </SearchField>
    );
}

function ChangePill({ text, onGo, onClose }) {
    return (
        <div
            role="status"
            className="border border-border-strong bg-background absolute bottom-3.5 left-1/2 z-[12] flex h-[34px] max-w-[calc(100%-24px)] -translate-x-1/2 items-center gap-2 rounded-full pl-3 pr-1.5 text-xs font-medium text-foreground"
        >
            <LiveEye size={14} />
            <span className="truncate">{text}</span>
            <button
                type="button"
                onClick={onGo}
                className="inline-flex h-6 shrink-0 items-center gap-1 rounded-full bg-primary px-2.5 text-xs font-medium text-primary-foreground hover:opacity-90"
            >
                <ArrowDown className="size-3" />
                {t("graph.view")}
            </button>
            <button
                type="button"
                aria-label={t("graph.dismiss")}
                title={t("graph.dismiss")}
                onClick={onClose}
                className="grid size-6 shrink-0 place-items-center rounded-full text-muted-foreground hover:bg-fill hover:text-foreground"
            >
                <X className="size-3" />
            </button>
        </div>
    );
}

const without = (set, value) => {
    if (!set.has(value)) return set;
    const next = new Set(set);
    next.delete(value);
    return next;
};
const toggled = (set, value) => (set.has(value) ? without(set, value) : new Set([...set, value]));

/** Graph 加载态骨架屏（与载入后共用外框与时间条占位，供 Suspense 与数据加载前复用）。 */
export function RelationChainSkeleton() {
    return (
        <GraphSkeleton
            title={t("graph.title")}
            description={t("graph.subtitle")}
            footer={
                <div className="flex h-11 shrink-0 items-center gap-2.5 border-t border-border @2xl:px-4 @max-2xl:px-3">
                    <Skeleton className="size-7 shrink-0" />
                    <Skeleton className="h-px min-w-20 flex-1 rounded-none" />
                </div>
            }
        />
    );
}

export function RelationChainPane({ workspaceID }) {
    const [detailID, setDetailID] = React.useState(null);
    const [cold, setCold] = React.useState(false);
    const [expandedDigests, setExpandedDigests] = React.useState([]);
    const { data, error, reload } = useGraph(workspaceID, {
        cold: String(cold),
        expand_digest_ids: expandedDigests.join(","),
    });
    const off = automatorOff(useTeamState(workspaceID));
    const [view, setView] = React.useState("3d");
    const [lens, setLens] = React.useState("all");
    const [listNewest, setListNewest] = React.useState(0);
    // 回放时刻（Unix 秒），null 表示实时。
    const [replay, setReplay] = React.useState(null);
    const [playing, setPlaying] = React.useState(false);
    const [focus, setFocus] = React.useState(null);
    const [cycle, setCycle] = React.useState({});
    const [extraKinds, setExtraKinds] = React.useState(() => new Set());
    const [collapsed, setCollapsed] = React.useState(() => new Set());
    const [fly, setFly] = React.useState(null);
    const [tracing, setTracing] = React.useState(false);
    const searchRef = React.useRef(null);
    const m = React.useMemo(() => readGraph(data, { displayState: (raw) => nodeDisplayState(raw, off) }), [data, off]);
    const rawByID = React.useMemo(() => new Map((data?.nodes ?? []).map((node) => [node.id, node])), [data]);
    const lensIDs = React.useMemo(() => (lens === "all" ? null : lensCards(m, lens)), [m, lens]);
    const lensCounts = React.useMemo(
        () => Object.fromEntries(LENSES.filter((l) => l.test).map((l) => [l.id, lensCards(m, l.id).size])),
        [m],
    );

    const graph = React.useMemo(() => {
        const selected = selectGraph(data, { expandedKinds: extraKinds });
        const keyOf = (node) => nodeKey(node.kind, node.id);
        const visible = new Set(selected.nodes.map(keyOf));
        return {
            nodes: selected.nodes.map((raw) => {
                const model = m.nodes.get(raw.id) ?? raw;
                const shown = displayNodeOf(model, model.kind === "task" ? m.lastDispatch(model.id) : null);
                return {
                    key: keyOf(raw),
                    id: raw.id,
                    kind: raw.kind,
                    title: raw.title ?? "",
                    lane: m.lane.get(raw.id) ?? NONE,
                    at: m.nodes.get(raw.id)?.at ?? 0,
                    ...lookOf(shown),
                };
            }),
            links: selected.edges.map((edge) => ({
                id: edge.edge_id,
                source: nodeKey(edge.source_node_type, edge.source_node_id),
                target: nodeKey(edge.target_node_type, edge.target_node_id),
                rel: edge.rel,
                at: seconds(edge.created_at),
            })),
            springs: referenceSprings(data?.edges ?? [], selected.nodes, visible),
            refs: referenceLinks(data?.edges ?? [], visible),
        };
    }, [data, m, extraKinds]);
    const keyByID = React.useMemo(() => new Map(graph.nodes.map((node) => [node.id, node.key])), [graph]);
    const idByKey = React.useMemo(() => new Map(graph.nodes.map((node) => [node.key, node.id])), [graph]);
    const focusKey = focus ? (keyByID.get(focus) ?? null) : null;
    const highlight = React.useMemo(
        () =>
            focusKey
                ? highlightByFlow(
                      (data?.nodes ?? []).map((node) => nodeKey(node.kind, node.id)),
                      (data?.edges ?? []).map((edge) => ({
                          id: edge.edge_id,
                          source: nodeKey(edge.source_node_type, edge.source_node_id),
                          target: nodeKey(edge.target_node_type, edge.target_node_id),
                      })),
                      focusKey,
                      { in_depth: "all", out_depth: tracing ? "0" : "all" },
                  )
                : null,
        [data, focusKey, tracing],
    );

    // 选中节点所在团保持展开，其余已收起目标折叠为计数环。
    const focusLane = focus && m.nodes.get(focus)?.kind !== "goal" ? (m.lane.get(focus) ?? null) : null;
    const laneSize = React.useMemo(() => {
        const sizes = new Map();
        for (const n of m.nodes.values()) {
            const lane = m.lane.get(n.id);
            if (n.kind === "goal" || n.kind === "goal_review" || !lane || lane === NONE) continue;
            sizes.set(lane, (sizes.get(lane) ?? 0) + 1);
        }
        return sizes;
    }, [m]);
    const drawn = React.useMemo(() => {
        const folded = new Set([...collapsed].filter((lane) => lane !== focusLane && keyByID.has(lane)));
        const hidden = new Set(graph.nodes.filter((n) => folded.has(n.lane) && n.id !== n.lane).map((n) => n.key));
        const shown = (key) => !hidden.has(key);
        return {
            nodes: graph.nodes.filter((n) => shown(n.key)),
            links: graph.links.filter((l) => shown(l.source) && shown(l.target)),
            springs: graph.springs.filter((s) => shown(s.source) && shown(s.target)),
            refs: graph.refs.filter((r) => shown(r.source) && shown(r.target)),
            hidden,
            folded,
            stubs: [...folded].map((lane) => ({
                lane,
                anchor: keyByID.get(lane),
                label: t("graph.foldedCount", { count: laneSize.get(lane) ?? 0 }),
            })),
        };
    }, [graph, collapsed, focusLane, keyByID, laneSize]);
    // 布局缓存存于分区级 ref（切换列表与 3D 保持位置，切换工作空间重置）。
    const layoutRef = React.useRef(null);
    if (layoutRef.current?.workspaceID !== workspaceID) layoutRef.current = { workspaceID, layout: new LaneLayout() };
    // biome-ignore lint/correctness/useExhaustiveDependencies: 布局记在 layoutRef 里，换工作空间或换视角（graph）时要重新排
    const placed = React.useMemo(() => {
        const springs = [
            ...drawn.links.map((link) => [link.source, link.target, 1]),
            ...drawn.springs.map((spring) => [spring.source, spring.target, 0.2]),
        ];
        const lanes = laneOrder(
            m,
            drawn.nodes.map((node) => node.id),
        );
        const at = layoutRef.current.layout.place(drawn.nodes, lanes, springs);
        return {
            nodes: drawn.nodes.map((node) => ({ ...node, ...at.get(node.key) })),
            links: drawn.links,
            physicsLinks: [
                ...(data?.edges ?? []).map((e) => ({
                    source: nodeKey(e.source_node_type, e.source_node_id),
                    target: nodeKey(e.target_node_type, e.target_node_id),
                    rel: e.rel,
                    at: seconds(e.created_at),
                })),
            ],
            stubs: drawn.stubs.map((stub) => {
                const p = at.get(stub.anchor);
                return { ...stub, x: p.x - 90, y: p.y, z: p.z };
            }),
        };
    }, [drawn, m, workspaceID, graph, data]);
    const times = React.useMemo(
        () => [...new Set(placed.nodes.map((n) => n.at).filter(Boolean))].sort((a, b) => a - b),
        [placed],
    );
    const goalTimes = React.useMemo(
        () => [...new Set(placed.nodes.filter((n) => n.kind === "goal" && n.at).map((n) => n.at))],
        [placed],
    );
    const shown = React.useMemo(() => {
        if (replay == null) return placed;
        const nodes = placed.nodes.filter((n) => n.at <= replay);
        const keys = new Set(nodes.map((n) => n.key));
        return {
            nodes,
            physicsLinks: placed.physicsLinks.filter((l) => l.at <= replay && keys.has(l.source) && keys.has(l.target)),
            links: placed.links.filter((l) => l.at <= replay && keys.has(l.source) && keys.has(l.target)),
            stubs: placed.stubs.filter((s) => keys.has(s.anchor)),
        };
    }, [placed, replay]);
    const replayFresh = React.useMemo(() => {
        if (replay == null) return null;
        const last = times.findLast((ts) => ts <= replay);
        return new Set(shown.nodes.filter((n) => n.at === last).map((n) => n.key));
    }, [replay, times, shown]);
    React.useEffect(() => {
        if (!playing) return undefined;
        const next = replay == null ? times[0] : times.find((ts) => ts > replay);
        const timer = setTimeout(
            () => {
                if (next == null || next >= times[times.length - 1]) {
                    setPlaying(false);
                    setReplay(null);
                } else setReplay(next);
            },
            replay == null ? 0 : Math.max(60, Math.min(400, 24000 / times.length)),
        );
        return () => clearTimeout(timer);
    }, [playing, replay, times]);
    const scrub = (ts) => {
        setPlaying(false);
        setReplay(ts >= times[times.length - 1] ? null : ts);
    };
    const live = () => {
        setPlaying(false);
        setReplay(null);
    };
    const lensKeys = React.useMemo(
        () => (lensIDs ? new Set(graph.nodes.filter((n) => lensIDs.has(n.id)).map((n) => n.key)) : null),
        [lensIDs, graph],
    );
    // 虚线显示策略：选中时仅画高亮路径上的虚线，视角筛选时隐藏，常规态画 always 虚线（见 referenceLinks）。
    const sceneView = React.useMemo(() => {
        const pairs = (keep) => drawn.refs.filter(keep).map((r) => [r.source, r.target]);
        if (highlight)
            return {
                focus: focusKey,
                lit: highlight.nodes,
                edges: highlight.links,
                refs: pairs((r) => highlight.links.has(r.id)),
            };
        if (lensKeys) return { focus: null, lit: lensKeys, edges: null, refs: [] };
        return { focus: null, lit: null, edges: null, refs: pairs((r) => r.always) };
    }, [highlight, focusKey, lensKeys, drawn]);
    const hiddenLit = highlight ? [...highlight.nodes].filter((key) => drawn.hidden.has(key)) : [];

    const focusOn = (id) => {
        const raw = id ? rawByID.get(id) : null;
        if (!raw) return null;
        setFocus(raw.id);
        return raw;
    };
    const select = (id) => {
        const raw = focusOn(id);
        if (!raw) return false;
        setDetailID(raw.id);
        return true;
    };
    const clearFocus = () => {
        setFocus(null);
        setTracing(false);
    };
    /** 确保节点在场景中可见（回到实时，展开隐藏种类与折叠目标团），可选飞向节点。 */
    const reveal = (id, { kinds = [], go = true } = {}) => {
        const raw = rawByID.get(id);
        if (!raw) return;
        if (replay != null && (m.nodes.get(id)?.at ?? 0) > replay) live();
        const extra = [raw.kind, ...kinds].filter(isExtra);
        if (extra.some((kind) => !extraKinds.has(kind))) setExtraKinds((set) => new Set([...set, ...extra]));
        const lane = m.lane.get(id);
        if (lane && lane !== id) setCollapsed((set) => without(set, lane));
        if (go) setFly({ key: nodeKey(raw.kind, raw.id) });
    };
    const traceID = focus && tracing ? focus : null;
    const toggleTrace = (id) => {
        const raw = rawByID.get(id);
        if (!raw) return;
        if (traceID === id) {
            setTracing(false);
            return;
        }
        setTracing(true);
        if (focus !== id) focusOn(id);
        reveal(id, { kinds: raw.kind === "library" ? ["log"] : [], go: false });
    };
    const toggleRef = React.useRef(toggleTrace);
    toggleRef.current = toggleTrace;
    React.useEffect(() => provideGraphTrace((id) => toggleRef.current(id)), []);
    React.useEffect(() => publishGraphTrace(traceID), [traceID]);
    // 读到图数据后注册定位处理器，立即承接打开分区前积压的定位请求。
    const locateRef = React.useRef(null);
    locateRef.current = (id) => {
        setView("3d");
        if (!focusOn(id)) return false;
        reveal(id);
        return true;
    };
    const loaded = Boolean(data);
    // 首次进入或切换工作空间默认聚焦最新目标；若存在待定位请求则跳过默认聚焦。
    const entered = React.useRef(null);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 每个工作空间读到图以后只聚焦一次，用那一刻的图与聚焦函数
    React.useEffect(() => {
        if (!loaded || entered.current === workspaceID) return;
        entered.current = workspaceID;
        if (hasPendingGraphLocate()) return;
        const id = defaultFocusGoal(m);
        if (id && focusOn(id)) reveal(id);
    }, [loaded, workspaceID]);
    React.useEffect(() => (loaded ? provideGraphLocate((id) => locateRef.current(id)) : undefined), [loaded]);

    // 追踪增量变化（ChangePill）与 30s 新节点高亮（含上次离开后新增节点）。
    const left = useSinceLast("graph", workspaceID).left;
    const seen = React.useRef({ workspaceID: null, snapshot: null });
    const [pill, setPill] = React.useState(null);
    const [fresh, setFresh] = React.useState(() => new Map());
    // biome-ignore lint/correctness/useExhaustiveDependencies: 只在图的数据或工作空间变了时比对，上次离开的时刻与 live 取那一刻的
    React.useEffect(() => {
        if (!data) return;
        const same = seen.current.workspaceID === workspaceID;
        const change = graphChanges(same ? seen.current.snapshot : null, data.nodes);
        seen.current = { workspaceID, snapshot: change.snapshot };
        if (!same) {
            const until = Date.now() + FRESH_MS;
            setPill(null);
            setFresh(new Map(data.nodes.filter((node) => isNewSince(node, left)).map((node) => [node.id, until])));
            live();
            return;
        }
        setPill((current) => mergeChanges(current, change));
        if (change.added.length) {
            const until = Date.now() + FRESH_MS;
            setFresh((map) => new Map([...map, ...change.added.map((node) => [node.id, until])]));
        }
    }, [data, workspaceID]);
    const hasFresh = fresh.size > 0;
    React.useEffect(() => {
        if (!hasFresh) return undefined;
        const timer = setInterval(() => {
            const now = Date.now();
            setFresh((map) => {
                const next = new Map([...map].filter(([, until]) => until > now));
                return next.size === map.size ? map : next;
            });
        }, 5000);
        return () => clearInterval(timer);
    }, [hasFresh]);
    const freshKeys = React.useMemo(
        () => new Set([...fresh.keys()].map((id) => keyByID.get(id)).filter(Boolean)),
        [fresh, keyByID],
    );
    const goNewest = () => {
        const id = pill?.newest?.id;
        setPill(null);
        if (!id || !rawByID.has(id)) return;
        if (view === "list") {
            setListNewest((n) => n + 1);
            return;
        }
        reveal(id);
    };
    /** 在当前视角分类中按时间倒序循环定位节点。 */
    const locate = (cat) => {
        const list = catCards(m, cat);
        if (!list.length) return;
        const index = ((cycle[cat.id] ?? -1) + 1) % list.length;
        setCycle((map) => ({ ...map, [cat.id]: index }));
        const id = list[index].id;
        if (view === "list") select(id);
        else focusOn(id);
        reveal(id);
    };
    const onKeyDown = (event) => {
        const typing = event.target.closest?.("input, textarea, [contenteditable]");
        // Esc 依次关闭浮层详情与选中态（浮层已拦截时透传给宿主）。
        if (event.key === "Escape" && !typing) {
            if (event.defaultPrevented) return;
            if (!detailID && !focus) return;
            event.preventDefault();
            if (detailID) setDetailID(null);
            else clearFocus();
        } else if (event.key === "/" && !typing) {
            event.preventDefault();
            searchRef.current?.focus();
        }
    };

    const frame = (body) => (
        // biome-ignore lint/a11y/noStaticElementInteractions: 分区的快捷键（如 / 聚焦搜索）从里面的控件冒泡上来处理，这一块本身不可聚焦
        <div
            className={cn("@container flex min-w-0 flex-col overflow-hidden outline-none", fillPage)}
            onKeyDown={onKeyDown}
        >
            <GraphHead floating={false}>
                <GraphHeadRow title={t("graph.title")} description={t("graph.subtitle")} />
            </GraphHead>
            {body}
        </div>
    );
    if (error && !data) {
        return frame(
            <div className="flex min-h-0 flex-1 flex-col px-5 pt-4">
                <ListEmpty kind="error" message={error} onRetry={reload} />
            </div>,
        );
    }
    if (!data) return <RelationChainSkeleton />;
    if (!data.nodes.length) {
        return frame(
            <div className="flex min-h-0 flex-1 flex-col">
                <ListEmpty kind="never" icon={Waypoints} noun={t("board.nodes")} />
            </div>,
        );
    }

    const focusNode = focus ? (m.nodes.get(focus) ?? null) : null;
    let goals = 0;
    let met = 0;
    let running = 0;
    for (const n of m.nodes.values()) {
        if (n.kind === "goal") {
            goals++;
            if (n.state === "met") met++;
        } else if (n.kind === "task") {
            for (const d of m.dispatchesOf.get(n.id) ?? []) if (d.state === "running") running++;
        }
    }
    const foldedCount = drawn.hidden.size;
    const facts = [
        [t("graph.summary.cards"), drawn.nodes.length],
        [t("graph.summary.nodes"), data.nodes.length],
        [t("graph.summary.rels"), m.rels.length],
        [t("graph.goals"), goals],
        goals ? [t("graph.summary.met"), met] : null,
        foldedCount
            ? [
                  t("graph.summary.folded"),
                  foldedCount,
                  <ChipButton key="restore" onClick={() => setCollapsed(new Set())}>
                      <ChevronsUp />
                      {t("graph.restore")}
                  </ChipButton>,
              ]
            : null,
    ].filter(Boolean);
    const summary = (
        <section className="flex flex-col gap-1 text-muted-foreground">
            <h4 className="text-foreground">{t("graph.summary")}</h4>
            <dl className="grid grid-cols-[max-content_max-content_auto] items-center gap-x-3 gap-y-1">
                {facts.map(([label, value, action]) => (
                    <React.Fragment key={label}>
                        <dt>{label}</dt>
                        <dd className="text-right font-medium tabular-nums text-foreground">{value}</dd>
                        <dd className="flex min-h-5 items-center">{action}</dd>
                    </React.Fragment>
                ))}
            </dl>
            {data.truncated ? (
                <span title={t("graph.truncatedHint")}>{t("graph.truncated", { count: data.nodes.length })}</span>
            ) : null}
        </section>
    );
    let subBar = null;
    if (focusNode && view === "3d") {
        const goalLane = focusNode.kind === "goal" ? focusNode.id : null;
        subBar = {
            main: (
                <>
                    {highlight ? null : <span>{t("graph.kindNotDrawn")}</span>}
                    {hiddenLit.length ? (
                        <ChipButton
                            onClick={() =>
                                setCollapsed((set) => {
                                    const lanes = new Set(hiddenLit.map((key) => m.lane.get(idByKey.get(key))));
                                    return new Set([...set].filter((lane) => !lanes.has(lane)));
                                })
                            }
                        >
                            <ChevronsDown />
                            {t("graph.unfoldThem")}
                        </ChipButton>
                    ) : null}
                    {goalLane ? (
                        <ChipButton
                            title={collapsed.has(goalLane) ? t("graph.unfoldGoal") : t("graph.foldGoal")}
                            aria-label={collapsed.has(goalLane) ? t("graph.unfoldGoal") : t("graph.foldGoal")}
                            onClick={() => setCollapsed((set) => toggled(set, goalLane))}
                        >
                            {collapsed.has(goalLane) ? <ChevronsDown /> : <ChevronsUp />}
                        </ChipButton>
                    ) : null}
                </>
            ),
            end: (
                <>
                    <Button
                        variant="outline"
                        size="xs"
                        title={t("graph.detailsHint")}
                        aria-label={t("graph.details")}
                        onClick={() => select(focusNode.id)}
                    >
                        <PanelRightOpen />
                        <span className="@max-xl:hidden">{t("graph.details")}</span>
                    </Button>
                    <TraceButton
                        compact
                        kind={focusNode.kind}
                        on={traceID === focusNode.id}
                        onClick={() => toggleTrace(focusNode.id)}
                    />
                </>
            ),
        };
    } else if (lens !== "all") {
        subBar = {
            main: (
                <>
                    {CATS[lens].map((cat) => {
                        const count = catCards(m, cat).length;
                        return (
                            <ChipButton
                                key={cat.id}
                                disabled={!count}
                                onClick={() => locate(cat)}
                                title={count ? t("graph.locateHint") : t("graph.none")}
                            >
                                {cat.label} <b>{count}</b>
                            </ChipButton>
                        );
                    })}
                </>
            ),
            end: <span className="max-w-[24rem] truncate @max-3xl:hidden @3xl:block">{lensOf(lens).hint}</span>,
        };
    }

    const selectedRaw = detailID ? rawByID.get(detailID) : null;
    const display = (
        <ToolbarPopover label={t("graph.display")} icon={SlidersHorizontal}>
            <Option stacked title={t("graph.extraTitle")} hint={t("graph.extraHint")}>
                <span className="flex flex-wrap gap-1">
                    {EXTRA_KINDS.map(({ kind, label }) => (
                        <button
                            key={kind}
                            type="button"
                            aria-pressed={extraKinds.has(kind)}
                            onClick={() => setExtraKinds((set) => toggled(set, kind))}
                            className="inline-flex h-6 items-center rounded-[4px] bg-fill px-2 text-xs text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-fill-strong aria-pressed:text-foreground"
                        >
                            {label}
                        </button>
                    ))}
                </span>
            </Option>
            {summary}
            <details className="group">
                <summary className="flex cursor-pointer list-none items-center gap-1 text-xs font-medium [&::-webkit-details-marker]:hidden">
                    <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                    {t("graph.legend")}
                </summary>
                <div className="mt-2 flex flex-col gap-3 [&_h4]:text-xs [&_h4]:font-medium">
                    <Legend />
                </div>
            </details>
        </ToolbarPopover>
    );
    const menu = [
        {
            label: cold ? t("graph.expandAll") : t("graph.foldCold"),
            icon: cold ? ChevronsDown : ChevronsUp,
            onSelect: () => setCold((value) => !value),
        },
        cold &&
            focus &&
            rawByID.get(focus)?.kind === "digest" && {
                label: t("graph.expandDigest"),
                icon: ChevronsDown,
                onSelect: () => setExpandedDigests((ids) => [...new Set([...ids, focus])]),
            },
    ];
    const status = running ? (
        <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <LiveEye size={14} />
            {t("graph.dispatchesRunning", { count: running })}
        </span>
    ) : null;
    const timeBar =
        view === "3d" && times.length > 1 ? (
            <TimeBar
                times={times}
                goals={goalTimes}
                at={replay}
                playing={playing}
                onScrub={scrub}
                onPlay={() => setPlaying((on) => !on)}
            />
        ) : null;
    return (
        <GraphFrame onKeyDown={onKeyDown} footer={timeBar}>
            {view === "3d" ? (
                <GlobalView
                    placed={shown}
                    sceneView={sceneView}
                    freshKeys={replayFresh ?? freshKeys}
                    fly={fly}
                    onSelect={(key) => {
                        if (key) {
                            const node = focusOn(idByKey.get(key) ?? null);
                            if (node) reveal(node.id);
                        } else if (focus) clearFocus();
                    }}
                    onOpen={(key) => select(idByKey.get(key) ?? null)}
                    onStub={(lane) => setCollapsed((set) => without(set, lane))}
                />
            ) : null}
            <GraphHead floating={view === "3d"}>
                <GraphHeadRow
                    title={t("graph.title")}
                    description={t("graph.subtitle")}
                    search={
                        <GraphSearch
                            data={data}
                            m={m}
                            folded={(id) => drawn.hidden.has(keyByID.get(id))}
                            inputRef={searchRef}
                            onPick={(id) => {
                                if (view === "list") select(id);
                                else focusOn(id);
                                reveal(id);
                            }}
                        />
                    }
                    actions={display}
                    menu={menu}
                    tabs={
                        <>
                            <Segmented
                                ariaLabel={t("graph.viewLabel")}
                                value={view}
                                onChange={(next) => {
                                    setView(next);
                                    live();
                                }}
                                options={VIEWS}
                            />
                            <Segmented
                                ariaLabel={t("graph.lens")}
                                value={lens}
                                onChange={(id) => {
                                    setLens(id);
                                    setCycle({});
                                    if (focus) clearFocus();
                                }}
                                options={LENSES.map((l) => ({
                                    value: l.id,
                                    label: l.label,
                                    count: l.test ? lensCounts[l.id] : undefined,
                                }))}
                            />
                        </>
                    }
                    filters={status}
                />
                {subBar ? (
                    <GraphHeadSub>
                        <div className="flex min-w-max items-center gap-2 text-xs text-muted-foreground [&_b]:font-medium [&_b]:tabular-nums [&_b]:text-foreground">
                            <div className="flex min-h-6 min-w-0 flex-1 items-center gap-y-1.5 whitespace-nowrap @lg:gap-x-2 @max-lg:gap-x-1.5">
                                {subBar.main}
                            </div>
                            <div className="flex min-h-6 min-w-0 shrink-0 items-center gap-1.5">{subBar.end}</div>
                        </div>
                    </GraphHeadSub>
                ) : null}
            </GraphHead>
            {view === "list" ? (
                <ListView
                    workspaceID={workspaceID}
                    m={m}
                    lens={lens}
                    onResetLens={() => {
                        setLens("all");
                        setCycle({});
                    }}
                    focus={focus}
                    onSelect={select}
                    toNewest={listNewest}
                />
            ) : null}
            {selectedRaw ? (
                <aside aria-label={t("graph.nodeDetails")} className={cn(graphCard, "w-[min(28rem,calc(100%-24px))]")}>
                    <div className="flex shrink-0 justify-end gap-0.5 px-2 pt-2">
                        <Button variant="ghost" size="icon-xs" asChild>
                            <DesignLink
                                href={nodeHref(workspaceID, selectedRaw.id)}
                                aria-label={t("detail.openPage")}
                                title={t("detail.openPage")}
                            >
                                <Maximize2 />
                            </DesignLink>
                        </Button>
                        <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t("graph.closeDetails")}
                            onClick={() => setDetailID(null)}
                        >
                            <X />
                        </Button>
                    </div>
                    <NodeView workspaceID={workspaceID} id={selectedRaw.id} onNavigate={select} />
                </aside>
            ) : null}
            {pill ? (
                <ChangePill text={changeText(pill, kindLabel)} onGo={goNewest} onClose={() => setPill(null)} />
            ) : null}
        </GraphFrame>
    );
}
