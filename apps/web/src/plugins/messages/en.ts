/** 插件宿主的英文词条 (见 i18n/en.ts): 组装根 (app/messages.ts) 合进整张词表. */
export const pluginsEn = {
    "plugin.pane.noun": "pane",
    "plugin.view.noun": "view",
} as const;

declare module "@/i18n/translate" {
    interface MessageKeys extends Record<keyof typeof pluginsEn, true> {}
}
