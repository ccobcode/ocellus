// 快捷键表 (keymap.ts) 在浏览器里, Mac 与其余平台 (Windows) 上的键与提示: node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { canRunShortcut, eventCombo, isKeyOf, KEYMAP, keysLabel, shortcutPriority, usableKeys } from "./keymap.ts";

/** 一下按键 (同 KeyboardEvent 的几个字段). */
const press = (key, code, mods = {}) => ({
    key,
    code,
    ctrlKey: false,
    altKey: false,
    shiftKey: false,
    metaKey: false,
    ...mods,
});

/** 焦点状态的默认值: 在工作空间页里, 其余各项都关; 用例经 can 的 patch 改. */
const context = {
    workspaceID: 1,
    sessionID: 1,
    target: null,
    palette: false,
    workspace: true,
    dialog: false,
    drawer: false,
    textInput: false,
    composer: false,
    feed: false,
    files: false,
    editor: false,
    terminal: false,
    suggestions: false,
};
/** 在指定焦点状态下按 combo 是否触发命令 id; mac 为 false 表示非 macOS 平台. */
const can = (id, combo, patch = {}, mac = true) => canRunShortcut(id, combo, mac, { ...context, ...patch });

test("hints: Mac writes symbols such as ⌘ joined together, Windows writes Ctrl+ chained", () => {
    assert.equal(keysLabel("mod+k", true), "⌘K");
    assert.equal(keysLabel("mod+k", false), "Ctrl+K");
    assert.equal(keysLabel("mod+shift+d", true), "⇧⌘D");
    assert.equal(keysLabel("mod+shift+d", false), "Ctrl+Shift+D");
    assert.equal(keysLabel("mod+enter", false), "Ctrl+Enter");
    assert.equal(keysLabel("mod+,", false), "Ctrl+,");
    assert.equal(keysLabel("mod+k k", false), "Ctrl+K K");
    assert.equal(keysLabel("ctrl+n", true), "⌃N");
});

/** 浏览器留给自己的键, 网页收不到. */
const BROWSER_RESERVED = [
    "mod+w",
    "mod+t",
    "mod+n",
    "mod+q",
    "mod+shift+n",
    "mod+shift+t",
    "mod+shift+w",
    "ctrl+tab",
    "ctrl+shift+tab",
    // 切到第几个标签
    ...["1", "2", "3", "4", "5", "6", "7", "8", "9"].map((n) => `mod+${n}`),
];

/** 两种写法是不是同一下按键: mod 换成平台的物理键, 修饰键排好序再比 (同 keymap.ts 的写法). */
const sameStroke = (a, b, mac) => {
    const canonical = (stroke) => {
        const parts = stroke.split("+");
        const key = parts.pop();
        const mods = parts.map((m) => (m === "mod" ? (mac ? "meta" : "ctrl") : m));
        return [...["ctrl", "alt", "shift", "meta"].filter((m) => mods.includes(m)), key].join("+");
    };
    return canonical(a) === canonical(b);
};

test("no shortcut uses a key the browser keeps for itself (the page never receives it)", () => {
    for (const mac of [true, false]) {
        for (const id of Object.keys(KEYMAP)) {
            for (const key of usableKeys(id, mac)) {
                const first = key.split(" ")[0];
                const taken = BROWSER_RESERVED.find((r) => sameStroke(r, first, mac));
                assert.equal(taken, undefined, `${id}: ${key} is reserved by the browser`);
            }
        }
    }
});

test("Windows: Ctrl is the modifier, ⌘ (the Win key) does not count", () => {
    for (const [id, combo] of [
        ["terminal.toggle", "ctrl+`"],
        ["pane.toggle", "ctrl+\\"],
        ["files.toggle", "ctrl+shift+e"],
        ["palette.toggle", "ctrl+k"],
    ])
        assert.ok(isKeyOf(id, combo, false), `${id} ${combo}`);
    assert.equal(isKeyOf("palette.toggle", "meta+k", false), false);
    assert.equal(isKeyOf("pane.toggle", "meta+\\", false), false);
});

test("the terminal and the side pane toggle with keys the browser leaves free", () => {
    assert.equal(eventCombo(press("`", "Backquote", { ctrlKey: true })), "ctrl+`");
    assert.ok(can("terminal.toggle", "ctrl+`"));
    assert.ok(can("terminal.toggle", "ctrl+`", { terminal: true }));
    assert.equal(keysLabel(usableKeys("pane.toggle", true)[0], true), "⌘\\");
    assert.ok(can("pane.toggle", eventCombo(press("\\", "Backslash", { metaKey: true }))));
    assert.equal(can("pane.toggle", "meta+\\", { workspace: false }), false);
});

test("key notation: Ctrl+digit is read from the physical key, so a French keyboard is recognized without Shift", () => {
    assert.equal(eventCombo(press("1", "Digit1", { ctrlKey: true })), "ctrl+1");
    assert.equal(eventCombo(press("&", "Digit1", { ctrlKey: true })), "ctrl+1");
    assert.equal(eventCombo(press("1", "Digit1", { metaKey: true })), "meta+1");
    assert.equal(eventCombo(press("W", "KeyW", { ctrlKey: true, shiftKey: true })), "ctrl+shift+w");
    assert.equal(eventCombo(press("Control", "ControlLeft", { ctrlKey: true })), null);
});

test("up and down are one primitive: arrows everywhere, and on the Mac ⌃P / ⌃N as another spelling", () => {
    // 同一条命令: 方向键与 Mac 上的 ⌃P / ⌃N 都接, 其余平台的 Ctrl+P / Ctrl+N 是别的命令 (路径跳转, 新建会话)
    for (const [id, arrow, emacs, patch] of [
        ["turn.previous", "arrowup", "ctrl+p", { feed: true }],
        ["turn.next", "arrowdown", "ctrl+n", { feed: true }],
        ["files.previous", "arrowup", "ctrl+p", { files: true }],
        ["files.next", "arrowdown", "ctrl+n", { files: true }],
        ["completion.previous", "arrowup", "ctrl+p", { textInput: true, suggestions: true }],
        ["completion.next", "arrowdown", "ctrl+n", { textInput: true, suggestions: true }],
        ["composer.historyPrevious", "arrowup", "ctrl+p", { composer: true, textInput: true }],
        ["composer.historyNext", "arrowdown", "ctrl+n", { composer: true, textInput: true }],
    ]) {
        assert.ok(can(id, arrow, patch), `${id}: ${arrow} on the Mac`);
        assert.ok(can(id, emacs, patch), `${id}: ${emacs} on the Mac`);
        assert.ok(can(id, arrow, patch, false), `${id}: ${arrow} elsewhere`);
        assert.equal(can(id, emacs, patch, false), false, `${id}: ${emacs} elsewhere`);
    }
    assert.deepEqual(usableKeys("turn.previous", true), ["arrowup", "ctrl+p"]);
    assert.deepEqual(usableKeys("turn.previous", false), ["arrowup"]);
    // 带修饰键的方向键 (扩选) 不另算
    assert.deepEqual(usableKeys("files.extendPrevious", true), ["shift+arrowup"]);
});

test("turn keys belong to the conversation body, not to an input in it", () => {
    assert.ok(can("turn.previous", "arrowup", { feed: true }));
    assert.equal(can("turn.previous", "arrowup", { composer: true, textInput: true }), false);
    assert.equal(can("turn.previous", "arrowup", { feed: true, textInput: true }), false);
    assert.equal(can("turn.previous", "arrowup", { feed: true, dialog: true }), false);
});
test("file tree keys follow VS Code and only act on the tree, not while renaming", () => {
    assert.ok(can("files.rename", "enter", { files: true }));
    assert.ok(can("files.open", "space", { files: true }));
    assert.ok(can("files.delete", "meta+backspace", { files: true }));
    assert.ok(can("files.delete", "delete", { files: true }, false));
    assert.ok(can("files.undo", "meta+z", { files: true }));
    assert.ok(can("files.redo", "shift+meta+z", { files: true }));
    // 改名的输入框里回车是提交, ⌘Z 是输入框自己的撤回
    assert.equal(can("files.rename", "enter", { files: true, textInput: true }), false);
    assert.equal(can("files.undo", "meta+z", { files: true, textInput: true }), false);
    assert.equal(can("files.rename", "enter"), false);
    // 树上的 Esc 取消剪切, 不停会话
    assert.ok(can("files.cancel", "escape", { files: true }));
    assert.equal(can("session.stop", "escape", { files: true }), false);
    assert.equal(eventCombo(press(" ", "Space")), "space");
});
test("focus and modifier rules share one contract", () => {
    assert.ok(can("files.goTo", "shift+meta+g"));
    assert.ok(can("files.goTo", "meta+p"));
    assert.equal(can("files.goTo", "shift+meta+g", { dialog: true }), false);
    assert.equal(can("files.goTo", "shift+meta+g", { workspace: false }), false);
    assert.ok(can("files.goTo", "shift+meta+g", { textInput: true, composer: true }));
    assert.equal(can("composer.queue", "meta+enter"), false);
    assert.ok(can("composer.queue", "meta+enter", { composer: true, textInput: true, suggestions: true }));
    assert.equal(can("composer.queue", "meta+enter", { composer: true, dialog: true }), false);
    assert.equal(can("composer.send", "enter", { composer: true, suggestions: true }), false);
    assert.ok(can("composer.send", "enter", { composer: true, textInput: true }));
    assert.ok(can("completion.next", "arrowdown", { textInput: true, suggestions: true, dialog: true }));
    assert.equal(can("shortcuts.show", "?", { textInput: true }), false);
    assert.equal(can("palette.toggle", "meta+k", { dialog: true }), false);
    assert.ok(can("palette.toggle", "meta+k", { dialog: true, palette: true }));
    assert.equal(can("save", "meta+s", { composer: true, textInput: true }), false);
    assert.ok(can("save", "meta+s", { editor: true, textInput: true }));
    assert.deepEqual(usableKeys("composer.queue", false), ["ctrl+enter"]);
});

test("terminal-specific commands outrank session commands and word deletion avoids shells", () => {
    assert.ok(shortcutPriority("terminal.clear") > shortcutPriority("files.goTo"));
    assert.equal(can("input.deleteWordBackward", "ctrl+backspace", { textInput: true, terminal: true }), false);
    assert.ok(can("input.deleteWordBackward", "ctrl+backspace", { textInput: true, dialog: true }));
});

test("workspace choice and session search use separate shortcuts", () => {
    assert.ok(can("workspace.pick", "meta+/"));
    assert.ok(can("workspace.pick", "meta+/", { workspace: false }));
    assert.ok(can("session.switch", "shift+meta+f"));
    assert.equal(can("session.switch", "meta+/"), false);
});

test("form submit follows the platform modifier on pages and inside dialogs", () => {
    assert.ok(can("form.submit", "meta+enter", { textInput: true }));
    assert.ok(can("form.submit", "meta+enter", { workspace: false }));
    assert.ok(can("form.submit", "ctrl+enter", { textInput: true, dialog: true }, false));
    assert.equal(can("form.submit", "enter", { textInput: true }), false);
    assert.equal(can("form.submit", "meta+enter", { textInput: true, terminal: true }), false);
});

test("find bar, rename box and divider keys come from the table and stay out of the terminal", () => {
    assert.ok(can("search.next", "enter", { textInput: true }));
    assert.ok(can("search.previous", "shift+enter", { textInput: true }));
    assert.equal(can("search.next", "shift+enter", { textInput: true }), false);
    assert.ok(can("input.confirm", "enter", { textInput: true, files: true }));
    assert.ok(can("input.cancel", "escape", { textInput: true, files: true }));
    assert.ok(can("split.left", "arrowleft"));
    assert.equal(can("split.right", "arrowright", { terminal: true }), false);
});

test("⌃- goes back on the Mac and leaves the terminal its undo", () => {
    const back = eventCombo(press("-", "Minus", { ctrlKey: true }));
    assert.equal(back, "ctrl+-");
    assert.ok(can("page.back", back, { workspace: false }));
    assert.ok(can("page.back", back, { textInput: true }));
    assert.equal(can("page.back", back, { terminal: true }), false);
    // 其余平台的 Ctrl+- 是缩小
    assert.equal(can("page.back", back, {}, false), false);
    assert.equal(keysLabel(usableKeys("page.back", true)[0], true), "⌃-");
});

test("Esc returns like the back button, after inputs and overlays have had it", () => {
    assert.ok(can("page.return", "escape", { workspace: false }));
    for (const busy of ["textInput", "dialog", "terminal", "editor", "files"])
        assert.equal(can("page.return", "escape", { [busy]: true }), false, busy);
});

test("Esc folds an open navigation layer first: the page's own Esc routes wait, an open dialog keeps it", () => {
    assert.ok(can("nav.close", "escape", { drawer: true }));
    assert.equal(can("nav.close", "escape"), false, "no layer open");
    assert.equal(can("nav.close", "escape", { drawer: true, dialog: true }), false, "a dialog takes it first");
    for (const id of ["page.return", "session.stop", "selection.exit"]) {
        assert.ok(can(id, "escape", { workspace: id === "session.stop" }), `${id} answers Esc with no layer open`);
        assert.equal(can(id, "escape", { drawer: true }), false, `${id} waits while the layer is open`);
    }
});
