import {
    ActionsCell,
    Button,
    ConfirmDialog,
    CountBadge,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    LedgerLayout,
    ListEmpty,
    SearchSelect,
    Segmented,
    TableCell,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { Globe, Moon, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter, useSearchParam } from "@/navigation";
import { OrganizationCell } from "@/ocellus/app/cells";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { bridgeOption, browserStatusVisual, StatusBadge } from "@/ocellus/components/status";
import {
    type BrowserContextOptions,
    type BrowserSession,
    closeBrowserSession,
    hibernateBrowserSession,
    openBrowserSession,
    useBridgeOptions,
    useBrowserHealth,
    useBrowserSessionsList,
} from "@/ocellus/lib/client";
import { useOpenInWorkspace } from "@/window";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

const SESSION_STATUSES = ["active", "hibernated", "closed"] as const;

const COOKIES_SHOWN = 3;

export const browserSessionHref = (id: number) => `/browser-sessions/${id}`;

/** 格式化为紧凑的 host+path，解析失败时原样返回。 */
export function shortURL(raw: string): string {
    try {
        const u = new URL(raw);
        return u.protocol === "about:" ? raw : `${u.host}${u.pathname === "/" ? "" : u.pathname}`;
    } catch {
        return raw;
    }
}

export function browserSessionLabel(s: Pick<BrowserSession, "id" | "name" | "origin" | "current_url">): string {
    return s.name?.trim() || shortURL(s.current_url || s.origin) || `#${s.id}`;
}

/** 活跃或休眠的会话均可接管（休眠会话接管时自动唤醒）。 */
export const browserSessionOperable = (s: Pick<BrowserSession, "status">) =>
    s.status === "active" || s.status === "hibernated";

export function BrowserSessionStatus({ session: s }: { session: BrowserSession }) {
    const t = useT();
    if (s.controller === "operator" && s.lease_holder) {
        return (
            <StatusBadge
                size="sm"
                status="run"
                label={t("browsers.status.takenOver", { holder: s.lease_holder })}
                title={t("browsers.status.takenOverHint", { holder: s.lease_holder })}
            />
        );
    }
    return <StatusBadge size="sm" status={browserStatusVisual(s.status)} label={t(`browsers.status.${s.status}`)} />;
}

export function BrowserSessionsPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const sections = useSectionTabs("browser-sessions", scopedID);
    const router = useRouter();
    const openTab = useOpenInWorkspace();
    const scoped = scopedID > 0;
    const [orgFilter, setOrgFilter] = useSearchParam("organization_id");
    const [status, setStatus] = React.useState("all");
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [openDialog, setOpenDialog] = React.useState(false);
    const [pendingClose, setPendingClose] = React.useState<BrowserSession | null>(null);

    const healthRes = useBrowserHealth();
    const list = useBrowserSessionsList({
        organizationID: scoped ? scopedID : Number(orgFilter) || undefined,
        status,
        query,
    });
    const orgByID = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);

    const handleReload = () => {
        healthRes.reload();
        list.reload();
    };
    const handleHibernate = async (sess: BrowserSession) => {
        const res = await hibernateBrowserSession(sess.id);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        toast.success(t("browsers.hibernatedNotice", { id: sess.id }));
    };

    const health = healthRes.data;
    const filtered = Boolean(orgFilter || status !== "all" || query);
    const canOpen = scoped || organizations.length > 0;
    // 组织内以工作空间标签打开接管，全局台账跳转独立接管页
    const takeover = (
        sess: Pick<BrowserSession, "id" | "name" | "origin" | "current_url">,
        own?: boolean,
    ): { href?: string; onSelect?: () => void } =>
        scoped && openTab
            ? {
                  onSelect: () =>
                      openTab({ kind: "browser-session", sessionID: sess.id, title: browserSessionLabel(sess) }, own),
              }
            : { href: browserSessionHref(sess.id) };

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("browsers.title")}
            description={t("browsers.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("browsers.searchPlaceholder")}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                />
            }
            refresh={{ loading: list.loading || healthRes.loading, reload: handleReload }}
            create={
                canOpen ? (
                    <HeaderAction icon={Plus} primary onClick={() => setOpenDialog(true)}>
                        {t("browsers.open")}
                    </HeaderAction>
                ) : null
            }
            tabs={
                <Segmented
                    value={status}
                    onChange={setStatus}
                    ariaLabel={t("browsers.filter.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        ...SESSION_STATUSES.map((s) => ({ value: s, label: t(`browsers.status.${s}`) })),
                    ]}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("browsers.filter.organization")}
                        value={orgFilter}
                        onChange={setOrgFilter}
                    />
                )
            }
            filters={
                health ? (
                    <StatusBadge
                        size="sm"
                        status={health.available ? "done" : "stop"}
                        title={health.error}
                        label={
                            health.available
                                ? t("browsers.health.capacity", {
                                      sessions: health.active_sessions,
                                      containers: health.containers,
                                      max: health.max_containers,
                                  })
                                : t("browsers.health.offline")
                        }
                    />
                ) : null
            }
        >
            {list.error ? <InlineError message={list.error} onRetry={handleReload} /> : null}

            <DataTable
                columns={[
                    { key: "session", header: t("browsers.col.session") },
                    ...(scoped ? [] : [{ key: "organization", header: t("browsers.col.organization"), width: 160 }]),
                    { key: "url", header: t("browsers.col.url"), width: 280 },
                    { key: "cookies", header: t("browsers.col.cookies"), width: 160 },
                    { key: "status", header: t("browsers.col.status"), width: 150 },
                    { key: "active", header: t("browsers.col.active"), width: 130 },
                    { key: "actions", header: t("common.actions"), width: 160, align: "right" },
                ]}
                list={list}
                empty={
                    filtered ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                query,
                                orgFilter ? orgByID.get(Number(orgFilter)) : "",
                                status !== "all"
                                    ? t(`browsers.status.${status as (typeof SESSION_STATUSES)[number]}`)
                                    : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setOrgFilter("");
                                setStatus("all");
                                setDraft("");
                                setQuery("");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Globe}
                            noun={t("browsers.noun")}
                            action={
                                canOpen ? (
                                    <Button size="sm" onClick={() => setOpenDialog(true)}>
                                        <Plus className="size-3.5" />
                                        {t("browsers.open")}
                                    </Button>
                                ) : undefined
                            }
                        />
                    )
                }
            >
                {list.items.map((sess) => {
                    const operable = browserSessionOperable(sess);
                    const sessionHolds = sess.controller !== "operator";
                    const title = sess.name ? `${sess.name} (#${sess.id})` : `#${sess.id}`;
                    const open = takeover(sess);
                    return (
                        <DataRow key={sess.id}>
                            <TitleCell
                                title={title}
                                href={operable && !open.onSelect ? open.href : undefined}
                                onOpen={operable ? open.onSelect : undefined}
                                hint={sess.origin}
                                facts={[
                                    sess.origin,
                                    sess.bridge_name
                                        ? `${t("bridges.select.label")}${t("common.labelSeparator")}${sess.bridge_name}`
                                        : null,
                                ]}
                            />
                            {scoped ? null : (
                                <OrganizationCell
                                    id={sess.organization_id}
                                    name={orgByID.get(sess.organization_id)}
                                    tab="browser-sessions"
                                />
                            )}
                            <TextCell className="font-mono" hint={sess.current_url || sess.origin}>
                                {sess.current_url || sess.origin}
                            </TextCell>
                            <TableCell className="max-w-0">
                                {sess.cookie_names.length > 0 ? (
                                    <span
                                        className="flex min-w-0 items-center gap-1"
                                        title={sess.cookie_names.join(", ")}
                                    >
                                        <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">
                                            {sess.cookie_names.slice(0, COOKIES_SHOWN).join(", ")}
                                        </span>
                                        {sess.cookie_names.length > COOKIES_SHOWN ? (
                                            <CountBadge size="sm">
                                                +{sess.cookie_names.length - COOKIES_SHOWN}
                                            </CountBadge>
                                        ) : null}
                                    </span>
                                ) : (
                                    <span className="text-xs text-muted-foreground">{t("browsers.cookies.none")}</span>
                                )}
                            </TableCell>
                            <TextCell>
                                <BrowserSessionStatus session={sess} />
                            </TextCell>
                            <TimeCell at={sess.last_active_at} />
                            <ActionsCell
                                primary={operable ? { label: t("browsers.action.takeover"), ...open } : null}
                                more={[
                                    ...(sess.status === "active" && sessionHolds
                                        ? [
                                              {
                                                  label: t("browsers.action.hibernate"),
                                                  icon: Moon,
                                                  onSelect: () => {
                                                      void handleHibernate(sess);
                                                  },
                                              },
                                          ]
                                        : []),
                                    ...(operable && sessionHolds
                                        ? [
                                              {
                                                  label: t("browsers.action.close"),
                                                  icon: Trash2,
                                                  danger: true,
                                                  onSelect: () => setPendingClose(sess),
                                              },
                                          ]
                                        : []),
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <OpenBrowserSessionDialog
                open={openDialog}
                onOpenChange={setOpenDialog}
                organizations={organizations}
                defaultOrgID={orgFilter ? Number(orgFilter) : (organizations[0]?.id ?? 0)}
                fixedOrgID={scoped ? scopedID : undefined}
                onOpened={(created) => {
                    const open = takeover(created, true);
                    if (open.onSelect) open.onSelect();
                    else if (open.href) router.push(open.href);
                }}
            />

            <ConfirmDialog
                open={pendingClose !== null}
                onOpenChange={(o) => !o && setPendingClose(null)}
                title={t("browsers.close.title")}
                confirmText={t("browsers.action.close")}
                onConfirm={async () => {
                    if (!pendingClose) return false;
                    const res = await closeBrowserSession(pendingClose.id);
                    if (!res.ok) return res.message;
                    toast.success(t("browsers.closedNotice", { id: pendingClose.id }));
                    return undefined;
                }}
            >
                {pendingClose ? t("browsers.close.desc", { id: pendingClose.id }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

/** 打开浏览器会话对话框（同名活跃会话直接复用）。 */
export function OpenBrowserSessionDialog({
    open,
    onOpenChange,
    organizations,
    defaultOrgID,
    fixedOrgID,
    onOpened,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizations: Organization[];
    defaultOrgID: number;
    fixedOrgID?: number;
    onOpened: (sess: BrowserSession) => void;
}) {
    const t = useT();
    const [orgID, setOrgID] = React.useState(String(fixedOrgID || defaultOrgID || ""));
    const [origin, setOrigin] = React.useState("");
    const [name, setName] = React.useState("");
    const [bridgeName, setBridgeName] = React.useState("__default__");
    const [userAgent, setUserAgent] = React.useState("");
    const [viewportW, setViewportW] = React.useState("");
    const [viewportH, setViewportH] = React.useState("");
    const [locale, setLocale] = React.useState("");
    const [timezone, setTimezone] = React.useState("");
    const originID = React.useId();
    const nameID = React.useId();
    const uaID = React.useId();
    const vpWID = React.useId();
    const vpHID = React.useId();
    const localeID = React.useId();
    const tzID = React.useId();

    const activeOrgID = fixedOrgID || Number(orgID) || 0;
    const bridgeOptions = useBridgeOptions(
        { organizationID: activeOrgID || undefined, includeGlobal: activeOrgID > 0, enabled: true },
        bridgeName === "__default__" ? "" : bridgeName,
        (b) => bridgeOption(t, b),
        "name",
        open,
    );

    React.useEffect(() => {
        if (open) {
            setOrgID(String(fixedOrgID || defaultOrgID || organizations[0]?.id || ""));
            setOrigin("");
            setName("");
            setBridgeName("__default__");
            setUserAgent("");
            setViewportW("");
            setViewportH("");
            setLocale("");
            setTimezone("");
        }
    }, [open, fixedOrgID, defaultOrgID, organizations]);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("browsers.open.title")}
            description={t("browsers.open.desc")}
            submitText={t("browsers.open")}
            canSubmit={Boolean((fixedOrgID || orgID) && origin.trim())}
            onSubmit={async () => {
                const w = Number(viewportW);
                const h = Number(viewportH);
                const ctxOpts: BrowserContextOptions = {};
                if (userAgent.trim()) ctxOpts.user_agent = userAgent.trim();
                if (viewportW.trim() && viewportH.trim() && Number.isFinite(w) && Number.isFinite(h)) {
                    ctxOpts.viewport = { width: Math.trunc(w), height: Math.trunc(h) };
                }
                if (locale.trim()) ctxOpts.locale = locale.trim();
                if (timezone.trim()) ctxOpts.timezone_id = timezone.trim();
                const res = await openBrowserSession({
                    organization_id: fixedOrgID ?? Number(orgID),
                    origin: origin.trim(),
                    name: name.trim() || undefined,
                    bridge: bridgeName === "__default__" ? undefined : bridgeName,
                    context_options: Object.keys(ctxOpts).length > 0 ? ctxOpts : undefined,
                });
                if (!res.ok) return res.message;
                if (res.data) {
                    toast.success(t("browsers.open.createdNotice", { id: res.data.id }));
                    onOpened(res.data);
                }
                return undefined;
            }}
        >
            {fixedOrgID ? null : (
                <Field label={t("browsers.open.organization")} required>
                    <WorkspaceSelect
                        label={t("browsers.open.organization")}
                        value={orgID}
                        onChange={(v) => {
                            setOrgID(v);
                            setBridgeName("__default__");
                        }}
                    />
                </Field>
            )}
            <Field label={t("browsers.open.origin")} htmlFor={originID} required>
                <Input
                    id={originID}
                    autoFocus
                    value={origin}
                    onChange={(e) => setOrigin(e.target.value)}
                    placeholder={t("browsers.open.originPlaceholder")}
                    className="font-mono"
                />
            </Field>
            <Field label={t("bridges.select.label")}>
                <SearchSelect
                    label={t("bridges.select.label")}
                    value={bridgeName}
                    onChange={setBridgeName}
                    leading={[{ key: "__default__", label: t("bridges.select.default") }]}
                    {...bridgeOptions}
                />
            </Field>
            <Field label={t("browsers.open.name")} htmlFor={nameID}>
                <Input
                    id={nameID}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={t("browsers.open.namePlaceholder")}
                    className="font-mono"
                />
            </Field>
            <Field label={t("browsers.open.userAgent")} htmlFor={uaID}>
                <Input
                    id={uaID}
                    value={userAgent}
                    onChange={(e) => setUserAgent(e.target.value)}
                    placeholder={t("browsers.open.userAgentPlaceholder")}
                    className="font-mono"
                />
            </Field>
            <div className="grid grid-cols-2 gap-3">
                <Field label={t("browsers.open.viewportWidth")} htmlFor={vpWID}>
                    <Input
                        id={vpWID}
                        type="number"
                        min={320}
                        max={3840}
                        value={viewportW}
                        onChange={(e) => setViewportW(e.target.value)}
                        placeholder="1280"
                        className="font-mono"
                    />
                </Field>
                <Field label={t("browsers.open.viewportHeight")} htmlFor={vpHID}>
                    <Input
                        id={vpHID}
                        type="number"
                        min={240}
                        max={2160}
                        value={viewportH}
                        onChange={(e) => setViewportH(e.target.value)}
                        placeholder="800"
                        className="font-mono"
                    />
                </Field>
            </div>
            <div className="grid grid-cols-2 gap-3">
                <Field label={t("browsers.open.locale")} htmlFor={localeID}>
                    <Input
                        id={localeID}
                        value={locale}
                        onChange={(e) => setLocale(e.target.value)}
                        placeholder="zh-CN"
                        className="font-mono"
                    />
                </Field>
                <Field label={t("browsers.open.timezone")} htmlFor={tzID}>
                    <Input
                        id={tzID}
                        value={timezone}
                        onChange={(e) => setTimezone(e.target.value)}
                        placeholder="Asia/Shanghai"
                        className="font-mono"
                    />
                </Field>
            </div>
        </FormDialog>
    );
}
