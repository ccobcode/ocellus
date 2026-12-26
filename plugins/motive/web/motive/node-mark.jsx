import { BookOpen, Globe, KeyRound, Lightbulb, ListTodo, ScrollText, Server, Target } from "lucide-react";
import { EMPTY_TEXT, StatusBadge, TextCell, cn } from "@ocellus/design";
import { statusText } from "../../src/status.js";
import { locale } from "./i18n";
import { KIND_SHAPE, lookOf } from "./look";
import { PAUSED } from "./workbench-model";

/** 统一使用描线图标的节点种类（黑板，Graph 列表/搜索/图例，发现，主机，资产，节点详情与 @ 引用共用）。 */
export const KIND_ICON = {
    goal: Target,
    library: BookOpen,
    finding: Lightbulb,
    resource: KeyRound,
    log: ScrollText,
    task: ListTodo,
    host: Server,
    asset: Globe,
};

// ---------- 几何形状与状态色：颜色给状态，几何形状另以实心表示已有结论 ----------
const SHAPE_PATH = {
    circle: <circle cx="8" cy="8" r="5.6" />,
    triangle: <path d="M8 2 14.4 13.4H1.6Z" />,
    play: <path d="M4.2 2.3 13.7 8 4.2 13.7Z" />,
    bar: <rect x="1.5" y="5" width="13" height="6" rx="1.6" />,
    ring: <circle cx="8" cy="8" r="5" />,
    hexagon: <path d="M8 1.6 13.7 4.8V11.2L8 14.4 2.3 11.2V4.8Z" />,
};
const TONE_TEXT = {
    ink: "text-foreground",
    live: "text-live",
    warning: "text-warning-solid",
    danger: "text-danger-solid",
    success: "text-success-solid",
    muted: "text-muted-foreground",
};
const TONE_LABEL_TEXT = {
    ink: "text-muted-foreground",
    live: "text-foreground",
    warning: "text-foreground",
    danger: "text-danger",
    success: "text-muted-foreground",
    muted: "text-muted-foreground",
};
export const toneText = (node) => TONE_LABEL_TEXT[lookOf(node).tone];

/** 节点图标或几何形状标记（sm 11px，默认 14px，lg 16px），按状态着色。 */
export function Shape({ node, kind = node?.kind, state = node?.state, size, className }) {
    const look = lookOf({ ...node, kind, state });
    const box = size === "sm" ? "size-[11px]" : size === "lg" ? "size-4" : "size-3.5";
    const Icon = KIND_ICON[kind];
    if (Icon) {
        return <Icon aria-hidden="true" className={cn("shrink-0", box, TONE_TEXT[look.tone], className)} />;
    }
    const ring = KIND_SHAPE[kind] === "ring";
    return (
        <svg
            viewBox="0 0 16 16"
            aria-hidden="true"
            className={cn(
                "shrink-0 overflow-visible [stroke-linejoin:round] [&>*]:[vector-effect:non-scaling-stroke]",
                box,
                TONE_TEXT[look.tone],
                ring
                    ? "fill-none stroke-current [stroke-width:2.6]"
                    : look.solid
                      ? "fill-current stroke-current [stroke-width:1.2]"
                      : "fill-background stroke-current [stroke-width:1.6]",
                className,
            )}
        >
            {SHAPE_PATH[KIND_SHAPE[kind] ?? "circle"]}
        </svg>
    );
}

export const kindIcon = (kind) =>
    KIND_ICON[kind] ??
    function KindIcon({ className }) {
        return <Shape kind={kind} state="" className={cn(className, "text-current")} />;
    };

export function nodeStatus(node) {
    if (node.kind === "log" || !node.state) return "";
    return statusText(node.state, locale());
}

/** 节点状态色调对应的设计系统状态（同色调与状态图形）。 */
const TONE_STATUS = {
    ink: "idle",
    muted: "idle",
    live: "run",
    warning: "pause",
    danger: "fail",
    success: "done",
};

/** 表格状态列：与 Ocellus 一致用状态标签块（色调同节点形状）。 */
export function StatusCell({ node }) {
    const text = nodeStatus(node);
    return (
        <TextCell hint={node.state === PAUSED.status ? PAUSED.hint : undefined}>
            {text ? (
                <StatusBadge size="sm" status={TONE_STATUS[lookOf(node).tone] ?? "idle"} label={text} />
            ) : (
                EMPTY_TEXT
            )}
        </TextCell>
    );
}
