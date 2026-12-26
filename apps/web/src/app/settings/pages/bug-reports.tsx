import { SessionName } from "@/agent";
import { sessionHref } from "@/lib/console";
import {
    Archive,
    ArchiveRestore,
    Bot,
    Brain,
    Bug,
    ChevronRight,
    CircleCheck,
    type LucideIcon,
    Trash2,
    User,
    Wrench,
} from "lucide-react";
import { Link, useSearchParam } from "@/navigation";
import * as React from "react";
import { toast } from "sonner";
import { textLink } from "@ocellus/design";
import { CopyButton } from "@ocellus/design";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { ListLine, ListLineAction, ListLineFacts, ListLineRow } from "@ocellus/design";
import { useWide } from "@/window";
import { KeyHints } from "@/window/key-hints";
import { LedgerLayout } from "@ocellus/design";
import { CardRowsSkeleton } from "@ocellus/design";
import { RelTime } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { CategoryTag } from "@ocellus/design";
import { Alert, AlertDescription } from "@ocellus/design";
import { TablePagination } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import type { MessageKey } from "@/i18n";
import { archiveBugReport, deleteBugReport, useBugReportCounts, useBugReports } from "@/agent/lib/client";
import { roleLabel } from "@/agent/lib/meta";
import type { AgentBugReport } from "@/agent/lib/types";
import { formatTimeTZ } from "@ocellus/design";
import { focusTriageRow, useTriage } from "@/lib/use-triage";
import { cn } from "@ocellus/design";

const CATEGORY: Record<AgentBugReport["category"], { label: MessageKey; icon: LucideIcon }> = {
    behavior: { label: "settings.bugs.behavior", icon: Brain },
    product: { label: "settings.bugs.product", icon: Wrench },
};

type Tab = "open" | "archived";

/** 尚未落盘的乐观变更（to 为 null 表示删除），待列表与计数分别刷新后清除。 */
interface Change {
    report: AgentBugReport;
    from: Tab;
    to: Tab | null;
    archivedAt: string | null;
    rowsDone?: boolean;
    countsDone?: boolean;
}

export default function BugReportsPage() {
    const t = useT();
    // 键位提示窄屏不显示（KeyHints），此时不把它交给筛选位，免得窄屏出一个展开后空无一物的筛选键
    const wide = useWide();
    const [tab, setTab] = useSearchParam<Tab>("tab", "open");
    const page = useBugReports(tab === "archived");
    const counts = useBugReportCounts();
    const { loading, error } = page;
    const refresh = () => {
        page.reload();
        counts.reload();
    };
    // 乐观变更叠加于列表与计数；列表刷新置 rowsDone，计数刷新置 countsDone，均就绪后清除
    const [changes, setChanges] = React.useState<ReadonlyMap<number, Change>>(new Map());
    const settled = React.useRef({ rows: new Set<number>(), counts: new Set<number>() });
    const confirm = (part: "rows" | "counts") => {
        const ids = settled.current[part];
        if (ids.size === 0) return;
        settled.current[part] = new Set();
        setChanges((m) => {
            const next = new Map(m);
            for (const id of ids) {
                const c = next.get(id);
                if (!c) continue;
                const done = { ...c, [part === "rows" ? "rowsDone" : "countsDone"]: true };
                if (done.rowsDone && done.countsDone) next.delete(id);
                else next.set(id, done);
            }
            return next;
        });
    };
    // biome-ignore lint/correctness/useExhaustiveDependencies: 只在新的一页到了时确认
    React.useEffect(() => confirm("rows"), [page.items]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 只在新的计数到了时确认
    React.useEffect(() => confirm("counts"), [counts.data]);

    const change = (b: AgentBugReport, to: Tab | null, archivedAt: string | null) => {
        settled.current.rows.delete(b.id);
        settled.current.counts.delete(b.id);
        setChanges((m) => {
            const from = m.get(b.id)?.from ?? (b.archived_at ? "archived" : "open");
            return new Map(m).set(b.id, { report: b, from, to, archivedAt });
        });
    };
    const drop = (id: number) =>
        setChanges((m) => {
            const next = new Map(m);
            next.delete(id);
            return next;
        });
    // 写操作触发 BUG_REPORTS 重取，新数据到达后确认
    const settle = (id: number) => {
        settled.current.rows.add(id);
        settled.current.counts.add(id);
    };

    // 服务端分页叠加乐观变更，并补回跨页撤销回本栏的条目
    const onPage = new Set(page.items.map((b) => b.id));
    const back = [...changes.values()]
        .filter((c) => !c.rowsDone && c.to === tab && !onPage.has(c.report.id))
        .map((c) => c.report);
    const list = [...page.items, ...back]
        .flatMap((b) => {
            const c = changes.get(b.id);
            const shown = c && !c.rowsDone ? (c.to ? { ...b, archived_at: c.archivedAt } : null) : b;
            return shown && (tab === "archived") === Boolean(shown.archived_at) ? [shown] : [];
        })
        .sort((a, b) => b.id - a.id);
    const shift = (t: Tab) =>
        [...changes.values()].reduce((n, c) => (c.countsDone ? n : n - Number(c.from === t) + Number(c.to === t)), 0);
    const openCount = counts.data ? counts.data.open + shift("open") : undefined;
    const archivedCount = counts.data ? counts.data.archived + shift("archived") : undefined;

    const scope = React.useRef<HTMLDivElement>(null);
    const { offer, focusNeighbor } = useTriage({
        rows: list,
        keys: {
            e: (b) => toggleArchived(b),
            "#": (b) => remove(b),
            Delete: (b) => remove(b),
            Backspace: (b) => remove(b),
        },
        scope,
    });

    // 乐观切换归档状态（to 为 null 表示待处理），失败回滚，撤销恢复前值并聚焦
    const setArchived = async (b: AgentBugReport, to: string | null, undoable = true) => {
        const from = b.archived_at;
        if (undoable) focusNeighbor(b.id);
        else requestAnimationFrame(() => focusTriageRow(b.id));
        change(b, to ? "archived" : "open", to);
        const res = await archiveBugReport(b.id, to !== null);
        if (!res.ok) {
            drop(b.id);
            toast.error(res.message);
            return;
        }
        settle(b.id);
        if (undoable) {
            offer({
                verb: to ? t("settings.bugs.archived") : t("settings.bugs.reopened"),
                summary: to ? "settings.bugs.archivedCount" : "settings.bugs.reopenedCount",
                title: b.title,
                undo: () => void setArchived({ ...b, archived_at: to }, from, false),
            });
        }
    };
    const toggleArchived = (b: AgentBugReport) => void setArchived(b, b.archived_at ? null : new Date().toISOString());

    // 乐观移除，撤销窗口结束后发出删除请求
    const remove = (b: AgentBugReport) => {
        focusNeighbor(b.id);
        change(b, null, b.archived_at);
        offer({
            verb: t("settings.bugs.deleted"),
            summary: "settings.bugs.deletedCount",
            title: b.title,
            undo: () => {
                drop(b.id);
                requestAnimationFrame(() => focusTriageRow(b.id));
            },
            settle: async () => {
                const res = await deleteBugReport(b.id);
                if (!res.ok) {
                    drop(b.id);
                    toast.error(res.message);
                    return;
                }
                settle(b.id);
            },
        });
    };

    return (
        <LedgerLayout
            ref={scope}
            className="w-full max-w-4xl"
            title={t("settings.bugs.title")}
            description={t("settings.bugReports.description")}
            refresh={{ loading, reload: refresh }}
            tabs={
                <Segmented
                    ariaLabel={t("settings.bugs.state")}
                    value={tab}
                    onChange={setTab}
                    options={[
                        { value: "open", label: t("settings.bugs.open"), count: openCount },
                        { value: "archived", label: t("settings.bugs.archived"), count: archivedCount },
                    ]}
                />
            }
            filters={
                wide ? (
                    <KeyHints
                        items={[
                            [["J", "K"], t("settings.bugs.move")],
                            [["E"], tab === "open" ? t("settings.bugs.archive") : t("settings.bugs.moveBack")],
                            [["#"], t("settings.bugs.delete")],
                            [["Z"], t("settings.bugs.undo")],
                        ]}
                    />
                ) : undefined
            }
        >
            <div className="min-w-0">
                {error ? (
                    <Alert variant="destructive">
                        <AlertDescription>{error}</AlertDescription>
                    </Alert>
                ) : loading && page.items.length === 0 ? (
                    <CardRowsSkeleton />
                ) : list.length > 0 ? (
                    <>
                        <ListLine as="div" topBorder>
                            {list.map((b) => (
                                <ReportRow
                                    key={b.id}
                                    b={b}
                                    onArchive={() => toggleArchived(b)}
                                    onDelete={() => remove(b)}
                                />
                            ))}
                        </ListLine>
                        <TablePagination
                            page={page.page}
                            pageSize={page.pageSize}
                            total={page.total}
                            onPageChange={page.setPage}
                            onPageSizeChange={page.setPageSize}
                            className="border-t-0 bg-transparent px-0"
                        />
                    </>
                ) : tab === "archived" ? (
                    <EmptyState icon={Archive} title={t("settings.bugs.noArchived")} />
                ) : (archivedCount ?? 0) > 0 ? (
                    <EmptyState icon={CircleCheck} title={t("settings.bugs.allDone")} />
                ) : (
                    <ListEmpty kind="never" icon={Bug} noun={t("settings.bugs.nouns")} />
                )}
            </div>
        </LedgerLayout>
    );
}

function ReportRow({ b, onArchive, onDelete }: { b: AgentBugReport; onArchive: () => void; onDelete: () => void }) {
    const t = useT();
    const [open, setOpen] = React.useState(false);
    const category = CATEGORY[b.category] ?? CATEGORY.behavior;
    const byUser = b.reporter === "user";
    const isArchived = !!b.archived_at;

    return (
        <ListLineRow
            as="div"
            open={open}
            onOpenChange={setOpen}
            chevron={false}
            data-triage-id={b.id}
            triggerProps={{ "data-triage-focus": "" }}
            lead={
                <ChevronRight
                    aria-hidden
                    className={cn(
                        "mt-[2.5px] size-3.5 shrink-0 text-subtle-foreground transition-transform duration-150",
                        open && "rotate-90",
                    )}
                />
            }
            align="start"
            title={<span className="block truncate">{b.title}</span>}
            sub={<ListLineFacts facts={[roleLabel(b.role), b.model]} />}
            meta={
                <span className="flex items-center gap-2.5">
                    <CategoryTag icon={byUser ? User : Bot}>
                        {t(byUser ? "settings.bugs.fromUser" : "settings.bugs.fromAgent")}
                    </CategoryTag>
                    <CategoryTag icon={category.icon}>{t(category.label)}</CategoryTag>
                    <span className="w-16 text-right">
                        <RelTime value={b.created_at} />
                    </span>
                </span>
            }
            actions={
                <>
                    <ListLineAction
                        label={isArchived ? t("settings.bugs.reopen") : t("settings.bugs.archive")}
                        hint="E"
                        keyShortcuts="E"
                        onClick={onArchive}
                        icon={isArchived ? ArchiveRestore : Archive}
                    />
                    <ListLineAction
                        label={t("settings.bugs.delete")}
                        hint="#"
                        keyShortcuts="Shift+3 Delete"
                        onClick={onDelete}
                        icon={Trash2}
                        danger
                    />
                </>
            }
            contentClassName="pt-1 pb-4"
        >
            <div className="flex flex-col gap-3 pl-6.5">
                {byUser ? (
                    <Part label={t("settings.bugs.userDescription")}>
                        <span className="block border-l-2 border-border pl-2.5">{b.what_happened}</span>
                    </Part>
                ) : (
                    <Part label={t("settings.bugs.whatHappened")}>{b.what_happened}</Part>
                )}
                {b.user_said ? (
                    <Part label={t("settings.bugs.userSaid")}>
                        <span className="block border-l-2 border-border pl-2.5">{b.user_said}</span>
                    </Part>
                ) : null}
                {b.repro ? <Part label={t("settings.bugs.repro")}>{b.repro}</Part> : null}
                {b.evidence ? <Part label={t("settings.bugs.evidence")}>{b.evidence}</Part> : null}
                {b.cause ? <Part label={t("settings.bugs.cause")}>{b.cause}</Part> : null}
                <div className="flex items-center gap-2 pt-1">
                    <Link
                        href={sessionHref(b.session_id, b.workspace_id)}
                        className={cn("text-xs", "max-w-80 truncate", textLink)}
                    >
                        <SessionName id={b.session_id} />
                    </Link>
                    <RelTime value={b.created_at} className="pointer-fine:hidden" />
                    <span className="flex-1" />
                    <CopyButton value={reportText(t, b)} label={t("settings.bugs.copy")} />
                </div>
            </div>
        </ListLineRow>
    );
}

function Part({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="flex flex-col gap-1">
            <span className="text-xs text-subtle-foreground">{label}</span>
            <div className="text-sm break-words whitespace-pre-wrap text-foreground select-text">{children}</div>
        </div>
    );
}

function reportText(t: T, b: AgentBugReport): string {
    const byUser = b.reporter === "user";
    const part = (label: MessageKey, text: string) => `- ${t(label)}${t("common.labelSeparator")}${text}`;
    const lines = [
        b.title,
        part(byUser ? "settings.bugs.userDescription" : "settings.bugs.whatHappened", b.what_happened),
    ];
    if (b.user_said) lines.push(part("settings.bugs.userSaid", b.user_said));
    if (b.repro) lines.push(part("settings.bugs.repro", b.repro));
    if (b.evidence) lines.push(part("settings.bugs.evidence", b.evidence));
    if (b.cause) lines.push(part("settings.bugs.cause", b.cause));
    lines.push(
        part(
            "settings.bugs.source",
            [
                t(byUser ? "settings.bugs.fromUser" : "settings.bugs.fromAgent"),
                t("settings.bugs.session", { id: b.session_id }),
                roleLabel(b.role),
                b.model || t("settings.bugs.defaultModel"),
                formatTimeTZ(b.created_at),
            ].join(t("common.listSeparator")),
        ),
    );
    return lines.join("\n");
}
