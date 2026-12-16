import { CommandPalette } from "@/window/command-palette";
import { GlobalShortcuts } from "@/app/global-shortcuts";
import { UserContext } from "@/window/lib/user";
import { navText } from "@/window/sidebar/sidebar-items";
import { useWorkspaces } from "@/window/lib/workspace-list";
import { Notifier } from "@/agent/notifier";
import { onUnauthorized, sessionsFrameOf, workspaceIDOf } from "@/lib/console";
import { TitlebarProvider } from "@/window/titlebar-status";
import { usePathname, useRouter, useSearchParams } from "@/navigation";
import { WindowStateProvider as RuntimeWindowStateProvider } from "@/window/window-state";
import * as React from "react";
import { CONSOLE_NAV, ConsoleLayout } from "@/ocellus/app/console-layout";
import { UsageView } from "@/agent/usage/usage-view";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { useT } from "@/i18n";
import { LoginPage } from "@/ocellus/app/login-page";
import { AssetDetailPage } from "@/ocellus/app/pages/asset-detail";
import { AssetsPage } from "@/ocellus/app/pages/assets";
import { BrowserSessionDetailPage } from "@/ocellus/app/pages/browser-session-detail";
import { BrowserSessionsPage } from "@/ocellus/app/pages/browser-sessions";
import { ResourceDetailPage } from "@/ocellus/app/pages/resource-detail";
import { ResourcesPage } from "@/ocellus/app/pages/resources";
import { DockerPage } from "@/ocellus/app/pages/docker";
import { FindingDetailPage } from "@/ocellus/app/pages/finding-detail";
import { FindingsPage } from "@/ocellus/app/pages/findings";
import { FingerprintDetailPage } from "@/ocellus/app/pages/fingerprint-detail";
import { FingerprintIntakesPage } from "@/ocellus/app/pages/fingerprint-intakes";
import { FingerprintsPage } from "@/ocellus/app/pages/fingerprints";
import { HostDetailPage, HostsPage } from "@/ocellus/app/pages/hosts";
import { NetworksPage } from "@/ocellus/app/pages/networks";
import { BridgesPage } from "@/ocellus/app/pages/bridges";
import { NodesPage } from "@/ocellus/app/pages/nodes";
import { ExpkitPage } from "@/ocellus/app/pages/expkit";
import { ExpkitDetailPage } from "@/ocellus/app/pages/expkit-detail";
import { ExpkitIntakesPage } from "@/ocellus/app/pages/expkit-intakes";
import { OrganizationsPage } from "@/ocellus/app/pages/organizations";
import { WorkspaceFormDialog } from "@/agent/workspace/workspace-form";
import { OverviewPage } from "@/ocellus/app/pages/overview";
import { PathsPage } from "@/ocellus/app/pages/paths";
import { ProbeDetailPage } from "@/ocellus/app/pages/probe-detail";
import { ProbeRulesPage } from "@/ocellus/app/pages/probe-rules";
import { ProbesPage } from "@/ocellus/app/pages/probes";
import { SurveyDetailPage } from "@/ocellus/app/pages/survey-detail";
import { ExclusionsPage } from "@/ocellus/app/pages/exclusions";
import { SurveysPage } from "@/ocellus/app/pages/surveys";
import {
    DEFAULT_SETTINGS_SLUG,
    normalizeSettingsSection,
    OrganizationWorkspaceHost,
    RuntimeSettingsLayer,
    SessionsHost,
    useRuntimeSessionUser,
} from "@/ocellus/app/pages/workspace";
import { type AuthUser, fetchAuthMe, signOut, useOverview } from "@/ocellus/lib/client";
import { detailKeyOf, detailOf, graphOf } from "@/ocellus/app/places";
import { AssetGraphPage } from "@/ocellus/app/asset-graph";

type AuthState = { status: "loading" } | { status: "unauthenticated" } | { status: "authenticated"; user: AuthUser };

function safeNextPath(raw: string | null): string {
    if (!raw?.startsWith("/") || raw.startsWith("//") || raw === "/login") {
        return "/overview";
    }
    return raw;
}

export function App() {
    const pathname = usePathname();
    const searchParams = useSearchParams();
    const router = useRouter();
    const [authState, setAuthState] = React.useState<AuthState>({ status: "loading" });

    const handleUnauthorized = React.useCallback(() => {
        setAuthState({ status: "unauthenticated" });
    }, []);

    React.useEffect(() => {
        onUnauthorized(handleUnauthorized);
    }, [handleUnauthorized]);

    React.useEffect(() => {
        let alive = true;
        fetchAuthMe()
            .then((user) => {
                if (alive) setAuthState(user ? { status: "authenticated", user } : { status: "unauthenticated" });
            })
            .catch(() => {
                if (alive) setAuthState({ status: "unauthenticated" });
            });
        return () => {
            alive = false;
        };
    }, []);

    React.useEffect(() => {
        if (authState.status !== "authenticated") return;
        if (pathname === "/" || pathname === "/login") {
            router.replace(safeNextPath(searchParams.get("next")));
        }
    }, [authState.status, pathname, router, searchParams]);

    const handleLogout = React.useCallback(() => {
        void signOut().then(() => {
            setAuthState({ status: "unauthenticated" });
            router.replace("/login");
        });
    }, [router]);

    if (authState.status === "loading") {
        return <div className="app-bg flex h-dvh w-full items-center justify-center" />;
    }

    if (authState.status === "unauthenticated") {
        return (
            <LoginPage
                onSuccess={(user) => {
                    setAuthState({ status: "authenticated", user });
                    if (pathname === "/login" || pathname === "/") {
                        router.replace(safeNextPath(searchParams.get("next")));
                    }
                }}
            />
        );
    }

    return <AuthenticatedApp user={authState.user} onLogout={handleLogout} />;
}

function AuthenticatedApp({ user, onLogout }: { user: AuthUser; onLogout: () => void }) {
    const pathname = usePathname();
    const router = useRouter();
    const t = useT();
    const runtimeUser = useRuntimeSessionUser();
    const [createOrganizationOpen, setCreateOrganizationOpen] = React.useState(false);
    const [paletteOpen, setPaletteOpen] = React.useState(false);

    const overviewRes = useOverview();
    const organizationsRes = useWorkspaces();

    const organizations = organizationsRes.data ?? [];

    const reloadAll = React.useCallback(() => {
        overviewRes.reload();
        organizationsRes.reload();
    }, [overviewRes, organizationsRes]);

    // /settings 重定向至默认分区
    React.useEffect(() => {
        if (pathname === "/settings" || pathname === "/settings/") {
            router.replace(`/settings/${DEFAULT_SETTINGS_SLUG}`);
        }
    }, [pathname, router]);

    const activeWorkspaceOrganizationID = workspaceIDOf(pathname) || null;
    const frame = sessionsFrameOf(pathname);
    const sessionsFrame = frame && !frame.workspaceID ? frame.sessionID : null;
    const settingsMatch = /^\/settings(?:\/([^/]+))?\/?$/.exec(pathname);
    const activeSettingsSection = settingsMatch ? normalizeSettingsSection(settingsMatch[1]) : null;

    const detail = detailOf(pathname);
    const graph = graphOf(pathname);

    const browserFrame = detail?.kind === "browser" ? detail.id : 0;

    const inParentShell =
        activeWorkspaceOrganizationID === null &&
        activeSettingsSection === null &&
        sessionsFrame === null &&
        !browserFrame;

    return (
        <UserContext.Provider value={runtimeUser}>
            <RuntimeWindowStateProvider>
                <TitlebarProvider>
                    {inParentShell ? (
                        <ConsoleLayout
                            overview={overviewRes.data}
                            username={user.username}
                            onLogout={onLogout}
                            detailKey={graph ? "graph" : detail ? detailKeyOf(detail) : null}
                        >
                            {graph ? (
                                <AssetGraphPage node={graph} />
                            ) : detail?.kind === "host" ? (
                                <HostDetailPage
                                    host={detail.host}
                                    within={detail.organization}
                                    organizations={organizations}
                                />
                            ) : detail?.kind === "asset" ? (
                                <AssetDetailPage assetID={detail.id} organizationID={detail.organization} />
                            ) : detail?.kind === "finding" ? (
                                <FindingDetailPage
                                    findingID={detail.id}
                                    organizationID={detail.organization}
                                    organizations={organizations}
                                />
                            ) : detail?.kind === "resource" ? (
                                <ResourceDetailPage
                                    resourceID={detail.id}
                                    organizationID={detail.organization}
                                    organizations={organizations}
                                />
                            ) : detail?.kind === "survey" ? (
                                <SurveyDetailPage surveyID={detail.id} organizations={organizations} />
                            ) : detail?.kind === "probe" ? (
                                <ProbeDetailPage probeID={detail.id} organizations={organizations} />
                            ) : detail?.kind === "expkit" ? (
                                <ExpkitDetailPage ruleID={detail.id} />
                            ) : detail?.kind === "fingerprint" ? (
                                <FingerprintDetailPage fingerprintID={detail.id} />
                            ) : pathname.startsWith("/paths") ? (
                                <PathsPage organizations={organizations} />
                            ) : pathname.startsWith("/resources") ? (
                                <ResourcesPage organizations={organizations} />
                            ) : pathname.startsWith("/assets") ? (
                                <AssetsPage organizations={organizations} />
                            ) : pathname.startsWith("/hosts") ? (
                                <HostsPage organizations={organizations} />
                            ) : pathname.startsWith("/networks") ? (
                                <NetworksPage organizations={organizations} />
                            ) : pathname.startsWith("/exclusions") ? (
                                <ExclusionsPage />
                            ) : pathname.startsWith("/surveys") ? (
                                <SurveysPage organizations={organizations} />
                            ) : pathname.startsWith("/nodes") ? (
                                <NodesPage organizations={organizations} />
                            ) : pathname.startsWith("/bridges") ? (
                                <BridgesPage organizations={organizations} />
                            ) : pathname.startsWith("/browser-sessions") ? (
                                <BrowserSessionsPage organizations={organizations} />
                            ) : pathname === "/learning/fingerprints" ? (
                                <FingerprintIntakesPage />
                            ) : pathname === "/learning/expkit" ? (
                                <ExpkitIntakesPage />
                            ) : pathname.startsWith("/fingerprints") ? (
                                <FingerprintsPage />
                            ) : pathname.startsWith("/organizations") ? (
                                <OrganizationsPage
                                    organizations={organizations}
                                    total={organizationsRes.total}
                                    loading={organizationsRes.loading}
                                    error={organizationsRes.error}
                                    onReload={organizationsRes.reload}
                                    onOpenCreate={() => setCreateOrganizationOpen(true)}
                                />
                            ) : pathname.startsWith("/findings") ? (
                                <FindingsPage organizations={organizations} />
                            ) : pathname === "/usage" ? (
                                <UsageView leading={<MobileNavButton />} />
                            ) : pathname.startsWith("/probes") ? (
                                <ProbesPage organizations={organizations} />
                            ) : pathname.startsWith("/probe-rules") ? (
                                <ProbeRulesPage />
                            ) : pathname.startsWith("/expkit") ? (
                                <ExpkitPage />
                            ) : pathname.startsWith("/docker") ? (
                                <DockerPage />
                            ) : (
                                <OverviewPage
                                    overview={overviewRes.data}
                                    organizations={organizations}
                                    loading={overviewRes.loading}
                                    error={overviewRes.error}
                                    onReload={reloadAll}
                                    onOpenCreate={() => setCreateOrganizationOpen(true)}
                                />
                            )}
                        </ConsoleLayout>
                    ) : null}

                    <OrganizationWorkspaceHost
                        activeOrganizationID={activeWorkspaceOrganizationID}
                        organizations={organizations}
                        loadingOrganizations={organizationsRes.loading}
                        onReload={reloadAll}
                    />

                    {sessionsFrame !== null ? (
                        <SessionsHost sessionID={sessionsFrame} organizations={organizations} />
                    ) : null}
                    {browserFrame ? (
                        <BrowserSessionDetailPage
                            key={browserFrame}
                            sessionID={browserFrame}
                            organizations={organizations}
                        />
                    ) : null}

                    {activeSettingsSection !== null ? <RuntimeSettingsLayer section={activeSettingsSection} /> : null}

                    <WorkspaceFormDialog
                        open={createOrganizationOpen}
                        onOpenChange={setCreateOrganizationOpen}
                        onSaved={(created) => {
                            organizationsRes.reload();
                            router.push(`/organizations/${created.id}`);
                        }}
                    />
                    <GlobalShortcuts />
                    <CommandPalette
                        open={paletteOpen}
                        onOpenChange={setPaletteOpen}
                        pages={CONSOLE_NAV.flatMap((group) => group.items)
                            .flatMap((item) => item.sections ?? [item])
                            .map((page) => ({
                                id: page.id,
                                title: navText(page, t),
                                url: page.url,
                                icon: page.icon,
                            }))}
                        workspaceID={activeWorkspaceOrganizationID ?? 0}
                    />
                    <Notifier enabled={runtimeUser !== null} />
                </TitlebarProvider>
            </RuntimeWindowStateProvider>
        </UserContext.Provider>
    );
}
