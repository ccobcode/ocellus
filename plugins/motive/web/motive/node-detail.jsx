import { nodeContent } from "../../src/content.js";
import * as React from "react";
import { Combine, ExternalLink, LayoutDashboard, LocateFixed, Plus } from "lucide-react";
import { toast } from "sonner";
import {
    Button,
    DataRow,
    DesignLink,
    ListEmpty,
    ListLineFacts,
    SimpleTable,
    Skeleton,
    TextCell,
    TitleCell,
    SeverityBadge,
    cn,
} from "@ocellus/design";
import { ArticleMarkdown, usePageTitle, useWorkspaceNav } from "@ocellus/runtime";
import { REL_LABEL, kindLabel, shortID } from "./kind-meta";
import {
    nodeHref,
    nodeTitle,
    post,
    put,
    requestGraphLocate,
    requestGraphTrace,
    useGoalConsolidation,
    useGraph,
    useGraphTrace,
    useNode,
    useTeamState,
} from "./data";
import { GoalAbandonDialog, GoalEditDialog, GoalFinishDialog } from "./goals-pane";
import { NewTaskDialog } from "./tasks-pane";
import { connectionsByFlow, traceLabel } from "./graph-model";
import { TraceButton } from "./trace-button";
import { PAUSED, automatorOff, dispatchDisplayStatus, displayNodeOf, nodeDisplayState } from "./workbench-model";
import { duration, goalsUsing, noteOf, readGraph, relName, seconds, whoLong, whoShort } from "./chain-model";
import { Shape, StatusCell, nodeStatus, toneText } from "./node-mark";
import { stamp } from "./list-view";
import { labels, t } from "./i18n";

const ACTIVE_DISPATCH = new Set(["running", "failed"]);

/** 各节点种类在详情区展示的 meta 字段映射（资源省略明文凭证）。 */
const FIELDS = {
    goal: [
        ["remark", "detail.field.notes"],
        ["closedReason", "detail.field.closedReason"],
        ["finishSummary", "detail.field.finishSummary"],
    ],
    host: [
        ["host", "detail.field.host"],
        ["kind", "board.col.type"],
        ["source", "detail.field.origin"],
        ["cdn", "detail.field.cdn"],
        ["assetCount", "detail.field.assetCount"],
    ],
    asset: [
        ["host", "detail.field.host"],
        ["port", "detail.field.port"],
        ["transport", "detail.field.transport"],
        ["protocol", "detail.field.protocol"],
        ["assetID", "detail.field.ocellusID"],
    ],
    library: [
        ["claim", "detail.field.statement"],
        ["statusReason", "detail.field.statusReason"],
    ],
    log: [
        ["kind", "list.col.kind"],
        ["summary", "detail.field.summary"],
    ],
    hypothesis: [
        ["claim", "detail.field.claim"],
        ["reason", "detail.field.reason"],
    ],
    finding: [
        ["category", "detail.field.category"],
        ["summary", "detail.field.summary"],
        ["derivationReason", "detail.field.derivationReason"],
        ["ocellusID", "detail.field.ocellusID"],
    ],
    resource: [
        ["kind", "board.col.type"],
        ["address", "detail.field.address"],
        ["username", "detail.field.username"],
        ["source", "board.col.source"],
        ["ocellusID", "detail.field.ocellusID"],
    ],
    task: [
        ["action", "detail.field.action"],
        ["reason", "detail.field.reason"],
        ["role", "detail.field.role"],
    ],
    goal_review: [["reason", "detail.field.reason"]],
};

const OUTCOME = labels("detail.outcome", ["supports", "refutes"]);

function Section({ title, hint, children }) {
    return (
        <section className="flex flex-col gap-2.5 border-t border-border pb-[18px] pt-4 first:border-t-0 first:pt-1">
            {title ? (
                <h3 className="flex items-baseline gap-2 text-xs font-medium text-foreground">
                    {title}
                    {hint ? <span className="font-normal text-muted-foreground">{hint}</span> : null}
                </h3>
            ) : null}
            {children}
        </section>
    );
}

/** 与详情共用分段尺寸，只占位未知的文字。 */
export function NodeDetailSkeleton() {
    return (
        <div className="flex min-w-0 flex-col" aria-busy="true">
            <Section>
                <div className="flex min-h-6 items-center gap-2">
                    <Skeleton className="size-4" />
                    <Skeleton className="h-4 w-3/4" />
                </div>
                <div className="flex h-6 items-center gap-1.5">
                    <Skeleton className="h-6 w-24" />
                    <Skeleton className="h-6 w-20" />
                </div>
            </Section>
            <Section>
                <div className="flex gap-x-8">
                    {[0, 1, 2].map((item) => (
                        <div key={item} className="flex flex-col gap-1">
                            <span className="flex h-4 items-center">
                                <Skeleton className="h-2.5 w-10" />
                            </span>
                            <span className="flex h-4 items-center">
                                <Skeleton className="h-3 w-16" />
                            </span>
                        </div>
                    ))}
                </div>
            </Section>
            <Section>
                <div className="grid grid-cols-[72px_minmax(0,1fr)] gap-x-3 gap-y-2">
                    {[0, 1, 2].map((row) => (
                        <React.Fragment key={row}>
                            <span className="flex h-5 items-center">
                                <Skeleton className="h-2.5 w-12" />
                            </span>
                            <span className="flex h-5 items-center">
                                <Skeleton className="h-3 w-3/4" />
                            </span>
                        </React.Fragment>
                    ))}
                </div>
            </Section>
        </div>
    );
}
const RecordFacts = ({ items }) => (
    <dl className="flex flex-wrap gap-x-8 gap-y-3 text-xs">
        {items
            .filter((item) => item?.[1])
            .map(([label, value]) => (
                <div key={label} className="flex min-w-0 max-w-full flex-col gap-1">
                    <dt className="text-muted-foreground">{label}</dt>
                    <dd className="min-w-0 select-text break-words text-foreground">{value}</dd>
                </div>
            ))}
    </dl>
);
const Tally = ({ items }) => (
    <span className="inline-flex flex-wrap gap-x-3">
        {items
            .filter(([label, n]) => label && n > 0)
            .map(([label, n, className]) => (
                <span key={label}>
                    <span className={className}>{label}</span> <span className="tabular-nums text-foreground">{n}</span>
                </span>
            ))}
    </span>
);
const Fields = ({ rows }) => (
    <dl className="grid grid-cols-[72px_minmax(0,1fr)] gap-x-3 gap-y-2 text-sm">
        {rows.map(([label, value, className]) => (
            <React.Fragment key={label}>
                <dt className="text-xs leading-5 text-muted-foreground">{label}</dt>
                <dd className={cn("min-w-0 select-text whitespace-pre-wrap break-words leading-5", className)}>
                    {value}
                </dd>
            </React.Fragment>
        ))}
    </dl>
);
function SessionLink({ id, children }) {
    const nav = useWorkspaceNav();
    if (!nav || !(Number(id) > 0)) return <>{children}</>;
    return (
        <button
            type="button"
            title={t("detail.openSession")}
            onClick={() => nav.openSession(Number(id))}
            className={inlineLink}
        >
            {children}
        </button>
    );
}

/** Ocellus 桩在控制台里自己的页面地址，缺少有效编号或主机名时返回 null。 */
export function ocellusHref(node, workspaceID) {
    const ws = Number(workspaceID);
    if (!node || !(ws > 0)) return null;
    const meta = node.meta;
    const at = (section, id) => (Number(id) > 0 ? `/organizations/${ws}/${section}/${Number(id)}` : null);
    switch (node.kind) {
        case "finding":
            return at("findings", meta?.ocellusID);
        case "asset":
            return at("assets", meta?.assetID);
        case "host": {
            const host = String(meta?.host ?? "").trim();
            return host ? `/organizations/${ws}/hosts/${encodeURIComponent(host)}` : null;
        }
        case "resource":
            return at("resources", meta?.ocellusID);
        default:
            return null;
    }
}

const inlineLink =
    "focus-ring rounded-sm text-left text-foreground underline decoration-muted-foreground/60 decoration-dotted underline-offset-2 transition-colors hover:decoration-foreground hover:decoration-solid";

/** 关联节点的去处：{ workspaceID, select }；浮在 Graph 上时 select 就地换节点，否则链接到节点自己的页面。 */
const NodeTarget = React.createContext({ workspaceID: 0, select: null });

function NodeLink({ id, ...props }) {
    const { workspaceID, select } = React.useContext(NodeTarget);
    return select ? (
        <button type="button" onClick={() => select(id)} {...props} />
    ) : (
        <DesignLink href={nodeHref(workspaceID, id)} {...props} />
    );
}

function RelSection({ m, off, title, hint, rows, empty = t("detail.none") }) {
    const { workspaceID, select } = React.useContext(NodeTarget);
    const columns = [
        { key: "node", header: t("board.col.node") },
        { key: "kind", header: t("list.col.kind"), width: 112 },
        { key: "state", header: t("list.col.status"), width: 112 },
        { key: "relation", header: t("board.col.relation"), width: 128 },
    ];
    return (
        <Section title={title} hint={hint}>
            {rows.length ? (
                <SimpleTable columns={columns}>
                    {rows.map(({ node, label, note }, i) => {
                        const content = nodeContent(node);
                        const model = m.nodes.get(node.id) ?? node;
                        const shown = displayNodeOf(
                            model,
                            model.kind === "task" ? m.lastDispatch(model.id) : null,
                            off,
                        );
                        return (
                            // biome-ignore lint/suspicious/noArrayIndexKey: 同一个节点可以经不同的关系出现几次，位置区分它们
                            <DataRow key={`${node.id}-${i}`}>
                                <TitleCell
                                    lead={<Shape node={shown} />}
                                    title={content.title || content.description || node.title}
                                    href={select ? undefined : nodeHref(workspaceID, node.id)}
                                    onOpen={select ? () => select(node.id) : undefined}
                                    facts={[
                                        node.short_id ? { text: node.short_id, className: "font-mono" } : "",
                                        content.title && content.description && content.description !== content.title
                                            ? content.description
                                            : "",
                                    ]}
                                />
                                <TextCell>{kindLabel(node.kind)}</TextCell>
                                <StatusCell node={shown} />
                                <TextCell hint={note}>{label}</TextCell>
                            </DataRow>
                        );
                    })}
                </SimpleTable>
            ) : empty ? (
                <p className="text-xs text-muted-foreground">{empty}</p>
            ) : null}
        </Section>
    );
}

/** 依据树回溯关系优先级（先结论/检验，再依据，产出与推翻/取代）。 */
const SOURCE_ORDER = {
    concludes: 0,
    verifies: 0,
    basis: 2,
    produces: 3,
    refutes: 4,
    supersedes: 4,
};

function sourcesOf(m, id) {
    const rows = [
        ...(m.inn.get(id) ?? [])
            .filter((r) => r.kind !== "basis" && r.kind in SOURCE_ORDER)
            .map((r) => ({ id: r.src, r })),
        ...(m.out.get(id) ?? []).filter((r) => r.kind === "basis" && !r.tests).map((r) => ({ id: r.dst, r })),
    ];
    const stale = (row) => (m.nodes.get(row.id)?.state === "invalid" ? 1 : 0);
    return rows.sort((a, b) => SOURCE_ORDER[a.r.kind] - SOURCE_ORDER[b.r.kind] || stale(a) - stale(b));
}

/** 依据树（至多 3 层，36 个节点，环路去重）。 */
function ProofTree({ m, off, node }) {
    const seen = new Set([node.id]);
    let budget = 36;
    let cut = false;
    const build = (id, depth) => {
        const out = [];
        for (const row of sourcesOf(m, id)) {
            const target = m.nodes.get(row.id);
            if (!target || seen.has(target.id)) continue;
            if (budget <= 0) {
                cut = true;
                break;
            }
            budget--;
            seen.add(target.id);
            out.push({
                node: target,
                rel: relName(row.r),
                by: row.r.by ? t("detail.connectedBy", { who: whoShort(m, row.r.by, row.r.byId) }) : "",
                quote: row.r.reason || "",
                kids: depth < 3 && target.kind !== "log" ? build(target.id, depth + 1) : [],
            });
        }
        return out;
    };
    const tree = build(node.id, 1);
    const none = {
        goal: "detail.proof.noneGoal",
        library: "detail.proof.noneLibrary",
        hypothesis: "detail.proof.noneHypothesis",
        finding: "detail.proof.noneFinding",
    }[node.kind];
    const Branch = ({ rows }) =>
        rows.map(({ node: target, rel, by, quote, kids }) => {
            const dispatch = target.kind === "task" ? m.lastDispatch(target.id) : null;
            const shown = displayNodeOf(target, dispatch, off);
            return (
                <div key={target.id} className="flex flex-col">
                    <NodeLink
                        id={target.id}
                        className="grid grid-cols-[14px_minmax(0,1fr)] items-start gap-2 py-1.5 text-left"
                    >
                        <Shape node={shown} className="mt-[3px]" />
                        <span className="flex min-w-0 flex-col gap-0.5">
                            <ListLineFacts className="text-2xs" facts={[rel, by]} />
                            <span className="break-words text-sm text-foreground underline-offset-3 hover:underline">
                                {target.title}
                            </span>
                            <ListLineFacts
                                facts={[
                                    kindLabel(target.kind),
                                    nodeStatus(shown) ? { text: nodeStatus(shown), className: toneText(shown) } : "",
                                    target.by ? whoShort(m, target.by, target.byId) : "",
                                    target.at ? stamp(target.at, m.now) : "",
                                ]}
                            />
                            {quote ? (
                                <span className="select-text border-l-2 border-input pl-2.5 text-xs text-foreground">
                                    {quote}
                                </span>
                            ) : null}
                        </span>
                    </NodeLink>
                    {kids.length ? (
                        <div className="ml-1.5 border-l border-input pl-3.5">
                            <Branch rows={kids} />
                        </div>
                    ) : null}
                </div>
            );
        });
    return (
        <Section title={traceLabel(node.kind)}>
            {tree.length ? (
                <div className="flex flex-col">
                    <Branch rows={tree} />
                    {cut ? <p className="pt-1 text-xs text-muted-foreground">{t("detail.proof.cut")}</p> : null}
                </div>
            ) : (
                <p className="text-xs text-muted-foreground">{t(none)}</p>
            )}
        </Section>
    );
}

function LogContent({ node }) {
    const source = node.meta?.source;
    const where = [source?.path, source?.lines].filter(Boolean).join(":");
    const body = node.meta?.body;
    if (!where && !body) return null;
    return (
        <Section title={t("content.body")}>
            {where ? <p className="break-all font-mono text-xs text-muted-foreground">{where}</p> : null}
            {body ? (
                <pre className="max-h-[360px] select-text overflow-auto whitespace-pre-wrap break-words rounded-md bg-sidebar px-3 py-2.5 font-mono text-code text-foreground ring-1 ring-inset ring-border">
                    {body}
                </pre>
            ) : null}
        </Section>
    );
}

/** 节点详情内容（含图桩与推理节点）；onNavigate 见 NodeView。 */
export function NodeDetail({ workspaceID, id, onNavigate }) {
    const current = id;
    const { data, error, reload } = useGraph(workspaceID);
    const [goalAction, setGoalAction] = React.useState(null); // "edit" | "finish" | "abandon" | "task" | null
    const [goalBusy, setGoalBusy] = React.useState(false);
    const teamState = useTeamState(workspaceID);
    const off = automatorOff(teamState);
    const teamNames = React.useMemo(
        () => new Map((teamState.teams ?? []).map((tm) => [tm.id, tm.name])),
        [teamState.teams],
    );
    const byID = React.useMemo(() => new Map((data?.nodes ?? []).map((node) => [node.id, node])), [data]);
    const m = React.useMemo(() => readGraph(data, { displayState: (raw) => nodeDisplayState(raw, off) }), [data, off]);
    const tracing = useGraphTrace();
    const nav = useWorkspaceNav();
    // 超出 GRAPH_LIMIT 的节点回退为单节点接口读取（含关联边）。
    const inGraph = byID.get(current);
    const single = useNode(workspaceID, data && !inGraph ? current : null);
    const resolvedKind = (inGraph ?? single.data)?.kind ?? "";
    const named = inGraph ?? single.data;
    // 浮在 Graph 上时页面仍是 Graph，不改页名
    usePageTitle(named && !onNavigate ? nodeTitle(named) : "");
    const target = React.useMemo(() => ({ workspaceID, select: onNavigate ?? null }), [workspaceID, onNavigate]);
    const consolidation = useGoalConsolidation(workspaceID, resolvedKind === "goal" ? current : null);
    if (error && !data) return <ListEmpty kind="error" message={error} onRetry={reload} />;
    if (!data) return <NodeDetailSkeleton />;
    const node = inGraph ?? single.data;
    if (!node) {
        if (single.error) return <ListEmpty kind="error" message={single.error} onRetry={single.reload} />;
        return <NodeDetailSkeleton />;
    }
    const content = nodeContent(node);
    const model = m.nodes.get(node.id) ?? { ...node, state: nodeDisplayState(node, off) };
    const edges = data.edges ?? [];
    const flow = connectionsByFlow(
        node.id,
        inGraph
            ? edges.filter((edge) => edge.source_node_id === node.id || edge.target_node_id === node.id)
            : [...(node.depends_on ?? []), ...(node.depended_by ?? [])],
    );
    const other = (edge, otherID) =>
        byID.get(otherID) ?? {
            id: otherID,
            kind: otherID === edge.source_node_id ? edge.source_node_type : edge.target_node_type,
            title: `#${shortID(otherID)}`,
        };
    const edgeRows = (items) =>
        items
            .map(({ edge, otherID }) => ({
                node: other(edge, otherID),
                label:
                    edge.rel === "verifies" && OUTCOME[edge.outcome]
                        ? t("detail.tested", { outcome: OUTCOME[edge.outcome] })
                        : (REL_LABEL[edge.rel] ?? edge.rel),
                note: edge.connected_by
                    ? `${t("detail.connectedBy", { who: whoLong(m, edge.connected_by.kind, edge.connected_by.id) })}${edge.reason ? `${t("common.labelSeparator")}${edge.reason}` : ""}`
                    : edge.reason,
            }))
            .filter((row) => row.node);
    const note = m.nodes.has(node.id) ? noteOf(m, model) : "";
    const portalHref = ocellusHref(node, workspaceID);
    const fields = (FIELDS[node.kind] ?? [])
        .map(([key, label]) => [key, label, node.meta?.[key]])
        .filter(
            ([, , value]) =>
                value !== null &&
                value !== undefined &&
                String(value).trim() &&
                String(value).trim() !== content.title &&
                String(value).trim() !== content.description,
        )
        .map(([key, label, value]) => {
            const text = String(value);
            const fieldHref =
                key === "host"
                    ? ocellusHref({ kind: "host", meta: { host: text } }, workspaceID)
                    : key === "ocellusID" || key === "assetID"
                      ? portalHref
                      : null;
            return [
                t(label),
                fieldHref ? (
                    <DesignLink key={key} href={fieldHref} title={t("detail.openInOcellus")} className={inlineLink}>
                        {text}
                    </DesignLink>
                ) : (
                    text
                ),
            ];
        });
    if (node.kind === "goal") {
        if (node.meta?.teamID > 0) {
            fields.unshift([t("goals.field.team"), teamNames.get(node.meta.teamID) || `#${node.meta.teamID}`]);
        }
        if (node.meta?.sourceTeamID > 0 && node.meta.sourceTeamID !== node.meta.teamID) {
            fields.push([
                t("goals.field.sourceTeam"),
                teamNames.get(node.meta.sourceTeamID) || `#${node.meta.sourceTeamID}`,
            ]);
        }
        if (node.meta?.parentGoalID) {
            const parent = byID.get(node.meta.parentGoalID);
            const label = parent
                ? nodeContent(parent).description || parent.title
                : `#${shortID(node.meta.parentGoalID)}`;
            fields.push([
                t("goals.field.parent"),
                <NodeLink key="parent-goal" id={node.meta.parentGoalID} className={inlineLink}>
                    {label}
                </NodeLink>,
            ]);
        }
    }
    if (node.kind === "library" && note) {
        fields.push([t("detail.field.conclusion"), note]);
        const using = goalsUsing(m, node.id);
        if (using > 1) fields.push([t("detail.field.goalsUsing"), String(using)]);
    }
    if (node.kind === "host" && Array.isArray(node.meta?.assets) && node.meta.assets.length > 0) {
        fields.push([
            t("detail.field.assets"),
            node.meta.assets.map((asset) => asset.label).join(t("common.listSeparator")),
            "font-mono text-xs",
        ]);
    }
    if (node.kind === "resource" && node.meta?.extra && Object.keys(node.meta.extra).length > 0) {
        fields.push([t("detail.field.extra"), JSON.stringify(node.meta.extra, null, 2), "font-mono text-xs"]);
    }
    if (node.kind === "finding" && node.meta?.severity)
        fields.push([
            t("detail.field.severity"),
            <SeverityBadge key="severity" size="sm" severity={node.meta.severity} />,
        ]);
    const suggestions = node.kind === "goal_review" ? (node.meta?.suggestions ?? []) : [];
    const dispatches =
        node.kind === "task"
            ? (m.dispatchesOf.get(node.id) ??
              (node.meta?.dispatches ?? [])
                  .map((d) => {
                      const rawState = d.hostStatus ?? d.state ?? d.status ?? "";
                      return {
                          id: d.id ?? d.nodeID,
                          kind: "dispatch",
                          task: node.id,
                          role: d.role ?? node.meta?.role ?? "",
                          session: d.sessionID ?? d.residentSessionID ?? null,
                          state: dispatchDisplayStatus(rawState, off),
                          at: seconds(d.createdAt ?? d.at),
                          started: seconds(d.startedAt ?? d.started),
                          ended: seconds(d.endedAt ?? d.ended),
                          error: d.error ?? "",
                      };
                  })
                  .sort((a, b) => a.at - b.at))
            : [];
    const attempts = [...dispatches].reverse();
    const shown = displayNodeOf(model, dispatches.at(-1) ?? null, off);
    const state = shown.state;
    const owned =
        node.kind === "goal" ? [...m.nodes.values()].filter((x) => x.kind === "task" && x.goal === node.id) : [];
    const lastOf = (task) => m.lastDispatch(task.id) ?? task;
    const ownedCounts = new Map();
    for (const task of owned) {
        const last = lastOf(task);
        const label = nodeStatus(last);
        const [, n = 0] = ownedCounts.get(label) ?? [];
        ownedCounts.set(label, [label, n + 1, toneText(last)]);
    }
    const ownedRows = owned
        .filter((task) => ACTIVE_DISPATCH.has(m.lastDispatch(task.id)?.state))
        .map((task) => ({ node: task, label: nodeStatus(lastOf(task)) }));
    const goalTarget =
        node.kind === "goal"
            ? {
                  id: node.id,
                  title: content.title || node.title,
                  remark: node.meta?.remark ?? "",
                  team_id: node.meta?.teamID ?? 0,
                  status: node.meta?.status ?? state,
              }
            : null;
    const reopenGoal = async () => {
        if (!goalTarget) return;
        setGoalBusy(true);
        const res = await put(workspaceID, `goals/${encodeURIComponent(goalTarget.id)}`, { status: "open" });
        setGoalBusy(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        reload();
        single.reload();
        consolidation.reload();
    };
    const consolidateGoal = async () => {
        if (!goalTarget) return;
        setGoalBusy(true);
        const res = await post(workspaceID, `goals/${encodeURIComponent(goalTarget.id)}/consolidation`, {});
        setGoalBusy(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        consolidation.reload();
        reload();
        single.reload();
    };
    const cons = consolidation.data;
    const Heading = onNavigate ? "h2" : "h1";
    return (
        <NodeTarget.Provider value={target}>
            <div className="flex min-w-0 flex-col wrap-anywhere">
                <Section>
                    <div className="flex min-w-0 items-start gap-2">
                        <Shape node={shown} size="lg" className="mt-[3px]" />
                        <Heading className="min-w-0 select-text text-pretty break-words text-md font-medium text-foreground">
                            {content.title || kindLabel(node.kind)}
                        </Heading>
                    </div>
                    {tracing !== null || nav || portalHref || goalTarget ? (
                        <div className="flex flex-wrap gap-1.5">
                            {goalTarget ? (
                                goalTarget.status === "open" ? (
                                    <>
                                        <Button size="xs" disabled={goalBusy} onClick={() => setGoalAction("finish")}>
                                            {t("goals.action.finish")}
                                        </Button>
                                        <Button
                                            variant="outline"
                                            size="xs"
                                            disabled={goalBusy}
                                            onClick={() => setGoalAction("task")}
                                        >
                                            <Plus />
                                            {t("tasks.new")}
                                        </Button>
                                        <Button
                                            variant="outline"
                                            size="xs"
                                            disabled={goalBusy}
                                            onClick={() => setGoalAction("abandon")}
                                        >
                                            {t("goals.action.abandon")}
                                        </Button>
                                        <Button
                                            variant="ghost"
                                            size="xs"
                                            disabled={goalBusy}
                                            onClick={() => setGoalAction("edit")}
                                        >
                                            {t("goals.action.edit")}
                                        </Button>
                                    </>
                                ) : (
                                    <Button
                                        variant="outline"
                                        size="xs"
                                        disabled={goalBusy}
                                        onClick={() => void reopenGoal()}
                                    >
                                        {t("goals.action.reopen")}
                                    </Button>
                                )
                            ) : null}
                            {goalTarget && cons ? (
                                <Button
                                    variant="outline"
                                    size="xs"
                                    disabled={goalBusy || Boolean(cons.blocker) || cons.library === 0}
                                    title={cons.blocker || undefined}
                                    onClick={() => void consolidateGoal()}
                                >
                                    <Combine />
                                    {cons.requested
                                        ? t("goals.action.consolidating")
                                        : cons.library > 0
                                          ? `${t("goals.action.consolidate")} (${cons.library})`
                                          : t("goals.action.consolidate")}
                                </Button>
                            ) : null}
                            {tracing !== null || nav ? (
                                <Button
                                    variant="outline"
                                    size="xs"
                                    onClick={() => {
                                        if (!requestGraphLocate(node.id)) nav?.openPane("motive/graph");
                                    }}
                                >
                                    <LocateFixed />
                                    {t("detail.locate")}
                                </Button>
                            ) : null}
                            {portalHref ? (
                                <Button variant="outline" size="xs" asChild>
                                    <DesignLink href={portalHref}>
                                        <ExternalLink />
                                        <span className="min-w-0 truncate">{t("detail.openInOcellus")}</span>
                                    </DesignLink>
                                </Button>
                            ) : null}
                            {tracing !== null ? (
                                <TraceButton
                                    kind={node.kind}
                                    on={tracing === node.id}
                                    onClick={() => requestGraphTrace(node.id)}
                                />
                            ) : null}
                            {nav ? (
                                <Button
                                    variant="ghost"
                                    size="xs"
                                    className="text-muted-foreground"
                                    onClick={() => nav.openPane("overview")}
                                >
                                    <LayoutDashboard />
                                    {t("detail.inOverview")}
                                </Button>
                            ) : null}
                        </div>
                    ) : null}
                </Section>
                <Section>
                    <RecordFacts
                        items={[
                            content.title ? [t("list.col.kind"), kindLabel(node.kind)] : null,
                            nodeStatus(shown)
                                ? [
                                      t("list.col.status"),
                                      <span
                                          key="status"
                                          className={cn("font-medium", toneText(shown))}
                                          title={state === PAUSED.status ? PAUSED.hint : undefined}
                                      >
                                          {nodeStatus(shown)}
                                      </span>,
                                  ]
                                : null,
                            [
                                t("detail.fact.id"),
                                <span key="id" className="font-mono">
                                    {node.short_id ? <span className="mr-1.5">{node.short_id}</span> : null}
                                    <span className="text-muted-foreground">#{node.id}</span>
                                </span>,
                            ],
                            model.by
                                ? [
                                      t("board.col.source"),
                                      model.by === "session" ? (
                                          <SessionLink key="by" id={model.byId}>
                                              {whoLong(m, model.by, model.byId)}
                                          </SessionLink>
                                      ) : (
                                          whoLong(m, model.by, model.byId)
                                      ),
                                  ]
                                : null,
                            model.at ? [t("list.col.time"), stamp(model.at, m.now)] : null,
                        ]}
                    />
                </Section>
                {content.description && content.description !== content.title ? (
                    <Section title={t("content.description")}>
                        <ArticleMarkdown text={content.description} workspaceID={workspaceID} size="xs" />
                    </Section>
                ) : null}
                {fields.length ? (
                    <Section>
                        <Fields rows={fields} />
                    </Section>
                ) : null}
                {suggestions.length ? (
                    <Section title={t("detail.suggestions")}>
                        <ul className="flex flex-col gap-2.5">
                            {suggestions.map((item, i) => (
                                // biome-ignore lint/suspicious/noArrayIndexKey: 建议没有自己的键，位置就是先后
                                <li key={i} className="flex flex-col gap-0.5 text-sm">
                                    <span className="select-text">{item.action}</span>
                                    <span className="text-xs text-muted-foreground">{item.reason}</span>
                                </li>
                            ))}
                        </ul>
                    </Section>
                ) : null}
                {attempts.length ? (
                    <Section title={t(attempts.length > 1 ? "detail.attempts" : "detail.dispatch")} hint={model.role}>
                        <SimpleTable
                            columns={[
                                { key: "attempt", header: t("list.col.title") },
                                { key: "state", header: t("list.col.status"), width: 112 },
                                { key: "took", header: t("board.col.took"), width: 112 },
                            ]}
                        >
                            {attempts.map((dispatch, i) => {
                                const session = Number(dispatch.session) > 0 && nav ? Number(dispatch.session) : 0;
                                const open = session ? () => nav.openSession(session) : undefined;
                                return (
                                    <DataRow key={dispatch.id}>
                                        <TitleCell
                                            lead={<Shape node={dispatch} />}
                                            title={
                                                attempts.length > 1
                                                    ? t("detail.attempt", { n: attempts.length - i })
                                                    : t("detail.dispatch")
                                            }
                                            onOpen={open}
                                            facts={[
                                                dispatch.error
                                                    ? { text: dispatch.error, className: "text-warning" }
                                                    : "",
                                            ]}
                                        />
                                        <StatusCell node={dispatch} />
                                        <TextCell>
                                            {dispatch.started
                                                ? dispatch.ended
                                                    ? t("detail.took", {
                                                          duration: duration(dispatch.ended - dispatch.started),
                                                      })
                                                    : t("detail.runningFor", {
                                                          duration: duration(m.now - dispatch.started),
                                                      })
                                                : t("detail.notStarted")}
                                        </TextCell>
                                    </DataRow>
                                );
                            })}
                        </SimpleTable>
                    </Section>
                ) : null}
                {node.kind !== "log" && content.body && content.body !== content.description ? (
                    <Section title={t("content.body")}>
                        <ArticleMarkdown text={content.body} workspaceID={workspaceID} size="xs" />
                    </Section>
                ) : null}
                {["goal", "library", "hypothesis", "finding"].includes(node.kind) && m.nodes.has(node.id) ? (
                    <ProofTree m={m} off={off} node={model} />
                ) : null}
                {node.kind === "goal" ? (
                    <RelSection
                        m={m}
                        off={off}
                        title={t("detail.owned")}
                        hint={<Tally items={[[t("detail.tasks"), owned.length], ...ownedCounts.values()]} />}
                        rows={ownedRows}
                        empty={owned.length ? null : t("detail.noTasks")}
                    />
                ) : null}
                {node.kind === "log" ? <LogContent node={node} /> : null}
                {node.kind === "digest" ? (
                    <Section title={t("detail.digestMembers")}>
                        <div className="flex flex-wrap gap-2">
                            {Object.keys(node.meta?.members ?? {}).map((id) => (
                                <NodeLink key={id} id={id} className="underline">
                                    {m.nodes.get(id)?.short || id}
                                </NodeLink>
                            ))}
                        </div>
                    </Section>
                ) : null}
                <RelSection m={m} off={off} title={t("detail.incoming")} rows={edgeRows(flow.sources)} />
                <RelSection m={m} off={off} title={t("detail.outgoing")} rows={edgeRows(flow.uses)} />
                <RelSection m={m} off={off} title={t("detail.references")} rows={edgeRows(flow.references)} />
                <RelSection m={m} off={off} title={t("detail.referencedBy")} rows={edgeRows(flow.referencedBy)} />
                {goalTarget ? (
                    <>
                        <GoalEditDialog
                            workspaceID={workspaceID}
                            open={goalAction === "edit"}
                            onOpenChange={(v) => {
                                if (!v) setGoalAction(null);
                            }}
                            goal={goalTarget}
                            onSaved={() => {
                                reload();
                                single.reload();
                            }}
                        />
                        <GoalFinishDialog
                            workspaceID={workspaceID}
                            goal={goalTarget}
                            open={goalAction === "finish"}
                            onOpenChange={(v) => {
                                if (!v) setGoalAction(null);
                            }}
                            onSaved={() => {
                                reload();
                                single.reload();
                            }}
                        />
                        <GoalAbandonDialog
                            workspaceID={workspaceID}
                            goal={goalTarget}
                            open={goalAction === "abandon"}
                            onOpenChange={(v) => {
                                if (!v) setGoalAction(null);
                            }}
                            onSaved={() => {
                                reload();
                                single.reload();
                            }}
                        />
                        <NewTaskDialog
                            workspaceID={workspaceID}
                            open={goalAction === "task"}
                            onOpenChange={(v) => {
                                if (!v) setGoalAction(null);
                            }}
                            goalID={goalTarget.id}
                            lockedTeamID={goalTarget.team_id}
                            onCreated={() => {
                                reload();
                                single.reload();
                            }}
                        />
                    </>
                ) : null}
            </div>
        </NodeTarget.Provider>
    );
}
