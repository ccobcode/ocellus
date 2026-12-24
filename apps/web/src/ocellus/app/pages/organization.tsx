import { Button, ListEmpty, PageLoading, page as pageClass } from "@ocellus/design";
import { PluginPaneFrame, PluginTab } from "@/plugins/plugin-panes";
import { usePluginPanes } from "@/agent/lib/client";
import { useWorkspaceSessions } from "@/agent/lib/workspace-sessions";
import { useT } from "@/i18n";
import type { PluginRoute } from "@/lib/plugin-address";
import type { Organization } from "@/lib/types";
import { isNotFound } from "@/lib/use-fetch";
import { Link } from "@/navigation";
import { AssetGraphPage } from "@/ocellus/app/asset-graph";
import { RecordPage } from "@/ocellus/app/record-pages";
import { PageMissing } from "@/ocellus/app/pages/missing";
import { OrganizationOverviewPane, OrganizationSectionPane } from "@/ocellus/app/pages/organizations";
import { type OrganizationRoute, organizationHref } from "@/ocellus/app/places";
import { useWorkspaceDetail, WorkspaceNavProvider } from "@/window";

function OrganizationOverview({ organization, onChanged }: { organization: Organization; onChanged: () => void }) {
    const { sessions, teamSessions, reload } = useWorkspaceSessions(organization.id);
    return (
        <OrganizationOverviewPane
            detail={organization}
            sessions={sessions ?? []}
            teamSessions={teamSessions}
            onChanged={() => {
                reload();
                onChanged();
            }}
        />
    );
}

/** 插件在组织下的页面：分区页与条目页都由插件前端渲染。 */
function OrganizationPlugin({ route }: { route: PluginRoute }) {
    const panes = usePluginPanes();
    if (route.node)
        return (
            <PluginTab
                tab={{
                    plugin: route.plugin,
                    view: route.key,
                    id: route.node,
                    title: "",
                }}
                workspaceID={route.workspaceID}
            />
        );
    const pane = panes.data?.find((p) => p.plugin === route.plugin && p.key === route.key);
    if (!pane)
        return panes.data || panes.error ? (
            panes.error ? (
                <ListEmpty kind="error" message={panes.error} onRetry={panes.reload} className="flex-1" />
            ) : (
                <PageMissing />
            )
        ) : (
            <PageLoading />
        );
    return <PluginPaneFrame pane={pane} workspaceID={route.workspaceID} />;
}

/** 组织页（/organizations/<id>/…，会话页除外）。 */
export function OrganizationPage({
    route,
    organizations,
    onReload,
}: {
    route: OrganizationRoute;
    organizations: Organization[];
    onReload: () => void;
}) {
    const t = useT();
    const { id } = route;
    const detail = useWorkspaceDetail(id);
    const organization = detail.data ?? organizations.find((o) => o.id === id);
    const reload = () => {
        detail.reload();
        onReload();
    };

    if (!organization) {
        if (!detail.error) return <PageLoading />;
        return !isNotFound(detail.failure) ? (
            <ListEmpty kind="error" message={detail.error} onRetry={detail.reload} className="flex-1" />
        ) : (
            <div className={pageClass}>
                <ListEmpty
                    kind="missing"
                    noun={t("organization.missing.noun")}
                    id={`#${id}`}
                    action={
                        <Button size="sm" asChild>
                            <Link href="/organizations">{t("organization.backToList")}</Link>
                        </Button>
                    }
                />
            </div>
        );
    }

    const body = () => {
        switch (route.kind) {
            case "root":
                return <OrganizationOverview organization={organization} onChanged={reload} />;
            case "section":
                return (
                    <OrganizationSectionPane
                        key={route.tab}
                        organizationID={id}
                        organization={organization}
                        tab={route.tab}
                        organizations={organizations}
                        onChanged={reload}
                        onReload={onReload}
                    />
                );
            case "detail":
                return <RecordPage record={route.detail} organizationID={route.id} organizations={organizations} />;
            case "graph":
                return <AssetGraphPage node={route.node} organizationID={id} />;
            case "plugin":
                return <OrganizationPlugin route={route.route} />;
            default:
                return <PageMissing href={organizationHref(id)} label={t("pane.overview")} />;
        }
    };
    return (
        <WorkspaceNavProvider workspaceID={id}>
            <div key={id} data-workspace-id={id} className="flex min-w-0 flex-1 flex-col">
                {body()}
            </div>
        </WorkspaceNavProvider>
    );
}
