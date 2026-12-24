import { CommandPalette } from "@/window/command-palette";
import { GlobalShortcuts } from "@/app/global-shortcuts";
import { auth } from "@/window/lib/auth";
import { UserContext } from "@/window/lib/user";
import { navText } from "@/window/sidebar/sidebar-items";
import { useWorkspaces } from "@/window/lib/workspace-list";
import { reportReplyLanguage } from "@/agent/lib/client";
import { Notifier } from "@/agent/notifier";
import { HOME_HREF, onUnauthorized, sessionsFrameOf, workspaceIDOf } from "@/lib/console";
import type { Organization, User } from "@/lib/types";
import { usePathname, useRouter, useSearchParams } from "@/navigation";
import * as React from "react";
import { ConsoleLayout } from "@/ocellus/app/console-layout";
import { UsageView } from "@/agent/usage/usage-view";
import { useT } from "@/i18n";
import { LoginPage } from "@/ocellus/app/login-page";
import { CONSOLE_PAGES, consolePageOf } from "@/ocellus/app/nav";
import { RecordPage } from "@/ocellus/app/organization-pages";
import { AssetsPage } from "@/ocellus/app/pages/assets";
import { BrowserSessionsPage } from "@/ocellus/app/pages/browser-sessions";
import { PageMissing } from "@/ocellus/app/pages/missing";
import { OrganizationPage } from "@/ocellus/app/pages/organization";
import { ResourcesPage } from "@/ocellus/app/pages/resources";
import { DockerPage } from "@/ocellus/app/pages/docker";
import { FindingsPage } from "@/ocellus/app/pages/findings";
import { FingerprintDetailPage } from "@/ocellus/app/pages/fingerprint-detail";
import { FingerprintIntakesPage } from "@/ocellus/app/pages/fingerprint-intakes";
import { FingerprintsPage } from "@/ocellus/app/pages/fingerprints";
import { HostsPage } from "@/ocellus/app/pages/hosts";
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
import { ProbeRulesPage } from "@/ocellus/app/pages/probe-rules";
import { ProbesPage } from "@/ocellus/app/pages/probes";
import { ExclusionsPage } from "@/ocellus/app/pages/exclusions";
import { SessionsHost } from "@/ocellus/app/pages/sessions";
import { SettingsPage } from "@/ocellus/app/pages/settings";
import { SurveysPage } from "@/ocellus/app/pages/surveys";
import { type AuthUser, fetchAuthMe, signOut, useOverview } from "@/ocellus/lib/client";
import { detailOf, graphOf, organizationRouteOf } from "@/ocellus/app/places";
import { AssetGraphPage } from "@/ocellus/app/asset-graph";

type AuthState = { status: "loading" } | { status: "unauthenticated" } | { status: "authenticated"; user: AuthUser };

function safeNextPath(raw: string | null): string {
    if (!raw?.startsWith("/") || raw.startsWith("//") || raw === "/login") {
        return HOME_HREF;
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

function useRuntimeSessionUser(): User | null {
    const [user, setUser] = React.useState<User | null>(null);
    React.useEffect(() => {
        let alive = true;
        auth.session().then((s) => {
            if (!alive || s.state !== "authenticated") return;
            setUser(s.user);
            reportReplyLanguage();
        });
        return () => {
            alive = false;
        };
    }, []);
    return user;
}

/** 组织之外的页面：地址即页面，没有对应页面的地址给出“不存在”而不落到概览。 */
function GlobalPage({
    pathname,
    organizations,
    pages,
}: {
    pathname: string;
    organizations: Organization[];
    pages: { overview: React.ReactNode; organizations: React.ReactNode };
}) {
    const graph = graphOf(pathname);
    if (graph) return <AssetGraphPage node={graph} />;
    const detail = detailOf(pathname);
    if (detail?.kind === "expkit") return <ExpkitDetailPage key={detail.id} ruleID={detail.id} />;
    if (detail?.kind === "fingerprint") return <FingerprintDetailPage key={detail.id} fingerprintID={detail.id} />;
    if (detail) return <RecordPage record={detail} organizations={organizations} />;
    const page = consolePageOf(pathname);
    if (page?.id === "settings") return <SettingsPage />;
    if (page?.id === "overview") return pages.overview;
    if (!page || pathname !== page.url) return <PageMissing />;
    switch (page.id) {
        case "organizations":
            return pages.organizations;
        case "findings":
            return <FindingsPage organizations={organizations} />;
        case "networks":
            return <NetworksPage organizations={organizations} />;
        case "hosts":
            return <HostsPage organizations={organizations} />;
        case "assets":
            return <AssetsPage organizations={organizations} />;
        case "paths":
            return <PathsPage organizations={organizations} />;
        case "resources":
            return <ResourcesPage organizations={organizations} />;
        case "surveys":
            return <SurveysPage organizations={organizations} />;
        case "probes":
            return <ProbesPage organizations={organizations} />;
        case "exclusions":
            return <ExclusionsPage />;
        case "fingerprints":
            return <FingerprintsPage />;
        case "probe-rules":
            return <ProbeRulesPage />;
        case "expkit":
            return <ExpkitPage />;
        case "fingerprint-intakes":
            return <FingerprintIntakesPage />;
        case "expkit-intakes":
            return <ExpkitIntakesPage />;
        case "nodes":
            return <NodesPage organizations={organizations} />;
        case "bridges":
            return <BridgesPage organizations={organizations} />;
        case "browser-sessions":
            return <BrowserSessionsPage organizations={organizations} />;
        case "docker":
            return <DockerPage />;
        case "usage":
            return <UsageView />;
        default:
            return <PageMissing />;
    }
}

function AuthenticatedApp({ user, onLogout }: { user: AuthUser; onLogout: () => void }) {
    const pathname = usePathname();
    const router = useRouter();
    const t = useT();
    const runtimeUser = useRuntimeSessionUser();
    const [createOrganizationOpen, setCreateOrganizationOpen] = React.useState(false);
    const [paletteOpen, setPaletteOpen] = React.useState(false);

    const overview = useOverview();
    const organizationsRes = useWorkspaces();
    const organizations = organizationsRes.data ?? [];

    const reloadAll = () => {
        overview.reload();
        organizationsRes.reload();
    };
    const openCreate = () => setCreateOrganizationOpen(true);

    const route = organizationRouteOf(pathname);
    const page = () => {
        if (sessionsFrameOf(pathname)) return null;
        if (route)
            return <OrganizationPage key={route.id} route={route} organizations={organizations} onReload={reloadAll} />;
        return (
            <GlobalPage
                pathname={pathname}
                organizations={organizations}
                pages={{
                    overview: (
                        <OverviewPage
                            overview={overview.data}
                            organizations={organizations}
                            loading={overview.loading}
                            error={overview.error}
                            onReload={reloadAll}
                            onOpenCreate={openCreate}
                        />
                    ),
                    organizations: (
                        <OrganizationsPage
                            organizations={organizations}
                            total={organizationsRes.total}
                            loading={organizationsRes.loading}
                            error={organizationsRes.error}
                            onReload={organizationsRes.reload}
                            onOpenCreate={openCreate}
                        />
                    ),
                }}
            />
        );
    };

    return (
        <UserContext.Provider value={runtimeUser}>
            <ConsoleLayout
                overview={overview.data}
                organizations={organizations}
                organizationTotal={organizationsRes.total}
                account={{ username: user.username, onLogout }}
            >
                {page()}
                <SessionsHost />
            </ConsoleLayout>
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
                pages={CONSOLE_PAGES.map((item) => ({
                    id: item.id,
                    title: navText(item, t),
                    url: item.url,
                    icon: item.icon,
                }))}
                workspaceID={workspaceIDOf(pathname)}
            />
            <Notifier enabled={runtimeUser !== null} />
        </UserContext.Provider>
    );
}
