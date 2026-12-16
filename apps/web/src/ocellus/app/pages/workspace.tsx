import { BackButton, Button, chromeSurface, ListEmpty, PageLoading } from "@ocellus/design";
import SettingsLayout from "@/app/settings/settings-layout";
import SettingsShell from "@/app/settings/settings-shell";
import { auth } from "@/window/lib/auth";
import { Link, usePathname, useRouter, useSearchParams } from "@/navigation";
import { RightRegion } from "@/window/right-aside";
import { settingsPages } from "@/app/settings/pages";
import { navText, settingsSections } from "@/window/sidebar/sidebar-items";
import type { Organization, User } from "@/lib/types";
import { WindowTitlebar } from "@/window/window-titlebar";
import { WorkspaceScreen } from "@/agent/harness/workspace/workspace-screen";
import { type WorkspaceCustomView, WorkspaceView } from "@/agent/harness/workspace/workspace-view";
import { useSessionsFrame } from "@/agent/harness/sessions-frame";
import { SessionsSidebar } from "@/agent/harness/sessions-sidebar";
import { reportReplyLanguage, useSession, useSessionsUpTo } from "@/agent/lib/client";
import { BASE_ROLE } from "@/agent/lib/meta";
import { usePlatformWorkspace } from "@/window/lib/user";
import { draftHref, HOME_HREF, sessionHref, sessionsFrameOf } from "@/lib/console";
import type { WorkspaceNavGroup, WorkspaceNavItem } from "@/agent/harness/workspace-sidebar";
import { WorkspaceSite, WorkspaceTerminals } from "@/editor";
import * as React from "react";
import { MessageSquare } from "lucide-react";
import { useT } from "@/i18n";
import { OpenGraphTab } from "@/ocellus/app/asset-graph";
import { OpenAsTab, organizationPageTitle } from "@/ocellus/app/organization-pages";
import { organizationMergedItem, organizationSectionIcon, organizationSectionLabel } from "@/ocellus/app/section-tabs";
import "@/ocellus/app/workspace-browser-sessions";
import { OrganizationOverviewPane, OrganizationSectionPane } from "@/ocellus/app/pages/organizations";
import {
    ORGANIZATION_ASSET_SECTIONS,
    ORGANIZATION_INFRASTRUCTURE_SECTIONS,
    ORGANIZATION_JOB_SECTIONS,
    ORGANIZATION_TOP_SECTIONS,
    type OrganizationSection,
    organizationHref,
    organizationRouteOf,
} from "@/ocellus/app/places";
import { backPillLabel } from "@/ocellus/components/page-header";
import { MobileNavProvider } from "@/ocellus/window";
import { FrameMotion, SidebarCloseButton, SidebarDrawer, SidebarHeader, SidebarPanel } from "@/window";

const SETTINGS_SLUGS = settingsSections.flatMap((g) => g.items).map((item) => item.url.slice("/settings/".length));
const VALID_SETTINGS_SLUGS = new Set(SETTINGS_SLUGS);

export const DEFAULT_SETTINGS_SLUG = SETTINGS_SLUGS[0];

export function normalizeSettingsSection(raw?: string | null): string {
    if (raw && VALID_SETTINGS_SLUGS.has(raw) && raw in settingsPages) {
        return raw;
    }
    return DEFAULT_SETTINGS_SLUG;
}

export function useRuntimeSessionUser(): User | null {
    const [user, setUser] = React.useState<User | null>(null);
    React.useEffect(() => {
        let alive = true;
        auth.session().then((s) => {
            if (!alive) return;
            if (s.state === "authenticated") {
                setUser(s.user);
                reportReplyLanguage();
            }
        });
        return () => {
            alive = false;
        };
    }, []);
    return user;
}

function WorkspaceHeading({ label, onBack }: { label: string; onBack: () => void }) {
    return <BackButton data-workspace-back="" label={label} onClick={onBack} className={chromeSurface} />;
}

interface VisitedWorkspace {
    organizationID: number;
    pathname: string;
    query: string;
}

/** 组织工作空间全屏宿主 (/organizations/<id>...): 承载组织左栏, 顶栏, 会话子页与各分区, 并通过 React.Activity 与 WorkspaceTerminals 保活已访问组织. */
export function OrganizationWorkspaceHost({
    activeOrganizationID,
    organizations,
    loadingOrganizations,
    onReload,
}: {
    activeOrganizationID: number | null;
    organizations: Organization[];
    loadingOrganizations: boolean;
    onReload: () => void;
}) {
    const t = useT();
    const router = useRouter();
    const pathname = usePathname();
    const query = useSearchParams().toString();
    const [visited, setVisited] = React.useState<VisitedWorkspace[]>([]);

    const activeOrganization =
        activeOrganizationID !== null ? organizations.find((o) => o.id === activeOrganizationID) : undefined;

    const currentSite = React.useMemo(
        () =>
            activeOrganizationID !== null && activeOrganization
                ? { organizationID: activeOrganizationID, pathname, query }
                : null,
        [activeOrganizationID, activeOrganization, pathname, query],
    );

    const mergeVisited = React.useCallback(
        (before: VisitedWorkspace[]) => {
            const knownIDs =
                !loadingOrganizations && organizations.length > 0 ? new Set(organizations.map((o) => o.id)) : null;
            const filtered = knownIDs ? before.filter((item) => knownIDs.has(item.organizationID)) : before;
            const next = filtered.map((item) =>
                currentSite && item.organizationID === currentSite.organizationID ? currentSite : item,
            );
            if (currentSite && !next.some((item) => item.organizationID === currentSite.organizationID)) {
                next.push(currentSite);
            }
            return next;
        },
        [currentSite, loadingOrganizations, organizations],
    );

    const shown = mergeVisited(visited);

    // 记录各组织最近停留的一级页面, 供 OpenAsTab 打开子页标签后回退视图
    const viewPaths = React.useRef(new Map<number, string>());
    React.useEffect(() => {
        for (const site of shown) {
            const kind = organizationRouteOf(site.pathname)?.kind;
            if (kind === "detail" || kind === "graph") continue;
            viewPaths.current.set(site.organizationID, site.query ? `${site.pathname}?${site.query}` : site.pathname);
        }
    }, [shown]);

    React.useEffect(() => {
        setVisited((before) => {
            const next = mergeVisited(before);
            return next.length === before.length && next.every((item, i) => item === before[i]) ? before : next;
        });
    }, [mergeVisited]);

    const activeInSessions = sessionsFrameOf(pathname) !== null;
    const parentHref =
        activeInSessions && activeOrganizationID !== null ? organizationHref(activeOrganizationID) : "/organizations";
    const handleBackToParent = React.useCallback(() => router.up(parentHref), [router, parentHref]);
    const backLabel = backPillLabel(
        t,
        parentHref,
        activeInSessions ? activeOrganization?.name || t("pane.overview") : t("nav.organizations"),
    );

    const isActive = activeOrganizationID !== null;
    if (!isActive && shown.length === 0) {
        return null;
    }

    const missingOrganization = isActive && !activeOrganization && !loadingOrganizations;
    const waitingOrganization =
        isActive &&
        !activeOrganization &&
        loadingOrganizations &&
        !shown.some((s) => s.organizationID === activeOrganizationID);

    const sectionItems = (organizationID: number, keys: readonly OrganizationSection[]): WorkspaceNavItem[] => {
        const items: WorkspaceNavItem[] = [];
        for (const key of keys) {
            const merged = organizationMergedItem(key);
            if (merged) {
                if (key === merged.keys[0])
                    items.push({
                        key: merged.id,
                        keys: merged.keys,
                        label: navText(merged.item, t),
                        icon: merged.item.icon,
                        href: organizationHref(organizationID, key),
                    });
                continue;
            }
            items.push({
                key,
                label: organizationSectionLabel(t, key),
                icon: organizationSectionIcon(key),
                href: organizationHref(organizationID, key),
            });
        }
        return items;
    };
    const topItems = (organizationID: number): WorkspaceNavItem[] => [
        ...sectionItems(organizationID, ORGANIZATION_TOP_SECTIONS),
        {
            key: "sessions",
            label: t("nav.sessions"),
            icon: MessageSquare,
            href: sessionHref(0, organizationID),
            drill: true,
        },
    ];
    const buildGroups = (organizationID: number): WorkspaceNavGroup[] => [
        {
            key: "assets",
            label: t("nav.group.assets"),
            items: sectionItems(organizationID, ORGANIZATION_ASSET_SECTIONS),
        },
        { key: "jobs", label: t("nav.group.jobs"), items: sectionItems(organizationID, ORGANIZATION_JOB_SECTIONS) },
        { key: "infrastructure", items: sectionItems(organizationID, ORGANIZATION_INFRASTRUCTURE_SECTIONS) },
    ];

    const buildCustomView = (
        site: VisitedWorkspace,
        org: Organization | undefined,
        onChanged: () => void,
    ): WorkspaceCustomView | null => {
        const route = organizationRouteOf(site.pathname);
        if (!route) return null;
        if (route.kind === "section") {
            // 业务分区自行渲染页头, 关闭工作空间默认顶栏
            return {
                navKey: route.tab,
                title: organizationSectionLabel(t, route.tab),
                icon: organizationSectionIcon(route.tab),
                ownHeader: true,
                content: (
                    <OrganizationSectionPane
                        organizationID={site.organizationID}
                        organization={org}
                        tab={route.tab}
                        organizations={organizations}
                        onChanged={onChanged}
                        onReload={onReload}
                    />
                ),
            };
        }
        if (route.kind === "graph") {
            return {
                title: t("graph.title"),
                content: (
                    <OpenGraphTab
                        organizationID={site.organizationID}
                        node={route.node}
                        viewPath={viewPaths.current.get(site.organizationID) ?? organizationHref(site.organizationID)}
                    />
                ),
            };
        }
        if (route.kind === "detail") {
            const path = site.pathname;
            return {
                navKey: route.section,
                title: organizationPageTitle(t, path),
                icon: organizationSectionIcon(route.section),
                content: (
                    <OpenAsTab
                        path={path}
                        viewPath={
                            viewPaths.current.get(site.organizationID) ??
                            organizationHref(site.organizationID, route.section)
                        }
                    />
                ),
            };
        }
        return null;
    };

    return (
        <WorkspaceTerminals>
            <React.Activity mode={isActive ? "visible" : "hidden"}>
                <FrameMotion name="workspace">
                    <div
                        data-workspace-shell=""
                        className="group/console app-bg relative flex h-dvh w-full flex-col overflow-clip [--rail-width:0px] [--sidebar-width:240px] [--right-width:320px]"
                    >
                        {activeOrganizationID !== null ? (
                            <WindowTitlebar
                                leading={<WorkspaceHeading label={backLabel} onBack={handleBackToParent} />}
                            />
                        ) : null}

                        <div className="flex min-h-0 flex-1">
                            <RightRegion notices={null}>
                                {missingOrganization && activeOrganizationID !== null ? (
                                    <div className="flex min-h-0 flex-1 flex-col items-center justify-center bg-background p-6">
                                        <ListEmpty
                                            kind="missing"
                                            noun={t("organization.missing.noun")}
                                            id={`#${activeOrganizationID}`}
                                            action={
                                                <Button size="sm" asChild>
                                                    <Link href="/organizations">{t("organization.backToList")}</Link>
                                                </Button>
                                            }
                                        />
                                    </div>
                                ) : waitingOrganization ? (
                                    <div className="flex min-h-0 flex-1 flex-col bg-background p-6">
                                        <PageLoading />
                                    </div>
                                ) : null}

                                {shown.map((site) => {
                                    const org = organizations.find((o) => o.id === site.organizationID);
                                    const visible =
                                        isActive &&
                                        site.organizationID === activeOrganizationID &&
                                        !missingOrganization;
                                    return (
                                        <React.Activity key={site.organizationID} mode={visible ? "visible" : "hidden"}>
                                            <WorkspaceSite.Provider value={`workspace:${site.organizationID}`}>
                                                <WorkspaceScreen
                                                    workspaceID={site.organizationID}
                                                    pathname={site.pathname}
                                                    query={site.query}
                                                    topItems={topItems(site.organizationID)}
                                                    hostGroups={buildGroups(site.organizationID)}
                                                    customView={({ detail, onChanged }) =>
                                                        buildCustomView(site, detail ?? org, () => {
                                                            onChanged();
                                                            onReload();
                                                        })
                                                    }
                                                    overviewRender={({ detail, sessions, teamSessions, onChanged }) => (
                                                        <OrganizationOverviewPane
                                                            detail={detail}
                                                            sessions={sessions}
                                                            teamSessions={teamSessions}
                                                            onChanged={() => {
                                                                onChanged();
                                                                onReload();
                                                            }}
                                                        />
                                                    )}
                                                    wrapContent={(viewNode, openMobileNav) => (
                                                        <MobileNavProvider onOpen={openMobileNav}>
                                                            {viewNode}
                                                        </MobileNavProvider>
                                                    )}
                                                    mobileHeader={(close) => (
                                                        <SidebarHeader action={<SidebarCloseButton onClick={close} />}>
                                                            <WorkspaceHeading
                                                                label={backLabel}
                                                                onBack={() => {
                                                                    close();
                                                                    handleBackToParent();
                                                                }}
                                                            />
                                                        </SidebarHeader>
                                                    )}
                                                />
                                            </WorkspaceSite.Provider>
                                        </React.Activity>
                                    );
                                })}
                            </RightRegion>
                        </div>
                    </div>
                </FrameMotion>
            </React.Activity>
        </WorkspaceTerminals>
    );
}

const SESSIONS_BATCH = 50;

/** 平台独立会话宿主 (/sessions 与 /sessions/<id>): 管理非组织归属的顶层会话与草稿; 组织会话自动跳转至所属组织会话子页. */
export function SessionsHost({ sessionID, organizations }: { sessionID: number; organizations: Organization[] }) {
    const t = useT();
    const router = useRouter();
    const draftAsked = useSearchParams().get("draft") !== null;
    const platform = usePlatformWorkspace();
    const [mobileNavOpen, setMobileNavOpen] = React.useState(false);
    const [count, setCount] = React.useState(SESSIONS_BATCH);
    const list = useSessionsUpTo({ top_level: true, archived: false, unlisted: true }, count);
    const items = list.data?.items ?? null;
    const loaded = items?.length ?? 0;
    const more = React.useCallback(() => setCount((c) => Math.max(c, loaded + SESSIONS_BATCH)), [loaded]);
    const openSession = React.useCallback(
        (id: number) => router.replace(sessionHref(id), { relation: null }),
        [router],
    );
    const listedIDs = React.useMemo(() => items?.map((s) => s.id) ?? null, [items]);
    const { drafting } = useSessionsFrame({ requested: sessionID, draftAsked, sessions: listedIDs, openSession });
    const res = useSession(sessionID);
    const session = res.data?.id === sessionID ? res.data : null;
    const activeRootSessionID = session?.root_session_id ?? sessionID;
    // 组织归属的会话跳转至对应组织的会话子页
    const ownerOrg = session && organizations.some((o) => o.id === session.workspace_id) ? session.workspace_id : 0;
    React.useEffect(() => {
        if (ownerOrg) router.replace(sessionHref(sessionID, ownerOrg), { relation: null });
    }, [ownerOrg, sessionID, router]);
    const backLabel = backPillLabel(t, HOME_HREF, t("nav.overview"));
    const back = () => router.up(HOME_HREF);

    const sidebar = (onNavigate?: () => void) => (
        <SessionsSidebar
            items={items}
            total={list.data?.total ?? 0}
            showWorkspace
            activeRootSessionID={activeRootSessionID}
            drafting={drafting}
            onSelect={(picked) => router.replace(sessionHref(picked.id))}
            onNewSession={() => router.replace(draftHref(BASE_ROLE))}
            onMore={more}
            onChanged={list.reload}
            onNavigate={onNavigate}
        />
    );
    return (
        <WorkspaceTerminals>
            <FrameMotion name="sessions">
                <div
                    data-sessions-shell=""
                    className="group/console app-bg relative flex h-dvh w-full flex-col overflow-clip [--rail-width:0px] [--sidebar-width:240px] [--right-width:320px]"
                >
                    <WindowTitlebar leading={<WorkspaceHeading label={backLabel} onBack={back} />} />
                    <div className="flex min-h-0 flex-1">
                        <RightRegion notices={null}>
                            <SidebarPanel>{sidebar()}</SidebarPanel>
                            <SidebarDrawer
                                open={mobileNavOpen}
                                onClose={() => setMobileNavOpen(false)}
                                header={
                                    <SidebarHeader
                                        action={<SidebarCloseButton onClick={() => setMobileNavOpen(false)} />}
                                    >
                                        <WorkspaceHeading label={backLabel} onBack={back} />
                                    </SidebarHeader>
                                }
                            >
                                {sidebar(() => setMobileNavOpen(false))}
                            </SidebarDrawer>
                            <WorkspaceSite.Provider value="sessions">
                                <WorkspaceView
                                    workspaceID={drafting ? platform : (session?.workspace_id ?? 0)}
                                    sessionID={sessionID}
                                    sessionRes={res}
                                    pane="chat"
                                    draftRole={drafting ? BASE_ROLE : null}
                                    onDraftCreated={(created) => {
                                        list.reload();
                                        openSession(created.id);
                                    }}
                                    loading={drafting ? !platform : !sessionID}
                                    location={drafting ? draftHref(BASE_ROLE) : sessionHref(sessionID)}
                                    sessionHref={sessionHref}
                                    onOpenSession={(id) => router.push(sessionHref(id), { relation: "drill-in" })}
                                    onMenu={() => setMobileNavOpen(true)}
                                />
                            </WorkspaceSite.Provider>
                        </RightRegion>
                    </div>
                </div>
            </FrameMotion>
        </WorkspaceTerminals>
    );
}

export function RuntimeSettingsLayer({ section }: { section: string }) {
    const slug = normalizeSettingsSection(section);
    const Page = settingsPages[slug];

    return (
        <FrameMotion name="settings">
            <div
                data-settings-shell=""
                className="group/console app-bg relative flex h-dvh w-full overflow-clip [--rail-width:0px] [--sidebar-width:240px]"
            >
                <SettingsShell>
                    <SettingsLayout>
                        <React.Suspense fallback={<PageLoading />}>
                            <Page />
                        </React.Suspense>
                    </SettingsLayout>
                </SettingsShell>
            </div>
        </FrameMotion>
    );
}
