import { CircleCheck } from "lucide-react";
import { useSearchParams } from "@/navigation";
import * as React from "react";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { FilterSearchSelect } from "@ocellus/design";
import { ListLine, ListLineRow } from "@ocellus/design";
import { FailedRequestDialog, failureCause } from "@/agent/harness/failed-request-dialog";
import { useT } from "@/i18n";
import { LedgerLayout, ledgerScroll } from "@ocellus/design";
import { DividedRowsSkeleton } from "@ocellus/design";
import { RelTime } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { USAGE_RANGES, type UsageRange } from "@/agent/token-usage-chart";
import { TablePagination } from "@ocellus/design";
import { useFailedRequestList, useRoleOptions } from "@/agent/lib/client";
import { roleLabel } from "@/agent/lib/meta";
import { cn } from "@ocellus/design";
import { WorkspaceFilter } from "@/window/workspace-filter";

const ALL = "0";

/** 展示重试耗尽或不可重试的失败模型请求 (保留 30 天). */
export default function FailedRequestsPage() {
    const t = useT();
    const search = useSearchParams();
    const [range, setRange] = React.useState<UsageRange>("7d");
    const [workspace, setWorkspace] = React.useState(search.get("workspace_id") || ALL);
    const [role, setRole] = React.useState(search.get("role") || ALL);
    const [open, setOpen] = React.useState<number | null>(null);

    const spec = USAGE_RANGES.find((r) => r.value === range) ?? USAGE_RANGES[0];
    const failed = useFailedRequestList({
        days: spec.days,
        workspace_id: workspace !== ALL ? workspace : undefined,
        role: role !== ALL ? role : undefined,
    });
    const roleOptions = useRoleOptions((r) => ({ key: r.name, label: roleLabel(r.name) }));
    const rows = failed.items;

    return (
        <LedgerLayout
            className="w-full max-w-5xl"
            title={t("settings.failedRequests.title")}
            refresh={failed}
            tabs={
                <Segmented
                    value={range}
                    options={USAGE_RANGES.map((r) => ({ value: r.value, label: t(r.label) }))}
                    onChange={setRange}
                    ariaLabel={t("settings.failedRequests.range")}
                />
            }
            organizationFilter={
                <WorkspaceFilter
                    label={t("settings.failedRequests.workspace")}
                    value={workspace === ALL ? "" : workspace}
                    onChange={(v) => setWorkspace(v || ALL)}
                />
            }
            filters={
                <FilterSearchSelect
                    label={t("settings.roles")}
                    value={role === ALL ? "" : role}
                    onChange={(v) => setRole(v || ALL)}
                    valueLabel={role === ALL ? undefined : roleLabel(role)}
                    {...roleOptions}
                />
            }
        >
            <div className={cn(ledgerScroll, "pb-5")}>
                {failed.error && rows.length === 0 ? (
                    <ListEmpty kind="error" message={failed.error} onRetry={failed.reload} />
                ) : failed.loading && rows.length === 0 ? (
                    <DividedRowsSkeleton />
                ) : rows.length === 0 ? (
                    <EmptyState icon={CircleCheck} title={t("settings.failedRequests.none")} />
                ) : (
                    <div>
                        <ListLine topBorder className={cn(failed.loading && "opacity-60 transition-opacity")}>
                            {rows.map((f) => (
                                <ListLineRow
                                    key={f.id}
                                    onClick={() => setOpen(f.id)}
                                    body={
                                        <>
                                            <span className="w-36 shrink-0 truncate text-xs text-danger max-sm:w-28">
                                                {failureCause(t, f.cause)?.label ?? f.cause}
                                            </span>
                                            <span
                                                className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground"
                                                title={f.error}
                                            >
                                                {f.error}
                                            </span>
                                            <span
                                                className="w-40 shrink-0 truncate font-mono text-xs max-md:hidden"
                                                title={f.model}
                                            >
                                                {f.model}
                                            </span>
                                            <span className="w-8 shrink-0 text-right text-xs text-subtle-foreground tabular-nums">
                                                {f.http_status || EMPTY_TEXT}
                                            </span>
                                            <span className="w-14 shrink-0 text-right text-xs text-subtle-foreground tabular-nums max-sm:hidden">
                                                #{f.session_id}
                                            </span>
                                            <RelTime
                                                value={f.created_at}
                                                className="w-16 shrink-0 text-right text-subtle-foreground"
                                            />
                                        </>
                                    }
                                />
                            ))}
                        </ListLine>
                        <TablePagination
                            page={failed.page}
                            pageSize={failed.pageSize}
                            total={failed.total}
                            onPageChange={failed.setPage}
                            onPageSizeChange={failed.setPageSize}
                            className="border-t-0 bg-transparent px-0"
                        />
                    </div>
                )}
            </div>
            <FailedRequestDialog id={open} onClose={() => setOpen(null)} />
        </LedgerLayout>
    );
}
