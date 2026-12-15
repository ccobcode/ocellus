import {
    cn,
    GraphScene,
    GraphStage,
    GraphToolButton,
    GraphTools,
    type GraphView,
    graphCard,
    graphStageMessage,
    ListEmpty,
    Skeleton,
    textLink,
} from "@ocellus/design";
import { Maximize2, ZoomIn, ZoomOut } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { Link, useRouter } from "@/navigation";
import { KindGlyph } from "@/ocellus/app/asset-graph";
import { organizationHref, withinOrganization } from "@/ocellus/app/places";
import { hostHref } from "@/ocellus/components/asset-kit";
import { HostKindBadge, HostSourceBadge, RelationKindTag } from "@/ocellus/components/status";
import {
    buildForest,
    type DerivationForest,
    type DerivationNode,
    type DerivationScene,
    derivationScene,
    lineage,
    litOf,
    matchesOf,
    ringOwner,
    ringsHiding,
} from "@/ocellus/graph/derivation";
import { assetGraphConfig, readableBox } from "@/ocellus/graph/model";
import type { Derivation } from "@/ocellus/lib/client";

function hrefOf(node: DerivationNode, scopedID: number) {
    if (node.kind === "organization") return organizationHref(node.organizationID);
    if (node.kind === "host") return withinOrganization(scopedID || undefined, hostHref(node.title));
    return "/organizations";
}

function NodeMark({ node }: { node: DerivationNode }) {
    const kind = node.kind === "host" ? "host" : node.kind;
    const solid = node.kind === "organization" || node.host?.kind === "ip";
    return (
        <KindGlyph kind={kind} solid={solid} className={node.outside ? "text-muted-foreground" : "text-foreground"} />
    );
}

function NodeButton({
    node,
    current = false,
    onPick,
    children,
}: {
    node: DerivationNode;
    current?: boolean;
    onPick: (key: string) => void;
    children?: React.ReactNode;
}) {
    return (
        <button
            type="button"
            aria-current={current || undefined}
            onClick={() => onPick(node.key)}
            className="flex min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs text-foreground hover:bg-fill aria-[current]:font-medium"
        >
            <NodeMark node={node} />
            <span className="min-w-0 flex-1 truncate font-mono">{node.title}</span>
            {children}
        </button>
    );
}

function CardSection({ title, count, children }: { title: string; count?: number; children: React.ReactNode }) {
    return (
        <section className="flex flex-col gap-0.5">
            <h3 className="flex items-center gap-2 px-1.5 pb-0.5 text-2xs font-medium text-muted-foreground">
                <span>{title}</span>
                {count != null ? <span className="tabular-nums">{count}</span> : null}
            </h3>
            {children}
        </section>
    );
}

const Relations = ({ kinds }: { kinds: readonly string[] }) =>
    kinds.length ? (
        <span className="flex shrink-0 gap-1">
            {kinds.map((k) => (
                <RelationKindTag key={k} kind={k} />
            ))}
        </span>
    ) : null;

function DerivationCard({
    forest,
    selected,
    scopedID,
    onPick,
}: {
    forest: DerivationForest;
    selected: DerivationNode | null;
    scopedID: number;
    onPick: (key: string) => void;
}) {
    const t = useT();
    const root = forest.nodes.get(forest.root) as DerivationNode;
    const node = selected ?? root;
    const nodeOf = (key: string) => forest.nodes.get(key) as DerivationNode;
    const hosts = [...forest.nodes.values()].filter((n) => n.kind === "host" && !n.outside);
    const chain = selected ? lineage(forest, selected.key) : [];
    return (
        <aside aria-label={t("graph.details")} data-derivation-card={node.key} className={cn(graphCard, "w-80")}>
            <header className="flex shrink-0 items-start gap-2.5 px-3.5 pt-3">
                <span className="mt-0.5 flex shrink-0">
                    <NodeMark node={node} />
                </span>
                <span className="min-w-0 flex-1 break-all font-mono text-xs font-medium text-foreground">
                    {node.title}
                </span>
            </header>
            {node.kind === "host" ? (
                <div className="flex shrink-0 flex-wrap items-center gap-2 px-3.5 pt-2">
                    {node.host ? <HostKindBadge kind={node.host.kind} /> : null}
                    {node.registered ? <HostSourceBadge source="registered" /> : null}
                    {node.derived ? <HostSourceBadge source="derived" /> : null}
                    {node.outside ? (
                        <span className="text-xs text-muted-foreground">{t("hosts.derivation.outside")}</span>
                    ) : null}
                </div>
            ) : null}
            <div className="flex min-h-0 flex-col gap-3 overflow-y-auto px-2 py-2.5">
                {!selected ? (
                    <>
                        {/* 登记与仅派生互斥, 两者之和即主机数 */}
                        <dl className="grid grid-cols-3 gap-2 px-1.5 text-xs">
                            {[
                                [t("hosts.derivation.hosts"), hosts.length],
                                [t("hosts.source.registered"), hosts.filter((n) => n.registered).length],
                                [
                                    t("hosts.derivation.derivedOnly"),
                                    hosts.filter((n) => n.derived && !n.registered).length,
                                ],
                            ].map(([label, n]) => (
                                <div key={label} className="flex flex-col gap-0.5">
                                    <dt className="text-muted-foreground">{label}</dt>
                                    <dd className="tabular-nums text-foreground">{n}</dd>
                                </div>
                            ))}
                        </dl>
                        <p className="px-1.5 text-xs text-muted-foreground">{t("hosts.derivation.pick")}</p>
                    </>
                ) : (
                    <>
                        {chain.length > 1 ? (
                            <CardSection title={t("hosts.derivation.lineage")}>
                                <ol className="flex flex-col">
                                    {chain.map((step) => (
                                        <li key={step.key} className="flex min-w-0 flex-col">
                                            <NodeButton node={step} current={step.key === node.key} onPick={onPick}>
                                                <Relations kinds={step.relations} />
                                            </NodeButton>
                                        </li>
                                    ))}
                                </ol>
                            </CardSection>
                        ) : null}
                        {node.alsoFrom.length ? (
                            <CardSection title={t("hosts.derivation.alsoFrom")} count={node.alsoFrom.length}>
                                {node.alsoFrom.map((key) => (
                                    <NodeButton key={key} node={nodeOf(key)} onPick={onPick} />
                                ))}
                            </CardSection>
                        ) : null}
                        {node.children.length ? (
                            <CardSection
                                title={t(node.kind === "host" ? "hosts.derivation.children" : "hosts.derivation.seeds")}
                                count={node.children.length}
                            >
                                {node.children.map((key) => (
                                    <NodeButton key={key} node={nodeOf(key)} onPick={onPick}>
                                        <Relations kinds={nodeOf(key).relations} />
                                    </NodeButton>
                                ))}
                            </CardSection>
                        ) : null}
                        {node.host ? (
                            <dl className="flex items-center gap-2 px-1.5 text-xs">
                                <dt className="text-muted-foreground">{t("hosts.col.assets")}</dt>
                                <dd className="tabular-nums text-foreground">{node.host.assets}</dd>
                            </dl>
                        ) : null}
                    </>
                )}
            </div>
            {node.kind === "all" ? null : (
                <footer className="flex shrink-0 items-center border-t border-border px-3.5 py-2.5">
                    <Link href={hrefOf(node, scopedID)} className={cn("text-xs", textLink)}>
                        {t("graph.openDetail")}
                    </Link>
                </footer>
            )}
        </aside>
    );
}

/** 选中节点的补充血缘虚线 (非主干来源与去向). */
function refsOf(forest: DerivationForest, scene: DerivationScene, key: string | null) {
    const node = key ? forest.nodes.get(key) : undefined;
    if (!node) return [];
    const shown = new Set(scene.nodes.map((n) => n.key));
    return [
        ...node.alsoFrom.filter((k) => shown.has(k)).map((k) => [k, node.key] as const),
        ...node.alsoTo.filter((k) => shown.has(k)).map((k) => [node.key, k] as const),
    ];
}

/** 主机派生树视图: 单击高亮来路与分支, 双击进详情, 点击圆环原地展开; query 高亮并展开匹配节点. */
export function HostDerivation({
    data,
    organizations,
    scopedID,
    query,
}: {
    data: Derivation;
    organizations: readonly { id: number; name: string }[];
    scopedID: number;
    query: string;
}) {
    const t = useT();
    const router = useRouter();
    const forest = React.useMemo(() => buildForest(data, organizations, t("graph.kind.all")), [data, organizations, t]);
    const [expanded, setExpanded] = React.useState<ReadonlySet<string>>(new Set());
    const [selected, setSelected] = React.useState<string | null>(null);
    const matches = React.useMemo(() => matchesOf(forest, query), [forest, query]);
    const openKey = React.useMemo(() => {
        const open = new Set([
            ...expanded,
            ...ringsHiding(
                forest,
                matches.map((n) => n.key),
            ),
        ]);
        if (selected) for (const ring of ringsHiding(forest, [selected])) open.add(ring);
        return [...open].sort().join("\n");
    }, [forest, expanded, matches, selected]);
    const scene = React.useMemo(
        () =>
            derivationScene(forest, new Set(openKey ? openKey.split("\n") : []), (owner, hidden) =>
                t(owner.kind === "host" ? "hosts.derivation.more" : "hosts.derivation.idle", { count: hidden }),
            ),
        [forest, openKey, t],
    );
    const picked = selected ? (forest.nodes.get(selected) ?? null) : null;
    const view = React.useMemo<GraphView>(() => {
        if (picked)
            return {
                focus: picked.key,
                lit: litOf(forest, scene, picked.key),
                edges: null,
                refs: refsOf(forest, scene, picked.key),
            };
        if (matches.length)
            return {
                focus: null,
                lit: new Set(matches.flatMap((n) => lineage(forest, n.key).map((step) => step.key))),
                edges: null,
                refs: [],
            };
        return { focus: null, lit: null, edges: null, refs: [] };
    }, [forest, scene, picked, matches]);

    // 换图锚点优先级: 刚展开的圆环宿主 -> 选中节点及其来路 -> 根
    const anchor = React.useRef<string | null>(null);
    const anchors = () => [
        ...(anchor.current ? [anchor.current] : []),
        ...(selected
            ? lineage(forest, selected)
                  .map((n) => n.key)
                  .reverse()
            : []),
        forest.root,
    ];
    const select = (key: string | null) => {
        const owner = key ? ringOwner(key) : null;
        if (owner) {
            anchor.current = owner;
            setExpanded((before) => new Set(before).add(key as string));
            return;
        }
        setSelected(key);
    };
    const open = (key: string) => {
        const node = forest.nodes.get(key);
        if (node && node.kind !== "all") router.push(hrefOf(node, scopedID));
    };

    return (
        <div
            data-host-derivation=""
            className="relative mb-5 min-h-80 flex-1 overflow-hidden rounded-xl border border-border-subtle"
        >
            <DerivationCanvas
                scene={scene}
                view={view}
                anchors={anchors}
                onPlaced={() => {
                    anchor.current = null;
                }}
                onSelect={select}
                onOpen={open}
            />
            <ul aria-label={t("hosts.derivation.aria")} className="sr-only">
                {scene.nodes.map((n) => (
                    <li key={n.key}>
                        <button type="button" data-derivation-node={n.key} onClick={() => select(n.key)}>
                            {n.title}
                        </button>
                    </li>
                ))}
            </ul>
            <DerivationCard forest={forest} selected={picked} scopedID={scopedID} onPick={(key) => select(key)} />
        </div>
    );
}

/** 静态布局画布: 首次渲染按 readableBox 取景, 换图时平移新布局使锚点保持原位. */
function DerivationCanvas({
    scene,
    view,
    anchors,
    onPlaced,
    onSelect,
    onOpen,
}: {
    scene: DerivationScene;
    view: GraphView;
    anchors: () => string[];
    onPlaced: () => void;
    onSelect: (key: string | null) => void;
    onOpen: (key: string) => void;
}) {
    const t = useT();
    const hostRef = React.useRef<HTMLDivElement>(null);
    const sceneRef = React.useRef<GraphScene | null>(null);
    const framed = React.useRef(false);
    const [failure, setFailure] = React.useState<string | null>(null);
    const latest = React.useRef({ onSelect, onOpen, anchors, onPlaced, t });
    latest.current = { onSelect, onOpen, anchors, onPlaced, t };
    const insets = React.useCallback(() => {
        const card = hostRef.current?.parentElement?.querySelector<HTMLElement>("[data-derivation-card]");
        return { top: 16, right: card ? card.offsetWidth + 32 : 20, bottom: 64, left: 20 };
    }, []);
    const frame = React.useCallback(() => {
        const host = hostRef.current;
        const created = sceneRef.current;
        if (!host || !created) return;
        const { top, right, bottom, left } = insets();
        created.frameBox(
            readableBox(scene.bounds, { w: host.clientWidth - left - right, h: host.clientHeight - top - bottom }),
            true,
        );
    }, [scene, insets]);

    React.useEffect(() => {
        const host = hostRef.current;
        if (!host) return undefined;
        const { t } = latest.current;
        let created: GraphScene;
        try {
            created = new GraphScene(
                host,
                { ...assetGraphConfig({ aria: t("hosts.derivation.aria") }), headOn: true, labelBudget: Infinity },
                {
                    onSelect: (key) => latest.current.onSelect(key),
                    onOpen: (key) => latest.current.onOpen(key),
                    onError: () => setFailure(latest.current.t("graph.contextLost")),
                    insets,
                },
            );
        } catch (err) {
            setFailure(t("graph.sceneFailed", { error: err instanceof Error ? err.message : String(err) }));
            return undefined;
        }
        sceneRef.current = created;
        return () => {
            created.dispose();
            sceneRef.current = null;
        };
    }, [insets]);
    React.useEffect(() => {
        const created = sceneRef.current;
        if (!created) return;
        const at = new Map(scene.nodes.map((n) => [n.key, n]));
        const key = latest.current.anchors().find((k) => created.physics.nodes.has(k) && at.has(k));
        const before = key ? created.physics.nodes.get(key) : undefined;
        const after = key ? at.get(key) : undefined;
        const [dx, dy] = before && after ? [before.x - after.x, before.y - after.y] : [0, 0];
        created.setGraph({
            nodes: dx || dy ? scene.nodes.map((n) => ({ ...n, x: n.x + dx, y: n.y + dy })) : scene.nodes,
            links: dx ? scene.links.map((l) => (l.elbow == null ? l : { ...l, elbow: l.elbow + dx })) : scene.links,
        });
        latest.current.onPlaced();
        if (!framed.current) {
            framed.current = true;
            frame();
        }
    }, [scene, frame]);
    React.useEffect(() => {
        sceneRef.current?.setFocus(view);
    }, [view]);

    if (failure)
        return (
            <div className={graphStageMessage}>
                <ListEmpty kind="error" message={failure} />
            </div>
        );
    return (
        <>
            <GraphStage ref={hostRef} data-derivation-canvas="" />
            <GraphTools hint={t("hosts.derivation.hint")}>
                <GraphToolButton label={t("graph.zoomIn")} onClick={() => sceneRef.current?.zoomBy(1.3)}>
                    <ZoomIn />
                </GraphToolButton>
                <GraphToolButton label={t("graph.zoomOut")} onClick={() => sceneRef.current?.zoomBy(1 / 1.3)}>
                    <ZoomOut />
                </GraphToolButton>
                <GraphToolButton label={t("graph.fit")} onClick={() => sceneRef.current?.fit(true)}>
                    <Maximize2 />
                </GraphToolButton>
            </GraphTools>
        </>
    );
}

export const DerivationSkeleton = () => (
    <div className="relative mb-5 min-h-80 flex-1 overflow-hidden rounded-xl border border-border-subtle">
        <Skeleton className="absolute inset-0 rounded-none" />
    </div>
);
