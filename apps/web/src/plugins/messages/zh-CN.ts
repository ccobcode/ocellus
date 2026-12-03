import type { ZhMessages } from "@/i18n/translate";
import type { pluginsEn } from "./en";

/** 插件宿主的简体中文词条 (见 en.ts): 缺键与多键 tsc 都报错. */
export const pluginsZhCN: ZhMessages<typeof pluginsEn> = {
    "plugin.pane.noun": "分区",
    "plugin.view.noun": "视图",
};
