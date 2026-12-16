/**
 * 全站快捷键定义表: keys 小写且 mod 在 Mac 映射为 ⌘ (其余为 Ctrl), 词表键为 shortcut.<id>.
 * arrowup/arrowdown 在 Mac 自动附带 ctrl+p/ctrl+n (见 usableKeys 与 keyboard/index 转发).
 */
export interface Shortcut {
    keys: string | readonly string[];
    scope: Scope;
    platform?: "mac";
    when?: (context: ShortcutContext) => boolean;
    handledLocally?: boolean;
}

export type Scope = "global" | "workspace" | "feed" | "files" | "form" | "editor" | "terminal" | "composer" | "input";

export interface ShortcutContext {
    workspaceID: number;
    sessionID: number;
    target: Element | null;
    workspace: boolean;
    dialog: boolean;
    /** 窄屏的侧栏全屏层已展开: 它盖住整页, Esc 先收起它 (nav.close), 页面层的 Esc 动作让路. */
    drawer: boolean;
    palette: boolean;
    textInput: boolean;
    composer: boolean;
    feed: boolean;
    files: boolean;
    editor: boolean;
    terminal: boolean;
    suggestions: boolean;
}

const scopeWhen: Record<Scope, (context: ShortcutContext) => boolean> = {
    global: (c) => !c.dialog,
    workspace: (c) => c.workspace && !c.dialog,
    feed: (c) => c.feed && !c.dialog,
    files: (c) => c.files && !c.textInput && !c.dialog,
    form: (c) => !c.terminal,
    editor: (c) => c.editor,
    terminal: (c) => c.terminal && !c.dialog,
    composer: (c) => c.composer && !c.dialog,
    input: (c) => c.textInput && c.suggestions,
};

export const SCOPES: readonly Scope[] = [
    "global",
    "workspace",
    "feed",
    "files",
    "composer",
    "input",
    "form",
    "editor",
    "terminal",
];
export const scopeLabelKey = (scope: Scope) => `shortcut.scope.${scope}` as const;

export const KEYMAP = {
    "palette.toggle": { keys: "mod+k", scope: "global", when: (c) => !c.dialog || c.palette },
    "workspace.pick": { keys: "mod+/", scope: "global", when: (c) => !c.dialog || c.palette },
    "session.switch": {
        keys: "mod+shift+f",
        scope: "workspace",
        when: (c) => c.workspace && (!c.dialog || c.palette),
    },
    "settings.open": { keys: "mod+,", scope: "global" },
    "shortcuts.show": { keys: "?", scope: "global" },
    "nav.close": { keys: "escape", scope: "global", when: (c) => c.drawer && !c.dialog },
    "selection.exit": { keys: "escape", scope: "global", when: (c) => !c.dialog && !c.drawer },
    // 仅 Mac 生效 (其余平台 Ctrl+- 为页面缩放, 终端内留给 shell 撤销).
    "page.back": { keys: "ctrl+-", scope: "global", platform: "mac", when: (c) => !c.dialog && !c.terminal },
    // 触发页头返回键; 存在未保存守卫时由返回键自身跳过 (见 lib/exit-guard).
    "page.return": {
        keys: "escape",
        scope: "global",
        when: (c) => !c.dialog && !c.drawer && !c.textInput && !c.terminal && !c.editor && !c.files,
    },

    "terminal.toggle": { keys: "ctrl+`", scope: "workspace" },
    "files.toggle": { keys: "mod+shift+e", scope: "workspace" },
    "git.toggle": { keys: "ctrl+shift+g", scope: "workspace" },
    "pane.toggle": { keys: "mod+\\", scope: "workspace" },
    "files.goTo": { keys: ["mod+shift+g", "mod+p"], scope: "workspace" },
    "split.left": { keys: "arrowleft", scope: "workspace", when: (c) => c.workspace && !c.dialog && !c.terminal },
    "split.right": { keys: "arrowright", scope: "workspace", when: (c) => c.workspace && !c.dialog && !c.terminal },
    "turn.previous": { keys: "arrowup", scope: "feed", when: (c) => c.feed && !c.dialog && !c.textInput },
    "turn.next": { keys: "arrowdown", scope: "feed", when: (c) => c.feed && !c.dialog && !c.textInput },
    "feed.focusInput": {
        keys: "enter",
        scope: "feed",
        when: (c) => c.feed && !c.dialog && c.target instanceof HTMLElement && c.target.dataset.area === "feed",
    },
    "session.stop": {
        keys: "escape",
        scope: "workspace",
        when: (c) => c.workspace && !c.dialog && !c.drawer && !c.palette && !c.terminal && !c.editor && !c.files,
    },
    "files.next": { keys: "arrowdown", scope: "files" },
    "files.previous": { keys: "arrowup", scope: "files" },
    "files.extendNext": { keys: "shift+arrowdown", scope: "files" },
    "files.extendPrevious": { keys: "shift+arrowup", scope: "files" },
    "files.selectAll": { keys: "mod+a", scope: "files" },
    "files.expand": { keys: "arrowright", scope: "files" },
    "files.collapse": { keys: "arrowleft", scope: "files" },
    "files.open": { keys: ["space", "mod+arrowdown"], scope: "files" },
    "files.rename": { keys: ["enter", "f2"], scope: "files" },
    "files.delete": { keys: ["mod+backspace", "delete"], scope: "files" },
    "files.cut": { keys: "mod+x", scope: "files" },
    "files.paste": { keys: "mod+v", scope: "files" },
    "files.undo": { keys: "mod+z", scope: "files" },
    "files.redo": { keys: "mod+shift+z", scope: "files" },
    "files.copyPath": { keys: "mod+alt+c", scope: "files" },
    "files.copyRelativePath": { keys: "mod+alt+shift+c", scope: "files" },
    "files.cancel": { keys: "escape", scope: "files" },

    "composer.send": { keys: "enter", scope: "composer", when: (c) => c.composer && !c.dialog && !c.suggestions },
    // 运行中发送默认插队; 此键排队到本轮结束.
    "composer.queue": { keys: ["mod+enter", "ctrl+enter"], scope: "composer" },
    "composer.stop": { keys: "escape", scope: "composer", when: (c) => c.composer && !c.dialog && !c.suggestions },
    "composer.newline": { keys: ["shift+enter", "mod+shift+enter", "ctrl+shift+enter"], scope: "composer" },
    // 仅光标在首/末行且无补全列表时翻阅历史输入.
    "composer.historyPrevious": {
        keys: "arrowup",
        scope: "composer",
        when: (c) => c.composer && !c.dialog && !c.suggestions,
    },
    "composer.historyNext": {
        keys: "arrowdown",
        scope: "composer",
        when: (c) => c.composer && !c.dialog && !c.suggestions,
    },
    "completion.next": { keys: "arrowdown", scope: "input" },
    "completion.previous": { keys: "arrowup", scope: "input" },
    "completion.left": { keys: "arrowleft", scope: "input" },
    "completion.right": { keys: "arrowright", scope: "input" },
    "completion.accept": { keys: "enter", scope: "input" },
    "completion.complete": { keys: "tab", scope: "input" },
    "completion.dismiss": { keys: "escape", scope: "input" },
    "input.cancel": { keys: "escape", scope: "input", when: (c) => c.textInput },
    "input.confirm": { keys: "enter", scope: "input", when: (c) => c.textInput },
    "input.newItem": { keys: "enter", scope: "input", when: (c) => c.textInput },
    "input.removeEmptyItem": { keys: "backspace", scope: "input", when: (c) => c.textInput },
    "search.next": { keys: "enter", scope: "input", when: (c) => c.textInput },
    "search.previous": { keys: "shift+enter", scope: "input", when: (c) => c.textInput },
    "input.deleteWordBackward": { keys: "ctrl+backspace", scope: "input", when: (c) => c.textInput && !c.terminal },
    "search.replaceAll": { keys: ["mod+enter", "ctrl+enter"], scope: "input", when: (c) => c.textInput },

    "form.submit": { keys: "mod+enter", scope: "form" },

    save: { keys: "mod+s", scope: "editor", when: (c) => c.editor && !c.dialog },
    "editor.find": { keys: "mod+f", scope: "editor" },
    "editor.format": { keys: "mod+shift+l", scope: "editor" },
    "editor.selectNext": { keys: "mod+d", scope: "editor" },
    "editor.deleteToLineEnd": { keys: ["mod+k k", "mod+k mod+k"], scope: "editor" },
    "editor.completionNext": { keys: "arrowdown", scope: "editor" },
    "editor.completionPrev": { keys: "arrowup", scope: "editor" },
    "editor.deleteWordBackward": { keys: "ctrl+backspace", scope: "editor" },
    "editor.deleteWordForward": { keys: "ctrl+delete", scope: "editor" },
    // 原生编辑行为登记于此以生成菜单与快捷键提示.
    "editor.cut": { keys: "mod+x", scope: "editor" },
    "editor.copy": { keys: "mod+c", scope: "editor" },
    "editor.paste": { keys: "mod+v", scope: "editor" },
    "editor.selectAll": { keys: "mod+a", scope: "editor" },

    "terminal.up": { keys: "arrowup", scope: "terminal", handledLocally: true },
    "terminal.down": { keys: "arrowdown", scope: "terminal", handledLocally: true },
    "terminal.clear": { keys: "mod+k", scope: "terminal", handledLocally: true },
} as const satisfies Record<string, Shortcut>;

export type ShortcutId = keyof typeof KEYMAP;

export const shortcut = (id: ShortcutId): Shortcut => KEYMAP[id];
export const shortcutPriority = (id: ShortcutId) =>
    shortcut(id).scope === "global" ? 0 : shortcut(id).scope === "workspace" ? 1 : 2;

export const shortcutLabelKey = (id: ShortcutId) => `shortcut.${id}` as const;

const MODIFIERS = ["ctrl", "alt", "shift", "meta"];

function canonical(stroke: string, mac: boolean): string {
    const parts = stroke.split("+");
    const key = parts.pop() ?? "";
    const mods = parts.map((m) => (m === "mod" ? (mac ? "meta" : "ctrl") : m));
    return [...MODIFIERS.filter((m) => mods.includes(m)), key].join("+");
}

const MODIFIER_KEYS = new Set(["Control", "Shift", "Alt", "Meta", "Dead", "Unidentified", "Process", ""]);

/** 键盘事件转规范组合键 (仅按修饰键返回 null); 不含修饰键的单字符不记 shift. */
export function eventCombo(e: KeyboardEvent): string | null {
    if (MODIFIER_KEYS.has(e.key)) return null;
    let key = e.key;
    let shift = e.shiftKey;
    if (key.length === 1 && !(e.ctrlKey || e.altKey || e.metaKey)) {
        key = shift ? key.toUpperCase() : key.toLowerCase();
        shift = false;
    } else if (e.altKey && /^(Key|Digit)/.test(e.code)) {
        key = e.code.replace(/^(Key|Digit)/, "").toLowerCase(); // ⌥ 会改写字符, 按物理键还原.
    } else if ((e.ctrlKey || e.metaKey) && e.code === "Backquote") {
        key = "`";
    } else if ((e.ctrlKey || e.metaKey) && /^Digit\d$/.test(e.code)) {
        key = e.code.slice(5); // 部分布局数字键需 Shift, 按物理键还原.
    } else key = key.toLowerCase();
    if (key === " ") key = "space"; // 空格用于分隔连按序列, 空格键记作 space.
    return [e.ctrlKey && "ctrl", e.altKey && "alt", shift && "shift", e.metaKey && "meta", key]
        .filter(Boolean)
        .join("+");
}

export const LINE_KEYS: Readonly<Record<string, string>> = { arrowup: "ctrl+p", arrowdown: "ctrl+n" };

export function usableKeys(id: ShortcutId, mac: boolean): readonly string[] {
    const def = shortcut(id);
    if (def.platform === "mac" && !mac) return [];
    const listed = typeof def.keys === "string" ? [def.keys] : def.keys;
    const raw = mac ? listed.flatMap((k) => (LINE_KEYS[k] ? [k, LINE_KEYS[k]] : [k])) : listed;
    return [
        ...new Map(
            raw.map((k) => [
                k
                    .split(" ")
                    .map((part) => canonical(part, mac))
                    .join(" "),
                k,
            ]),
        ).values(),
    ];
}

/** 判断单次按键是否匹配命令 (连按序列仅由编辑器处理). */
export const isKeyOf = (id: ShortcutId, combo: string, mac: boolean) =>
    usableKeys(id, mac).some((k) => !k.includes(" ") && canonical(k, mac) === combo);

export function canRunShortcut(id: ShortcutId, combo: string, mac: boolean, context: ShortcutContext): boolean {
    const def = shortcut(id);
    if ((def.scope === "global" || def.scope === "workspace") && context.textInput && !/(ctrl|meta)\+/.test(combo))
        return false;
    return isKeyOf(id, combo, mac) && (def.when ?? scopeWhen[def.scope])(context);
}

const LABEL: Record<string, [string, string]> = {
    ctrl: ["⌃", "Ctrl"],
    alt: ["⌥", "Alt"],
    shift: ["⇧", "Shift"],
    meta: ["⌘", "Win"],
    enter: ["↵", "Enter"],
    escape: ["Esc", "Esc"],
    backspace: ["⌫", "Backspace"],
    delete: ["⌦", "Del"],
    "`": ["~", "~"],
    tab: ["⇥", "Tab"],
    arrowup: ["↑", "↑"],
    arrowdown: ["↓", "↓"],
    arrowleft: ["←", "←"],
    arrowright: ["→", "→"],
    space: ["Space", "Space"],
};

export function keysLabel(keys: string, mac: boolean): string {
    const i = mac ? 0 : 1;
    return keys
        .split(" ")
        .map((stroke) =>
            canonical(stroke, mac)
                .split("+")
                .map((part) => LABEL[part]?.[i] ?? part.toUpperCase())
                .join(mac ? "" : "+"),
        )
        .join(" ");
}
