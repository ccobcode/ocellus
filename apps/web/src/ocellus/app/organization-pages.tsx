import { FileText } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import type { T } from "@/i18n";
import { useRouter } from "@/navigation";
import { AssetDetailPage } from "@/ocellus/app/pages/asset-detail";
import { ResourceDetailPage } from "@/ocellus/app/pages/resource-detail";
import { FindingDetailPage } from "@/ocellus/app/pages/finding-detail";
import { HostDetailPage } from "@/ocellus/app/pages/hosts";
import { ProbeDetailPage } from "@/ocellus/app/pages/probe-detail";
import { SurveyDetailPage } from "@/ocellus/app/pages/survey-detail";
import { graphHref, organizationRouteOf } from "@/ocellus/app/places";
import { organizationSectionIcon, organizationSectionLabel } from "@/ocellus/app/section-tabs";
import { OwnTab, RetitleTab } from "@/ocellus/components/page-header";
import {
    defineTabKind,
    defineTabMenu,
    keyOfTab,
    screenTitle,
    useOpenInWorkspace,
    useWorkspaces,
    type WorkspaceTab,
} from "@/window";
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

/** 子页标签名: 详情页头回填的实体标题 (RetitleTab); 回填前主机详情即主机名, 其余以分区名占位. */
export function organizationPageTitle(t: T, path: string, title = ""): string {
    if (title) return title;
    const route = organizationRouteOf(path);
    if (route?.kind !== "detail") return path;
    return route.detail.kind === "host" ? route.detail.host : organizationSectionLabel(t, route.section);
}

/** 组织路由命中实体详情时将其开为独立标签, 并将视图地址退回原一级页面 (viewPath, 上一条历史即该页时后退而不留重复条目). */
export function OpenAsTab({ path, viewPath }: { path: string; viewPath: string }) {
    const open = useOpenInWorkspace();
    const router = useRouter();
    React.useEffect(() => {
        const route = organizationRouteOf(path);
        if (!open || !route) return;
        // 延后至本轮副作用之后打开, 避免标签宿主按路由变更切回视图
        const timer = setTimeout(() => {
            const tab: WorkspaceTab = { kind: "organization-page", path, title: "" };
            open(tab, true);
            wantTab(route.id, keyOfTab(tab));
            router.backTo(viewPath);
        });
        return () => clearTimeout(timer);
    }, [open, router, path, viewPath]);
    return null;
}

defineTabKind("organization-page", {
    key: (tab) => `organization-page:${tab.path}`,
    title: (tab, t) => organizationPageTitle(t, tab.path, tab.title),
    hint: (tab) => tab.path,
    icon: (tab) => {
        const route = organizationRouteOf(tab.path);
        const Icon = route?.kind === "detail" ? organizationSectionIcon(route.section) : FileText;
        return <Icon className="size-4" />;
    },
    render: (tab, ctx) => (
        <OwnTab.Provider value={true}>
            <RetitleTab.Provider value={ctx.retitle}>
                <OrganizationDetail path={tab.path} />
            </RetitleTab.Provider>
        </OwnTab.Provider>
    ),
    // i18n-allow: 给模型看的屏幕文字不译
    screen: (tab) => `- 组织子页 ${tab.path}${screenTitle(tab.title)}`,
});

/** 标签对应的控制台深链 (组织详情, 组织 Graph, 浏览器会话); 其余标签无独立地址. */
function tabLink(tab: WorkspaceTab): string | null {
    if (tab.kind === "organization-page") return tab.path;
    if (tab.kind === "asset-graph") return graphHref(tab.organization, tab.node);
    if (tab.kind === "browser-session") return `/browser-sessions/${tab.sessionID}`;
    return null;
}

defineTabMenu("ocellus.link", {
    order: 10,
    items: (tab, { t }) => {
        const path = tabLink(tab);
        if (!path) return [];
        return [
            {
                label: t("common.copyLink"),
                onSelect: () =>
                    void navigator.clipboard.writeText(new URL(path, window.location.origin).href).catch((err) =>
                        toast.error(t("common.copyLinkFailed"), {
                            description: err instanceof Error ? err.message : String(err),
                        }),
                    ),
            },
        ];
    },
});
