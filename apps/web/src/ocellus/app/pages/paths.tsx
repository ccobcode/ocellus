import {
    ActionsCell,
    Button,
    ConfirmDialog,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FilterSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    LedgerLayout,
    ListEmpty,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { ExternalLink, Plus, Route, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useSearchParams } from "@/navigation";
import { OrganizationCell } from "@/ocellus/app/cells";
import { withinOrganization } from "@/ocellus/app/places";
import { CopyValue, hostHref, hostPort, webURL } from "@/ocellus/components/asset-kit";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { HttpMethodBadge } from "@/ocellus/components/status";
import { createPath, deletePath, type PathRecord, usePathsList } from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"] as const;

/** 路径不记录协议, 443 按 https, 其余按 http 拼装完整 URL. */
const pathURL = (p: PathRecord) => webURL(p.port === 443 ? "https" : "http", p.host, p.port, p.path);

export function PathsPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const sections = useSectionTabs("paths", scopedID);
    const scoped = scopedID > 0;
    const copyURL = (url: string) =>
        navigator.clipboard.writeText(url).then(
            () => toast.success(t("common.copied")),
            () => undefined,
        );
    const params = useSearchParams();
    const urlOrg = params.get("organization_id") ?? "";
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [method, setMethod] = React.useState("");
    const [orgFilter, setOrgFilter] = React.useState(urlOrg);
    const [pendingDelete, setPendingDelete] = React.useState<PathRecord | null>(null);
    const [createOpen, setCreateOpen] = React.useState(false);

    React.useEffect(() => {
        setOrgFilter(urlOrg);
    }, [urlOrg]);

    const [formOrgID, setFormOrgID] = React.useState("0");
    const [formMethod, setFormMethod] = React.useState("GET");
    const [formURL, setFormURL] = React.useState("");
    const [formDesc, setFormDesc] = React.useState("");

    const list = usePathsList(scoped ? scopedID : Number(orgFilter) || 0, method, query);
    const orgNames = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const hasFilter = query.trim() !== "" || method !== "" || (!scoped && orgFilter !== "");

    const openCreate = () => {
        setFormOrgID(scoped ? String(scopedID) : orgFilter || "0");
        setFormMethod("GET");
        setFormURL("");
        setFormDesc("");
        setCreateOpen(true);
    };

    const urlID = React.useId();
    const descID = React.useId();

    const emptyView = hasFilter ? (
        <ListEmpty
            kind="filtered"
            query={[query.trim(), method, scoped ? "" : (orgNames.get(Number(orgFilter)) ?? orgFilter)]
                .filter(Boolean)
                .join(" / ")}
            onClear={() => {
                setDraft("");
                setQuery("");
                setMethod("");
                setOrgFilter("");
            }}
        />
    ) : (
        <ListEmpty
            kind="never"
            icon={Route}
            noun={t("paths.noun")}
            action={
                <Button size="sm" onClick={openCreate}>
                    <Plus className="size-3.5" />
                    {t("paths.create")}
                </Button>
            }
        />
    );

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("paths.title")}
            description={t("paths.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("paths.searchPlaceholder")}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                />
            }
            refresh={list}
            create={
                <HeaderAction icon={Plus} primary onClick={openCreate}>
                    {t("paths.create")}
                </HeaderAction>
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter label={t("paths.filter.organization")} value={orgFilter} onChange={setOrgFilter} />
                )
            }
            filters={
                <FilterSelect
                    label={t("paths.filter.method")}
                    value={method}
                    onChange={setMethod}
                    options={METHODS.map((m) => ({ key: m, label: m }))}
                />
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={[
                    { key: "path", header: t("paths.col.path") },
                    { key: "method", header: t("paths.col.method"), width: 110 },
                    { key: "host", header: t("paths.col.host"), width: 220 },
                    { key: "description", header: t("paths.col.description") },
                    ...(scoped ? [] : [{ key: "org", header: t("paths.col.organization"), width: 170 }]),
                    { key: "updated", header: t("paths.col.updated"), width: 130, sort: "updated_at" },
                    { key: "actions", header: t("common.actions"), width: 156, align: "right" },
                ]}
                list={list}
                empty={emptyView}
            >
                {list.items.map((p) => (
                    <DataRow key={p.id}>
                        <TitleCell title={<span className="font-mono">{p.path}</span>} hint={p.path} />
                        <TableCell>
                            <HttpMethodBadge method={p.method} />
                        </TableCell>
                        <TableCell className="max-w-0">
                            <CopyValue
                                value={p.port > 0 ? hostPort(p.host, p.port) : p.host}
                                href={withinOrganization(scopedID, hostHref(p.host))}
                                className="font-mono text-xs"
                            />
                        </TableCell>
                        <TextCell hint={p.description || p.remark}>{p.description || p.remark || "-"}</TextCell>
                        {scoped ? null : (
                            <OrganizationCell
                                id={p.organization_id}
                                name={orgNames.get(p.organization_id ?? 0)}
                                tab="paths"
                            />
                        )}
                        <TimeCell at={p.updated_at} />
                        <ActionsCell
                            primary={{ label: t("paths.copyURL"), onSelect: () => void copyURL(pathURL(p)) }}
                            more={[
                                (!p.method || p.method.toUpperCase() === "GET") && {
                                    label: t("common.visit"),
                                    icon: ExternalLink,
                                    href: pathURL(p),
                                },
                                {
                                    label: t("common.delete"),
                                    icon: Trash2,
                                    danger: true,
                                    onSelect: () => setPendingDelete(p),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("paths.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deletePath(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("paths.delete.desc", { path: pathURL(pendingDelete) }) : null}
            </ConfirmDialog>

            <FormDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                title={t("paths.form.title")}
                description={t("paths.form.desc")}
                submitText={t("common.confirm")}
                canSubmit={Boolean(formURL.trim())}
                onSubmit={async () => {
                    const orgID = Number(formOrgID);
                    const res = await createPath({
                        organization_id: orgID > 0 ? orgID : null,
                        url: formURL.trim(),
                        method: formMethod,
                        description: formDesc.trim(),
                    });
                    return res.ok ? undefined : res.message;
                }}
            >
                {scoped ? null : (
                    <Field label={t("paths.filter.organization")}>
                        <WorkspaceSelect
                            label={t("paths.filter.organization")}
                            value={formOrgID}
                            onChange={setFormOrgID}
                            leading={[{ key: "0", label: t("assets.form.noOrganization") }]}
                        />
                    </Field>
                )}
                <Field label={t("paths.form.method")}>
                    <Select value={formMethod} onValueChange={setFormMethod}>
                        <SelectTrigger aria-label={t("paths.form.method")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {METHODS.map((m) => (
                                <SelectItem key={m} value={m}>
                                    {m}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
                <Field label={t("paths.form.url")} htmlFor={urlID} required>
                    <Input
                        id={urlID}
                        autoFocus
                        placeholder="https://api.example.com/v1/users"
                        value={formURL}
                        onChange={(e) => setFormURL(e.target.value)}
                    />
                </Field>
                <Field label={t("paths.form.descField")} htmlFor={descID}>
                    <Textarea id={descID} rows={2} value={formDesc} onChange={(e) => setFormDesc(e.target.value)} />
                </Field>
            </FormDialog>
        </LedgerLayout>
    );
}
