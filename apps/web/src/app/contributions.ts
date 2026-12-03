import { contributeAgentPalette } from "@/agent/palette";
import { contributeEditorPanels } from "@/editor/editor-panels";
import { contributeEditorTabs } from "@/editor/editor-tabs";
import { contributePluginHost } from "@/plugins/plugin-panes";
import { contributePluginTabs } from "@/plugins/plugin-tabs";

/** 按 editor, agent, 插件宿主次序向 window 注册表登记界面贡献, 在首次渲染前调用一次. */
export function contribute() {
    contributeEditorTabs();
    contributeEditorPanels();
    contributeAgentPalette();
    contributePluginHost();
    contributePluginTabs();
}
