import { FileText } from "lucide-react";
import type { T } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter } from "@/navigation";
import { AssetDetailPage } from "@/ocellus/app/pages/asset-detail";
import { BrowserSessionView } from "@/ocellus/app/pages/browser-session-detail";
import { ResourceDetailPage } from "@/ocellus/app/pages/resource-detail";
import { FindingDetailPage } from "@/ocellus/app/pages/finding-detail";
import { HostDetailPage } from "@/ocellus/app/pages/hosts";
import { ProbeDetailPage } from "@/ocellus/app/pages/probe-detail";
import { SurveyDetailPage } from "@/ocellus/app/pages/survey-detail";
import { type OrganizationRoute, organizationRouteOf, recordListHref, type RecordRef } from "@/ocellus/app/places";
import { organizationSectionIcon, organizationSectionLabel } from "@/ocellus/app/section-tabs";
import { defineTabKind, defineTabLink, screenTitle, useWorkspaces } from "@/window";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        /** 组织内记录的页面在会话侧栏里的标签，按地址去重。 */
        "organization-page": { path: string; title: string };
    }
}

/** 记录自己的页面；不在组织地址下打开时 organizationID 为空，页面读到归属后换成组织下的地址。 */
export function RecordPage({
    record: d,
    organizationID,
    organizations,
}: {
    record: RecordRef;
    organizationID?: number;
    organizations: Organization[];
}) {
    const router = useRouter();
    const props = { organizationID, organizations };
    if (d.kind === "host") return <HostDetailPage key={d.host} host={d.host} {...props} />;
    if (d.kind === "asset") return <AssetDetailPage key={d.id} assetID={d.id} organizationID={organizationID} />;
    if (d.kind === "finding") return <FindingDetailPage key={d.id} findingID={d.id} {...props} />;
    if (d.kind === "survey") return <SurveyDetailPage key={d.id} surveyID={d.id} {...props} />;
    if (d.kind === "probe") return <ProbeDetailPage key={d.id} probeID={d.id} {...props} />;
    if (d.kind === "browser")
        return (
            <BrowserSessionView
                key={d.id}
                sessionID={d.id}
                onLeft={() => router.push(recordListHref("browser", organizationID))}
                {...props}
            />
        );
    return <ResourceDetailPage key={d.id} resourceID={d.id} {...props} />;
}

export function OrganizationDetail({
    route,
    organizations,
}: {
    route: Extract<OrganizationRoute, { kind: "detail" }>;
    organizations: Organization[];
}) {
    return <RecordPage record={route.detail} organizationID={route.id} organizations={organizations} />;
}

function OrganizationPageTab({ path }: { path: string }) {
    const organizations = useWorkspaces().data ?? [];
    const route = organizationRouteOf(path);
    return route?.kind === "detail" ? <OrganizationDetail route={route} organizations={organizations} /> : null;
}

/** 标签名是页面回报的记录名；回报前主机即主机名，其余以分区名占位。 */
function tabTitle(t: T, path: string, title: string): string {
    if (title) return title;
    const route = organizationRouteOf(path);
    if (route?.kind !== "detail") return path;
    return route.detail.kind === "host" ? route.detail.host : organizationSectionLabel(t, route.section);
}

defineTabKind("organization-page", {
    key: (tab) => `organization-page:${tab.path}`,
    href: (tab) => tab.path,
    title: (tab, t) => tabTitle(t, tab.path, tab.title),
    hint: (tab) => tab.path,
    icon: (tab) => {
        const route = organizationRouteOf(tab.path);
        const Icon = route?.kind === "detail" ? organizationSectionIcon(route.section) : FileText;
        return <Icon className="size-4" />;
    },
    render: (tab) => <OrganizationPageTab path={tab.path} />,
    // i18n-allow: 给模型看的屏幕文字不译
    screen: (tab) => `- 组织子页 ${tab.path}${screenTitle(tab.title)}`,
});

defineTabLink("organization-page", (href) => {
    const path = href.split("?")[0];
    const route = organizationRouteOf(path);
    return route?.kind === "detail" && route.detail.kind !== "browser"
        ? { kind: "organization-page", path, title: "" }
        : null;
});
