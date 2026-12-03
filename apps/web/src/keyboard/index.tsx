import type { Command, KeyBinding } from "@codemirror/view";
import * as React from "react";
import { isMac } from "@/lib/os";
import { cn } from "@ocellus/design";
import {
    canRunShortcut,
    eventCombo,
    KEYMAP,
    keysLabel,
    LINE_KEYS,
    shortcut,
    shortcutPriority,
    type ShortcutContext,
    type ShortcutId,
    usableKeys,
} from "./keymap";
import { shortcutContext } from "./context";

export { KEYMAP, SCOPES, type ShortcutContext, type ShortcutId, scopeLabelKey, shortcutLabelKey } from "./keymap";

/* 快捷键全局派发 (单 window keydown 监听, 后挂载优先, 忽略已处理事件与输入法组字). */

/** 返回 false 表示放行给下一绑定. */
type Handler = (e: KeyboardEvent, context: ShortcutContext) => unknown;

interface Binding {
    id: ShortcutId;
    fn: React.RefObject<Handler>;
    element?: React.RefObject<HTMLElement | null>;
}

const bindings: Binding[] = [];

const LINE_ARROWS = Object.fromEntries(
    Object.entries(LINE_KEYS).map(([arrow, combo]) => [
        combo,
        arrow === "arrowup" ? ["ArrowUp", 38] : ["ArrowDown", 40],
    ]),
) as Record<string, [string, number]>;

/** 标记转发出的方向键, 避免冒泡重入全局派发. */
let relaying = false;

/** Mac 下将未消费的 ⌃P/⌃N 转为方向键派发给非编辑控件 (编辑器与终端原生支持). */
function relayLineKey(e: KeyboardEvent, combo: string) {
    const arrow = LINE_ARROWS[combo];
    const target = e.target;
    if (!arrow || !isMac() || !(target instanceof Element)) return;
    if (target.closest("input,textarea,select,[contenteditable]:not([contenteditable=false]),.cm-editor,.xterm"))
        return;
    const [key, keyCode] = arrow;
    const relay = new KeyboardEvent("keydown", {
        key,
        code: key,
        keyCode,
        bubbles: true,
        cancelable: true,
        composed: true,
    });
    relaying = true;
    try {
        target.dispatchEvent(relay);
    } finally {
        relaying = false;
    }
    if (relay.defaultPrevented) e.preventDefault();
}

function onKeyDown(e: KeyboardEvent) {
    if (relaying || e.defaultPrevented || e.isComposing) return;
    const combo = eventCombo(e);
    if (!combo) return;
    const context = shortcutContext(e.target);
    const mac = isMac();
    for (const b of bindings.toReversed().sort((a, b) => shortcutPriority(b.id) - shortcutPriority(a.id))) {
        if (!canRunShortcut(b.id, combo, mac, context)) continue;
        if (b.element && (!context.target || !b.element.current?.contains(context.target))) continue;
        if (b.fn.current(e, context) === false) continue;
        e.preventDefault();
        return;
    }
    relayLineKey(e, combo);
}

window.addEventListener("keydown", onKeyDown);

export function useShortcut(
    id: ShortcutId | undefined,
    fn: Handler,
    { element }: { element?: React.RefObject<HTMLElement | null> } = {},
) {
    const ref = React.useRef(fn);
    ref.current = fn;
    React.useEffect(() => {
        if (!id) return;
        const b: Binding = { id, fn: ref, element };
        bindings.push(b);
        return () => {
            bindings.splice(bindings.indexOf(b), 1);
        };
    }, [id, element]);
}

export function matchesShortcut(
    e: KeyboardEvent | React.KeyboardEvent,
    id: ShortcutId,
    local: Pick<Partial<ShortcutContext>, "suggestions"> = {},
): boolean {
    const ev = "nativeEvent" in e ? e.nativeEvent : e;
    const combo = ev.isComposing ? null : eventCombo(ev);
    return combo !== null && canRunShortcut(id, combo, isMac(), { ...shortcutContext(ev.target), ...local });
}

/** ⌘↵ 提交表单; 始终 preventDefault 防止 Enter 同步点击当前聚焦按钮. */
export function submitOnShortcut(e: React.KeyboardEvent<HTMLElement>) {
    if (e.defaultPrevented || !matchesShortcut(e, "form.submit")) return;
    e.preventDefault();
    if (e.repeat) return;
    const form = e.currentTarget instanceof HTMLFormElement ? e.currentTarget : e.currentTarget.querySelector("form");
    const button = form?.querySelector<HTMLButtonElement>('button[type="submit"]:not(:disabled)');
    if (form && button) form.requestSubmit(button);
}

export function forwardsShortcut(e: KeyboardEvent): boolean {
    const ids = Object.keys(KEYMAP) as ShortcutId[];
    if (ids.some((id) => shortcut(id).handledLocally && matchesShortcut(e, id))) return false;
    return ids.some((id) => ["global", "workspace", "terminal"].includes(shortcut(id).scope) && matchesShortcut(e, id));
}

type EditorCommand = Command | { run: Command; preventDefault?: boolean };

const toCodemirror = (keys: string) =>
    keys.replace(/[a-z]{2,}/g, (w) => w[0].toUpperCase() + w.slice(1)).replaceAll("+", "-");

/** 将快捷键表转换为 CodeMirror 绑定; preventDefault 控制未执行时是否拦截按键. */
export function codemirrorBindings(commands: Partial<Record<ShortcutId, EditorCommand>>): KeyBinding[] {
    return (Object.entries(commands) as [ShortcutId, EditorCommand][]).flatMap(([id, cmd]) => {
        const { run, preventDefault = false } = typeof cmd === "function" ? { run: cmd } : cmd;
        return usableKeys(id, isMac()).map((k) => ({ key: toCodemirror(k), run, preventDefault }));
    });
}

export const keyLabels = (id: ShortcutId, mac: boolean) => usableKeys(id, mac).map((k) => keysLabel(k, mac));

export function useKeyLabel(id: ShortcutId, { all = false }: { all?: boolean } = {}): string {
    const labels = keyLabels(id, isMac());
    return all ? labels.join(" / ") : (labels[0] ?? "");
}

export function KeyHint({ id, className }: { id: ShortcutId; className?: string }) {
    const label = useKeyLabel(id);
    if (!label) return null;
    return <span className={cn("tabular-nums text-subtle-foreground", className)}>{label}</span>;
}
