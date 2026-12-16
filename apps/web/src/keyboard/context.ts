import type { ShortcutContext } from "./keymap";

const visible = (selector: string) =>
    [...document.querySelectorAll(selector)].some((el) => el.getClientRects().length > 0);

/** 采集 DOM 焦点上下文 (局部状态如补全展开由调用方补充). */
export function shortcutContext(target: EventTarget | null): ShortcutContext {
    const el = target instanceof Element ? target : document.activeElement;
    const workspace = [...document.querySelectorAll<HTMLElement>("[data-workspace-id]")].find(
        (node) => node.getClientRects().length > 0,
    );
    const within = (selector: string) => Boolean(el?.closest(selector));
    return {
        workspace: Boolean(workspace),
        workspaceID: Number(workspace?.dataset.workspaceId) || 0,
        sessionID: Number(workspace?.dataset.sessionId) || 0,
        target: el,
        dialog: visible('[role="dialog"], [role="alertdialog"]'),
        drawer: visible("[data-sidebar-drawer][data-open]"),
        palette: visible("[data-command-palette]"),
        textInput: within('input, textarea, select, [contenteditable="true"]'),
        composer: within('[data-keyboard-scope="composer"]'),
        feed: within('[data-area="feed"]'),
        files: within('[data-area="files"]'),
        // 排除同用 CodeMirror 的会话输入框.
        editor: within('.cm-editor:not(:has([data-keyboard-scope="composer"])), [data-area="editor"]'),
        terminal: within('[data-area="terminal"]'),
        suggestions: false,
    };
}
