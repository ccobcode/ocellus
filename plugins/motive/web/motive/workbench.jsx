import { nodeContent } from "../../src/content.js";
import { TasksBoardSection } from "./tasks-pane";
import * as React from "react";
import { Shapes } from "lucide-react";
import {
    DataRow,
    DataTable,
    EMPTY_TEXT,
    FilterPills,
    LedgerLayout,
    ListEmpty,
    Segmented,
    TextCell,
    TimeCell,
    TitleCell,
    cn,
    searchWidth,
    useLocalList,
} from "@ocellus/design";
import { CATEGORIES, kindLabel, shortID } from "./kind-meta";
import { openNode, useTeamState, useSinceLast, useWorkbench } from "./data";
import { filterBoard, searchQuery } from "./search-model";
import { SearchField } from "./search-field";
import { Shape, StatusCell, kindIcon } from "./node-mark";
import { labels, t } from "./i18n";
import {
    PAGE_SIZE,
    automatorOff,
    createdOf,
    taskStatus,
    isNewSince,
    newestFirst,
    stanceCounts,
} from "./workbench-model";

const creator = (by) =>
    by?.kind === "session" ? t("who.sessionNo", { id: by.id }) : by?.kind === "user" ? t("who.you") : t("who.system");
const createdISO = (node) => {
    const at = createdOf(node);
    return at ? new Date(at * 1000).toISOString() : null;
};

const BOARD = CATEGORIES;
const KIND_ICON = Object.fromEntries(BOARD.map((kind) => [kind, kindIcon(kind)]));
const BOARD_NOUN = labels("board.noun", BOARD);
const LOG_KIND = labels("logKind", ["file", "command", "note", "http", "user"]);
const HYPOTHESIS_FILTERS = ["unverified", "supported", "refuted", "contested"];

function hypothesisStance(stance) {
    const supports = stance?.supports ?? 0;
    const refutes = stance?.refutes ?? 0;
    if (supports > 0 && refutes > 0) return "contested";
    if (supports > 0) return "supported";
    if (refutes > 0) return "refuted";
    return "unverified";
}

function boardColumns(tab) {
    switch (tab) {
        case "knowledge":
            return [
                { key: "node", header: kindLabel("knowledge") },
                { key: "basis", header: t("rel.basis"), width: 96 },
                { key: "status", header: t("list.col.status"), width: 112 },
                { key: "source", header: t("board.col.source"), width: 120 },
                { key: "time", header: t("list.col.time"), width: 112 },
            ];
        case "log":
            return [
                { key: "node", header: kindLabel("log") },
                { key: "type", header: t("board.col.type"), width: 112 },
                { key: "source", header: t("board.col.source"), width: 120 },
                { key: "time", header: t("list.col.time"), width: 112 },
            ];
        case "hypothesis":
            return [
                { key: "node", header: kindLabel("hypothesis") },
                { key: "supports", header: t("board.col.supports"), width: 88 },
                { key: "refutes", header: t("board.col.refutes"), width: 88 },
                { key: "status", header: t("list.col.status"), width: 112 },
                { key: "source", header: t("board.col.source"), width: 120 },
                { key: "time", header: t("list.col.time"), width: 112 },
            ];
        default:
            return [
                { key: "node", header: t("board.col.node") },
                { key: "kind", header: t("list.col.kind"), width: 96 },
                { key: "status", header: t("list.col.status"), width: 112 },
                { key: "source", header: t("board.col.source"), width: 120 },
                { key: "time", header: t("list.col.time"), width: 112 },
            ];
    }
}

/** 黑板一级分区: 跨分类检索与分表浏览任务, 假设, 知识库与日志. */
export function WorkbenchPane({ workspaceID, openTab }) {
    const { data, error, reload } = useWorkbench(workspaceID);
    const [kind, setKind] = React.useState("all");
    const byKind = React.useMemo(() => {
        const map = {};
        for (const node of data?.graph?.nodes ?? []) {
            map[node.kind] ??= [];
            map[node.kind].push(node);
        }
        return map;
    }, [data]);
    const tasks = React.useMemo(() => new Map((data?.tasks ?? []).map((task) => [task.task_id, task])), [data]);
    const lists = React.useMemo(() => Object.fromEntries(BOARD.map((k) => [k, byKind[k] ?? []])), [byKind]);
    const [query, setQuery] = React.useState("");
    const [narrow, setNarrow] = React.useState("all");
    const [stanceFilter, setStanceFilter] = React.useState("");
    const search = (value) => {
        setQuery(value);
        setNarrow("all");
    };
    const searchRef = React.useRef(null);
    const shown = React.useMemo(() => filterBoard(lists, query), [lists, query]);
    const searching = searchQuery(query) !== "";
    const tab = searching ? narrow : kind;
    const tabKinds = React.useMemo(() => (tab === "all" ? BOARD : [tab]), [tab]);
    const stances = React.useMemo(() => stanceCounts(data?.graph?.edges, data?.graph?.nodes), [data]);
    const basisCounts = React.useMemo(() => {
        const sets = new Map();
        const add = (id, other) => {
            let set = sets.get(id);
            if (!set) {
                set = new Set();
                sets.set(id, set);
            }
            set.add(other);
        };
        for (const edge of data?.graph?.edges ?? []) {
            if (edge.rel === "basis") add(edge.source_node_id, edge.target_node_id);
            else if (edge.rel === "produces" || edge.rel === "concludes") add(edge.target_node_id, edge.source_node_id);
        }
        return new Map([...sets].map(([id, set]) => [id, set.size]));
    }, [data]);
    const hypothesisCounts = React.useMemo(() => {
        const counts = { unverified: 0, supported: 0, refuted: 0, contested: 0 };
        for (const node of shown.hypothesis) counts[hypothesisStance(stances.get(node.id))] += 1;
        return counts;
    }, [shown.hypothesis, stances]);
    const rows = React.useMemo(() => {
        const baseRows = tabKinds.flatMap((k) => shown[k]);
        const filteredRows =
            tab === "hypothesis" && stanceFilter
                ? baseRows.filter((node) => hypothesisStance(stances.get(node.id)) === stanceFilter)
                : baseRows;
        return newestFirst(filteredRows);
    }, [shown, tab, tabKinds, stanceFilter, stances]);
    const paged = useLocalList(rows, `${workspaceID}|${tab}|${query}|${tab === "hypothesis" ? stanceFilter : ""}`, {
        pageSize: PAGE_SIZE,
    });
    const base = useSinceLast("board", workspaceID).base;
    const off = automatorOff(useTeamState(workspaceID));
    const open = (node) => openNode(openTab, node);
    const onKeyDown = (event) => {
        const typing = event.target.closest?.("input, textarea, [contenteditable], [role='dialog']");
        if (event.key === "/" && !typing) {
            event.preventDefault();
            searchRef.current?.focus();
        }
    };
    const selectTab = (value) => {
        if (value === tab) return;
        (searching ? setNarrow : setKind)(value);
    };

    const columns = boardColumns(tab);

    const renderRow = (node) => {
        const content = nodeContent(node);
        const primary = content.title || content.description;
        const fresh = isNewSince(node, base);
        const task = node.kind === "task" ? tasks.get(node.id) : null;
        const stance = node.kind === "hypothesis" ? stances.get(node.id) : null;

        const shownNode = task ? taskStatus(task, node.state, off) : null;
        const displayNode = shownNode ? { ...node, state: shownNode.status } : node;

        const summary = task
            ? task.error || task.summary || ""
            : (content.title && content.description !== content.title ? content.description : "") ||
              (node.detail && node.detail !== primary ? node.detail : "");

        const supports = stance?.supports ?? 0;
        const refutes = stance?.refutes ?? 0;
        const basisCount = node.kind === "knowledge" ? (basisCounts.get(node.id) ?? 0) : 0;

        const primaryCell = (
            <TitleCell
                lead={<Shape node={displayNode} />}
                fresh={fresh}
                title={primary}
                onOpen={() => open(node)}
                facts={[
                    { text: node.short_id ?? `#${shortID(node.id)}`, className: "font-mono" },
                    task?.dispatches > 1 ? t("task.dispatches", { n: task.dispatches }) : "",
                    summary ? { text: summary, className: task?.error ? "text-warning" : undefined } : "",
                ]}
            />
        );
        const statusCell = <StatusCell node={displayNode} />;
        const sourceCell = <TextCell>{creator(node.created_by)}</TextCell>;
        const timeCell = <TimeCell at={createdISO(node)} />;

        let cells;
        switch (tab) {
            case "knowledge":
                cells = (
                    <>
                        {primaryCell}
                        <TextCell className={cn("tabular-nums", basisCount > 0 && "text-foreground")}>
                            {basisCount}
                        </TextCell>
                        {statusCell}
                        {sourceCell}
                        {timeCell}
                    </>
                );
                break;
            case "log":
                cells = (
                    <>
                        {primaryCell}
                        <TextCell>{LOG_KIND[node.meta?.kind] ?? node.meta?.kind ?? EMPTY_TEXT}</TextCell>
                        {sourceCell}
                        {timeCell}
                    </>
                );
                break;
            case "hypothesis":
                cells = (
                    <>
                        {primaryCell}
                        <TextCell className={cn("tabular-nums", supports > 0 && "font-medium text-success")}>
                            {supports}
                        </TextCell>
                        <TextCell className={cn("tabular-nums", refutes > 0 && "font-medium text-danger")}>
                            {refutes}
                        </TextCell>
                        {statusCell}
                        {sourceCell}
                        {timeCell}
                    </>
                );
                break;
            default:
                cells = (
                    <>
                        {primaryCell}
                        <TextCell>{kindLabel(node.kind)}</TextCell>
                        {statusCell}
                        {sourceCell}
                        {timeCell}
                    </>
                );
        }

        return <DataRow key={node.id}>{cells}</DataRow>;
    };

    const categoryBar = (
        <Segmented
            ariaLabel={t("board.category")}
            value={tab}
            onChange={selectTab}
            options={[
                {
                    value: "all",
                    label: t("board.all"),
                    count: data ? BOARD.reduce((n, k) => n + shown[k].length, 0) : undefined,
                },
                ...BOARD.map((k) => ({
                    value: k,
                    label: kindLabel(k),
                    icon: KIND_ICON[k],
                    count: data ? shown[k].length : undefined,
                })),
            ]}
        />
    );

    const searchField = (
        <SearchField
            value={query}
            label={t("board.search")}
            placeholder={t("search.placeholder")}
            inputRef={searchRef}
            onChange={search}
            onKeyDown={(event) => {
                if (event.key !== "Escape") return;
                search("");
                event.currentTarget.blur();
                event.preventDefault();
                event.stopPropagation();
            }}
            className={searchWidth}
        />
    );
    const frame = ({ sub = null, create = null, body }) => (
        <LedgerLayout
            title={t("board.label")}
            tabs={
                <>
                    {categoryBar}
                    {sub}
                </>
            }
            search={searchField}
            create={create}
        >
            <section aria-label={t("board.label")} className="flex min-h-0 min-w-0 flex-1 flex-col">
                {body}
            </section>
        </LedgerLayout>
    );

    return (
        // biome-ignore lint/a11y/noStaticElementInteractions: 分区的快捷键 (如 / 聚焦搜索) 从里面的控件冒泡上来处理, 这一块本身不可聚焦
        <div className="flex min-h-0 min-w-0 flex-1 flex-col outline-none" onKeyDown={onKeyDown}>
            {tab === "task" ? (
                <TasksBoardSection
                    workspaceID={workspaceID}
                    openTab={openTab}
                    query={query}
                    onClearSearch={() => search("")}
                    onChanged={reload}
                    frame={frame}
                />
            ) : (
                frame({
                    sub:
                        tab === "hypothesis" ? (
                            <FilterPills
                                label={t("rel.verifies")}
                                value={stanceFilter}
                                allCount={data ? shown.hypothesis.length : undefined}
                                options={HYPOTHESIS_FILTERS.map((key) => ({
                                    key,
                                    label: t(`hypothesis.filter.${key}`),
                                    count: data ? hypothesisCounts[key] : undefined,
                                }))}
                                onChange={setStanceFilter}
                            />
                        ) : null,
                    body: (
                        <DataTable
                            columns={columns}
                            list={{ ...paged, loading: !data && !error, error, reload }}
                            empty={
                                searching || (tab === "hypothesis" && stanceFilter) ? (
                                    <ListEmpty
                                        kind="filtered"
                                        onClear={() => {
                                            search("");
                                            setStanceFilter("");
                                        }}
                                    />
                                ) : (
                                    <ListEmpty
                                        kind="never"
                                        icon={tab === "all" ? Shapes : KIND_ICON[tab]}
                                        noun={tab === "all" ? t("board.nodes") : BOARD_NOUN[tab]}
                                    />
                                )
                            }
                        >
                            {paged.items.map(renderRow)}
                        </DataTable>
                    ),
                })
            )}
        </div>
    );
}
