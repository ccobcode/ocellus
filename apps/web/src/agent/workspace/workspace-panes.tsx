import { House } from "lucide-react";
import { RefDeepLink } from "@/agent/harness/workspace/ref-deep-link";
import type { WorkspacePane } from "@/agent/lib/workspace-panes";
import { findPane, PluginPaneFrame, type PluginPaneRef, paneIcon, paneKey } from "@/agent/plugin-port";
import type { SegmentedOption } from "@ocellus/design";
import type { T } from "@/i18n";
import type { Organization } from "@/lib/types";

export function workspacePanes(t: T, pluginPanes: PluginPaneRef[]): SegmentedOption<WorkspacePane>[] {
    return [
        { value: "overview", label: t("pane.overview"), icon: House },
        ...pluginPanes.map((p) => ({ value: paneKey(p), label: p.label, icon: paneIcon(p) })),
    ];
}

/** 渲染工作空间的插件分区内容并消费 ?ref= 深链。 */
export function WorkspacePaneContent({
    detail,
    pane,
    pluginPanes,
}: {
    detail: Organization;
    pane: WorkspacePane;
    pluginPanes: PluginPaneRef[];
}) {
    const pluginPane = findPane(pluginPanes, pane);
    if (!pluginPane) return null;
    return (
        <>
            <RefDeepLink />
            <PluginPaneFrame pane={pluginPane} workspaceID={detail.id} />
        </>
    );
}
