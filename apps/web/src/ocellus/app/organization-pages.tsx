import { FileText } from "lucide-react";
import * as React from "react";
import { useRouter } from "@/navigation";
import { AssetDetailPage } from "@/ocellus/app/pages/asset-detail";
import { ResourceDetailPage } from "@/ocellus/app/pages/resource-detail";
import { FindingDetailPage } from "@/ocellus/app/pages/finding-detail";
import { HostDetailPage } from "@/ocellus/app/pages/hosts";
import { ProbeDetailPage } from "@/ocellus/app/pages/probe-detail";
import { SurveyDetailPage } from "@/ocellus/app/pages/survey-detail";
import { organizationRouteOf } from "@/ocellus/app/places";
import { organizationSectionIcon } from "@/ocellus/app/section-tabs";
import { OwnTab } from "@/ocellus/components/page-header";
import { defineTabKind, keyOfTab, screenTitle, useOpenInWorkspace, useWorkspaces, type WorkspaceTab } from "@/window";
import { wantTab } from "@/window/lib/places";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        /** 组织内实体详情标签, 按路径去重. */
        "organization-page": { path: string; title: string };
    }
}

export function OrganizationDetail({ path }: { path: string }) {
    const organizations = useWorkspaces().data ?? [];
    const route = organizationRouteOf(path);
    if (route?.kind !== "detail") return null;
    const d = route.detail;
    const id = route.id;
    if (d.kind === "host") return <HostDetailPage host={d.host} within={id} organizations={organizations} />;
    if (d.kind === "asset") return <AssetDetailPage assetID={d.id} organizationID={id} />;
    if (d.kind === "finding")
        return <FindingDetailPage findingID={d.id} organizationID={id} organizations={organizations} />;
    if (d.kind === "survey")
        return <SurveyDetailPage surveyID={d.id} organizationID={id} organizations={organizations} />;
    if (d.kind === "probe") return <ProbeDetailPage probeID={d.id} organizationID={id} organizations={organizations} />;
    return <ResourceDetailPage resourceID={d.id} organizationID={id} organizations={organizations} />;
}

export function organizationPageTitle(path: string): string {
    const route = organizationRouteOf(path);
    if (route?.kind !== "detail") return path;
    return route.detail.kind === "host" ? route.detail.host : `#${route.detail.id}`;
}

/** 组织路由命中实体详情时将其开为独立标签, 并将视图地址回退至原一级页面 (viewPath). */
export function OpenAsTab({ path, viewPath }: { path: string; viewPath: string }) {
    const open = useOpenInWorkspace();
    const router = useRouter();
    React.useEffect(() => {
        const route = organizationRouteOf(path);
        if (!open || !route) return;
        // 延后至本轮副作用之后打开, 避免标签宿主按路由变更切回视图
        const timer = setTimeout(() => {
            const tab: WorkspaceTab = { kind: "organization-page", path, title: organizationPageTitle(path) };
            open(tab, true);
            wantTab(route.id, keyOfTab(tab));
            router.replace(viewPath);
        });
        return () => clearTimeout(timer);
    }, [open, router, path, viewPath]);
    return null;
}

defineTabKind("organization-page", {
    key: (tab) => `organization-page:${tab.path}`,
    title: (tab) => tab.title,
    hint: (tab) => tab.path,
    icon: (tab) => {
        const route = organizationRouteOf(tab.path);
        const Icon = route?.kind === "detail" ? organizationSectionIcon(route.section) : FileText;
        return <Icon className="size-4" />;
    },
    render: (tab) => (
        <OwnTab.Provider value={true}>
            <OrganizationDetail path={tab.path} />
        </OwnTab.Provider>
    ),
    // i18n-allow: 给模型看的屏幕文字不译
    screen: (tab) => `- 组织子页 ${tab.path}${screenTitle(tab.title)}`,
});
