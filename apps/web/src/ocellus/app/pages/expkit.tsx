import {
    ActionsCell,
    Alert,
    AlertDescription,
    AlertTitle,
    ConfirmDialog,
    DataRow,
    DataTable,
    FilterBar,
    FilterSelect,
    HeaderAction,
    InlineError,
    LedgerLayout,
    ListEmpty,
    Segmented,
    SeverityBadge,
    SourceTag,
    TableCell,
    TextCell,
    TitleCell,
    useLocalList,
} from "@ocellus/design";
import { searchKeywords } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { AlertTriangle, Box, FlaskConical, GitPullRequestDraft, Trash2, User } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { findingCategoryLabel } from "@/ocellus/app/pages/findings";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { StatusBadge } from "@/ocellus/components/status";
import { deleteExpkitRule, useExpkit } from "@/ocellus/lib/client";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

type SourceFilter = "all" | "builtin" | "user";

const SEVERITY_ORDER = ["critical", "high", "medium", "low"] as const;

/** 删除已安装 Expkit 规则的确认对话框; 删除覆盖内置的规则时通过 onDeleted(true) 通知内置版本恢复生效. */
export function ExpkitDeleteDialog({
    rule,
    onClose,
    onDeleted,
}: {
    rule: { id: string; name?: string } | null;
    onClose: () => void;
    onDeleted?: (restored: boolean) => void;
}) {
    const t = useT();
    return (
        <ConfirmDialog
            open={rule !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("expkit.delete.title")}
            confirmText={t("common.delete")}
            onConfirm={async () => {
                if (!rule) return false;
                const res = await deleteExpkitRule(rule.id);
                if (!res.ok) return res.message;
                const restored = Boolean(res.data?.restored);
                toast.success(t(restored ? "expkit.delete.restored" : "expkit.delete.done", { id: rule.id }));
                onDeleted?.(restored);
                return undefined;
            }}
        >
            {rule ? t("expkit.delete.desc", { id: rule.id }) : null}
        </ConfirmDialog>
    );
}

export function ExpkitPage() {
    const t = useT();
    const sections = useSectionTabs("expkit");
    const res = useExpkit();
    const entries = res.data?.items ?? [];
    const broken = res.data?.broken ?? [];
    const loading = res.loading;
    const error = res.error;
    const onReload = () => res.reload();

    const [query, setQuery] = React.useState("");
    const [pendingDelete, setPendingDelete] = React.useState<{ id: string; name?: string } | null>(null);
    const [source, setSource] = React.useState<SourceFilter>("all");
    const [severity, setSeverity] = React.useState("");
    const [category, setCategory] = React.useState("");

    const builtinCount = React.useMemo(() => entries.filter((e) => e.builtin).length, [entries]);
    const userCount = entries.length - builtinCount;

    const severityOptions = React.useMemo(() => {
        const counts = new Map<string, number>();
        for (const e of entries) {
            const s = (e.severity ?? "").toLowerCase();
            if (s) counts.set(s, (counts.get(s) ?? 0) + 1);
        }
        return SEVERITY_ORDER.filter((s) => counts.has(s)).map((s) => ({
            key: s,
            label: t(`sev.${s}`),
            count: counts.get(s),
        }));
    }, [entries, t]);

    const categoryOptions = React.useMemo(() => {
        const counts = new Map<string, number>();
        for (const e of entries) {
            if (e.category) counts.set(e.category, (counts.get(e.category) ?? 0) + 1);
        }
        return [...counts.entries()]
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([key, count]) => ({ key, label: findingCategoryLabel(t, key), count }));
    }, [entries, t]);

    const filtered = React.useMemo(
        () =>
            searchKeywords(
                entries.filter(
                    (e) =>
                        !(source === "builtin" && !e.builtin) &&
                        !(source === "user" && e.builtin) &&
                        !(severity && (e.severity ?? "").toLowerCase() !== severity) &&
                        !(category && e.category !== category),
                ),
                query,
                (e) => [
                    e.id,
                    e.name,
                    e.description,
                    e.fingerprint ?? "",
                    e.category ?? "",
                    e.category ? findingCategoryLabel(t, e.category) : "",
                    e.severity ?? "",
                    e.image,
                    ...e.schemes,
                    ...(e.tags ?? []),
                ],
            ),
        [entries, query, source, severity, category, t],
    );

    const filterKey = `${query}|${source}|${severity}|${category}`;
    const paged = useLocalList(filtered, filterKey);
    const listState = {
        ...paged,
        loading: loading && entries.length === 0,
        error,
        reload: onReload,
    };

    const hasFilter = query.trim() !== "" || source !== "all" || severity !== "" || category !== "";
    const clearFilters = () => {
        setQuery("");
        setSource("all");
        setSeverity("");
        setCategory("");
    };

    return (
        <LedgerLayout
            data-expkit-view="rules"
            leading={<MobileNavButton />}
            title={t("expkit.title")}
            description={t("expkit.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("expkit.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={{ loading, reload: onReload }}
            actions={
                <HeaderAction icon={GitPullRequestDraft} href="/learning/expkit">
                    {t("expkit.intake.title")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={source}
                    onChange={setSource}
                    ariaLabel={t("expkit.source.label")}
                    options={[
                        { value: "all", label: t("common.all"), count: entries.length || undefined },
                        {
                            value: "builtin",
                            label: t("expkit.source.builtin"),
                            icon: Box,
                            count: builtinCount || undefined,
                        },
                        {
                            value: "user",
                            label: t("expkit.source.user"),
                            icon: User,
                            count: userCount || undefined,
                        },
                    ]}
                />
            }
            filters={
                entries.length > 0 ? (
                    <>
                        {severityOptions.length > 0 ? (
                            <FilterSelect
                                label={t("expkit.filter.severity")}
                                value={severity}
                                onChange={setSeverity}
                                options={severityOptions}
                            />
                        ) : null}
                        {categoryOptions.length > 0 ? (
                            <FilterSelect
                                label={t("expkit.filter.category")}
                                value={category}
                                onChange={setCategory}
                                options={categoryOptions}
                            />
                        ) : null}
                    </>
                ) : null
            }
        >
            {error && entries.length > 0 ? <InlineError message={error} onRetry={onReload} /> : null}

            {broken.length > 0 ? (
                <Alert variant="warning" className="shrink-0">
                    <AlertTriangle />
                    <AlertTitle>{t("expkit.broken.title", { count: broken.length })}</AlertTitle>
                    <AlertDescription>
                        <ul className="flex w-full flex-col gap-0.5 font-mono text-xs">
                            {broken.map((b) => (
                                <li key={b.id} className="truncate" title={`${b.id}: ${b.error}`}>
                                    <span className="font-medium text-foreground">{b.id}</span>: {b.error}
                                </li>
                            ))}
                        </ul>
                    </AlertDescription>
                </Alert>
            ) : null}

            <DataTable
                columns={[
                    { key: "id", header: t("expkit.col.id"), width: 230 },
                    { key: "name", header: t("expkit.col.name") },
                    { key: "severity", header: t("expkit.col.severity"), width: 92 },
                    { key: "source", header: t("expkit.col.source"), width: 108 },
                    { key: "fingerprint", header: t("expkit.col.fingerprint") },
                    { key: "image", header: t("expkit.col.image"), width: 112 },
                    { key: "actions", header: t("common.actions"), width: 124, align: "right" },
                ]}
                list={listState}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                query.trim(),
                                source !== "all" ? t(`expkit.source.${source}`) : "",
                                severity ? t(`sev.${severity}` as "sev.low") : "",
                                category ? findingCategoryLabel(t, category) : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={clearFilters}
                        />
                    ) : (
                        <ListEmpty kind="never" icon={FlaskConical} noun={t("expkit.noun")} hint={t("expkit.hint")} />
                    )
                }
            >
                {paged.items.map((e) => (
                    <DataRow key={e.id}>
                        <TitleCell
                            title={<span className="font-mono text-xs font-medium">{e.id}</span>}
                            hint={e.description || e.name}
                            href={`/expkit/${encodeURIComponent(e.id)}`}
                        />
                        <TextCell hint={e.description || e.name}>{e.name || e.description || EMPTY_TEXT}</TextCell>
                        <TableCell>
                            {e.severity ? (
                                <SeverityBadge size="sm" severity={e.severity} />
                            ) : (
                                <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>
                            )}
                        </TableCell>
                        <TableCell>
                            <SourceTag source={e.builtin ? "builtin" : "user"} />
                        </TableCell>
                        <TextCell className="font-mono text-xs text-muted-foreground" hint={e.fingerprint}>
                            {e.fingerprint || EMPTY_TEXT}
                        </TextCell>
                        <TableCell title={e.image}>
                            <StatusBadge
                                size="sm"
                                status={e.image_ready ? "done" : "pause"}
                                label={e.image_ready ? t("expkit.image.ready") : t("expkit.image.missing")}
                            />
                        </TableCell>
                        <ActionsCell
                            primary={
                                Boolean(e.fingerprint) && {
                                    label: t("expkit.detail.matchAssets"),
                                    href: `/assets?q=${encodeURIComponent(e.fingerprint ?? "")}`,
                                }
                            }
                            more={[
                                !e.builtin && {
                                    label: t("common.delete"),
                                    icon: Trash2,
                                    danger: true,
                                    onSelect: () => setPendingDelete({ id: e.id, name: e.name }),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>

            <ExpkitDeleteDialog rule={pendingDelete} onClose={() => setPendingDelete(null)} />
        </LedgerLayout>
    );
}
