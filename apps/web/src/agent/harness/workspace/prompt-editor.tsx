import * as React from "react";
import {
    deleteCharBackwardStrict,
    deleteGroupBackward,
    history,
    historyKeymap,
    insertNewline,
    isolateHistory,
    standardKeymap,
} from "@codemirror/commands";
import {
    Annotation,
    Compartment,
    EditorState,
    Prec,
    type Range,
    StateEffect,
    StateField,
    Transaction,
} from "@codemirror/state";
import {
    type Command,
    Decoration,
    type DecorationSet,
    EditorView,
    placeholder as hint,
    keymap,
    WidgetType,
} from "@codemirror/view";
import { codemirrorBindings } from "@/keyboard";
import { fileName, leadingCommand, MENTION, type MentionRef, mentionToken, refOf } from "@/agent/lib/mentions";
import type { PluginChip } from "@/agent/lib/plugin-mentions";
import { cn } from "@ocellus/design";
import { commandChipClass, refChipAtClass, refChipClass, refChipLabelClass } from "./mention-tags";
import { PluginMark, pluginMarkSlotClass } from "./plugin-mention-tag";
import { useT } from "@/i18n";
import { commandChipIconClass, commandIcon } from "./command-icons";

export type PromptChip = { kind: "mention"; ref: MentionRef; label?: string } | { kind: "command"; name: string };

export interface PromptEditorHandle {
    /** 聚焦并将光标移至指定偏移 (默认末尾). */
    focus(caret?: number): void;
    /** 将 [start, end) 替换为标签或文本 (null 为删除) 并记入独立撤销步. */
    replace(start: number, end: number, content: PromptChip | string | null): void;
    /** 无选区且光标位于视觉首行 (up) 或末行 (down), 供历史导航接管上下键. */
    atEdge(dir: "up" | "down"): boolean;
}

interface ChipLook {
    kind: "mention" | "plugin" | "command";
    label: string;
    title: string;
    mark?: string;
}

interface ChipSource {
    commands: ReadonlySet<string>;
    look: (ref: MentionRef | { kind: "command"; name: string }) => ChipLook;
}

function chipSource({
    plugins,
    commands,
    picked,
    markOf,
}: {
    plugins: ReadonlyMap<string, PluginChip>;
    commands: ReadonlySet<string>;
    picked: ReadonlyMap<string, string>;
    markOf: (token: string) => string | undefined;
}): ChipSource {
    return {
        commands,
        look(ref) {
            if (ref.kind === "command") {
                const label = `/${ref.name}`;
                return { kind: "command", label, title: "", mark: markOf(label) };
            }
            if (ref.kind === "file") return { kind: "mention", label: fileName(ref.path), title: ref.path };
            const token = mentionToken(ref);
            const label = plugins.get(token)?.entry?.label ?? picked.get(token) ?? ref.key;
            return { kind: "plugin", label, title: label, mark: markOf(token) };
        },
    };
}

function span(className: string, text: string) {
    const el = document.createElement("span");
    el.className = className;
    el.textContent = text;
    return el;
}

function chipElement(look: ChipLook): HTMLElement {
    if (look.kind === "command") {
        const el = span(commandChipClass, "");
        el.innerHTML = look.mark ?? "";
        el.append(span("min-w-0 truncate", look.label));
        return el;
    }
    const el = span(refChipClass, "");
    el.title = look.title;
    const at = span(refChipAtClass, "@");
    at.setAttribute("aria-hidden", "true");
    if (look.kind === "plugin") {
        const slot = span(pluginMarkSlotClass, "");
        slot.setAttribute("aria-hidden", "true");
        slot.innerHTML = look.mark ?? "";
        el.append(slot);
    }
    el.append(at, span(refChipLabelClass, look.label));
    return el;
}

class ChipWidget extends WidgetType {
    constructor(readonly look: ChipLook) {
        super();
    }
    eq(other: ChipWidget) {
        const a = this.look;
        const b = other.look;
        return a.kind === b.kind && a.label === b.label && a.title === b.title && a.mark === b.mark;
    }
    toDOM() {
        return chipElement(this.look);
    }
    // 交由编辑器处理点击, 光标落至标签最近一侧
    ignoreEvent() {
        return false;
    }
}

/** 仅在开头 /指令 后出现空白时替换为原子标签, 保留输入中逐字编辑能力. */
function chipDecorations(text: string, source: ChipSource): DecorationSet {
    const ranges: Range<Decoration>[] = [];
    const add = (from: number, to: number, look: ChipLook) =>
        ranges.push(Decoration.replace({ widget: new ChipWidget(look) }).range(from, to));
    const command = leadingCommand(text, source.commands);
    const offset = command ? command.length + 1 : 0;
    if (command && /\s/.test(text.charAt(offset))) add(0, offset, source.look({ kind: "command", name: command }));
    for (const m of text.slice(offset).matchAll(MENTION)) {
        const from = offset + (m.index ?? 0);
        add(from, from + m[0].length, source.look(refOf(m)));
    }
    return Decoration.set(ranges);
}

const setChipSource = StateEffect.define<ChipSource>();

const noChips: ChipSource = { commands: new Set(), look: () => ({ kind: "mention", label: "", title: "" }) };

const chipField = StateField.define<{ source: ChipSource; chips: DecorationSet }>({
    create: () => ({ source: noChips, chips: Decoration.none }),
    update(value, tr) {
        let { source } = value;
        let redraw = tr.docChanged;
        for (const e of tr.effects) {
            if (e.is(setChipSource)) {
                source = e.value;
                redraw = true;
            }
        }
        return redraw ? { source, chips: chipDecorations(tr.state.doc.toString(), source) } : value;
    },
    provide: (f) => [
        EditorView.decorations.from(f, (v) => v.chips),
        EditorView.atomicRanges.of((view) => view.state.field(f).chips),
    ],
});

function outsideChip(state: EditorState, pos: number): number {
    let at = Math.max(0, Math.min(pos, state.doc.length));
    state.field(chipField).chips.between(at, at, (from, to) => {
        if (from < at && at < to) at = from;
    });
    return at;
}

/** 标记外部同步写入, updateListener 跳过 onChange 回调以防回环. */
const external = Annotation.define<boolean>();

const settings = new Compartment();
const settingsOf = (readOnly: boolean, placeholder: string, label: string) => [
    EditorState.readOnly.of(readOnly),
    EditorView.editable.of(!readOnly),
    hint(placeholder),
    EditorView.contentAttributes.of({ "aria-label": label }),
];

const newline: Command = (view) => !view.state.readOnly && insertNewline(view);

/** 发送与排队交由外层 onKeyDown 决定, 退格按单字符删除. */
const promptKeymap = () =>
    keymap.of([
        ...codemirrorBindings({
            "composer.newline": newline,
            "composer.send": () => true,
            "composer.queue": () => true,
            "input.deleteWordBackward": deleteGroupBackward,
        }),
        { key: "Backspace", run: deleteCharBackwardStrict, shift: deleteCharBackwardStrict, preventDefault: true },
        ...standardKeymap.filter((b) => b.key !== "Enter"),
        ...historyKeymap,
    ]);

const promptTheme = EditorView.theme({
    "&.cm-focused": { outline: "none" },
    ".cm-scroller": { fontFamily: "inherit", lineHeight: "inherit" },
    // 防止不折行的占位提示撑宽容器
    ".cm-content": { padding: "0", minWidth: "0", caretColor: "inherit" },
    ".cm-line": { padding: "0" },
    ".cm-placeholder": {
        maxWidth: "100%",
        overflow: "hidden",
        textOverflow: "ellipsis",
        whiteSpace: "nowrap",
        color: "var(--color-subtle-foreground)",
    },
});

/** 基于 CodeMirror 的提示词编辑区: 原文即文档, 引用与开头指令渲染为原子标签. */
export function PromptEditor({
    ref,
    text,
    readOnly,
    placeholder,
    plugins,
    commands,
    className,
    onChange,
    onCaret,
    onKeyDown,
    onPasteFiles,
}: {
    ref?: React.Ref<PromptEditorHandle>;
    text: string;
    readOnly: boolean;
    placeholder: string;
    plugins: ReadonlyMap<string, PluginChip>;
    commands: ReadonlySet<string>;
    className?: string;
    onChange: (text: string, caret: number) => void;
    onCaret: (caret: number) => void;
    /** 优先于编辑器键位调用 (组字与只读时跳过); preventDefault 即拦截. */
    onKeyDown: (e: KeyboardEvent) => void;
    onPasteFiles: (files: File[]) => void;
}) {
    const t = useT();
    const label = t("composer.message");
    const host = React.useRef<HTMLDivElement>(null);
    const view = React.useRef<EditorView | null>(null);
    const latest = React.useRef({ text, readOnly, placeholder, label, plugins, commands, t });
    latest.current = { text, readOnly, placeholder, label, plugins, commands, t };
    const handlers = React.useRef({ onChange, onCaret, onKeyDown, onPasteFiles });
    handlers.current = { onChange, onCaret, onKeyDown, onPasteFiles };
    // 缓存从补全选中的插件标签名, 在远端条目返回前占位
    const picked = React.useRef(new Map<string, string>());
    // 隐藏容器由 React 渲染图标与插件 Mark, 供 CodeMirror Widget 复制 HTML
    const palette = React.useRef<HTMLSpanElement>(null);
    const markOf = React.useCallback((token: string) => {
        for (const el of palette.current?.children ?? []) {
            if (el instanceof HTMLElement && el.dataset.mark === token) return el.innerHTML;
        }
        return undefined;
    }, []);

    React.useLayoutEffect(() => {
        const parent = host.current;
        if (!parent) return;
        const { text, readOnly, placeholder, label } = latest.current;
        const source = chipSource({ ...latest.current, picked: picked.current, markOf });
        const created = new EditorView({
            parent,
            state: EditorState.create({
                doc: text,
                extensions: [
                    history(),
                    EditorView.lineWrapping,
                    promptTheme,
                    promptKeymap(),
                    chipField.init((state) => ({ source, chips: chipDecorations(state.doc.toString(), source) })),
                    settings.of(settingsOf(readOnly, placeholder, label)),
                    EditorView.contentAttributes.of({ "data-keyboard-scope": "composer", tabindex: "0" }),
                    Prec.highest(
                        EditorView.domEventHandlers({
                            keydown(event, v) {
                                if (event.isComposing || v.composing || v.state.readOnly) return false;
                                handlers.current.onKeyDown(event);
                                return event.defaultPrevented;
                            },
                            paste(event, v) {
                                if (v.state.readOnly) return true;
                                const files = Array.from(event.clipboardData?.files ?? []);
                                if (files.length === 0) return false;
                                handlers.current.onPasteFiles(files);
                                return true;
                            },
                            // 拦截文件拖放交由外层上传附件, 文本拖放保留默认插入
                            drop: (event) => (event.dataTransfer?.files.length ?? 0) > 0,
                        }),
                    ),
                    EditorView.updateListener.of((u) => {
                        const at = u.state.selection.main.to;
                        if (u.docChanged && !u.transactions.some((tr) => tr.annotation(external)))
                            handlers.current.onChange(u.state.doc.toString(), at);
                        else if (u.selectionSet) handlers.current.onCaret(at);
                    }),
                ],
            }),
        });
        view.current = created;
        return () => {
            created.destroy();
            if (view.current === created) view.current = null;
        };
    }, [markOf]);

    React.useLayoutEffect(() => {
        view.current?.dispatch({ effects: settings.reconfigure(settingsOf(readOnly, placeholder, label)) });
    }, [readOnly, placeholder, label]);

    // 外部重置 text 时整段替换并跳过撤销栈与 onChange
    React.useLayoutEffect(() => {
        const v = view.current;
        if (!v || v.state.doc.toString() === text) return;
        v.dispatch({
            changes: { from: 0, to: v.state.doc.length, insert: text },
            selection: { anchor: text.length },
            annotations: [external.of(true), Transaction.addToHistory.of(false)],
        });
    }, [text]);

    React.useLayoutEffect(() => {
        const source = chipSource({ plugins, commands, picked: picked.current, markOf });
        view.current?.dispatch({ effects: setChipSource.of(source) });
    }, [plugins, commands, markOf]);

    // 监听隐藏样板区变化以在插件 Mark 异步更新后重绘标签
    React.useEffect(() => {
        const el = palette.current;
        if (!el) return;
        const observer = new MutationObserver(() => {
            const v = view.current;
            v?.dispatch({ effects: setChipSource.of(v.state.field(chipField).source) });
        });
        observer.observe(el, { subtree: true, childList: true, characterData: true, attributes: true });
        return () => observer.disconnect();
    }, []);

    React.useImperativeHandle(
        ref,
        () => ({
            focus(caret) {
                const v = view.current;
                if (!v) return;
                v.focus();
                v.dispatch({
                    selection: { anchor: outsideChip(v.state, caret ?? v.state.doc.length) },
                    scrollIntoView: true,
                });
            },
            replace(start, end, content) {
                const v = view.current;
                if (!v) return;
                let insert = "";
                if (typeof content === "string") insert = content;
                else if (content?.kind === "command") insert = `/${content.name} `;
                else if (content) {
                    const token = mentionToken(content.ref);
                    if (content.label) picked.current.set(token, content.label);
                    insert = `${token} `;
                }
                v.focus();
                v.dispatch({
                    changes: { from: start, to: end, insert },
                    selection: { anchor: start + insert.length },
                    scrollIntoView: true,
                    userEvent: "input",
                    annotations: isolateHistory.of("full"),
                });
            },
            atEdge(dir) {
                const v = view.current;
                if (!v) return true;
                const sel = v.state.selection.main;
                if (!sel.empty) return false;
                const here = v.coordsAtPos(sel.head);
                const edge = v.coordsAtPos(dir === "up" ? 0 : v.state.doc.length);
                if (!here || !edge) return true;
                return dir === "up" ? here.top <= edge.top + 1 : here.bottom >= edge.bottom - 1;
            },
        }),
        [],
    );

    return (
        <>
            {/* biome-ignore lint/a11y/noStaticElementInteractions: 外框是滚动区, 内边距与最小高度里的留白点下去同点在字上, 光标放进里面的编辑区 (role=textbox) 最近的位置 */}
            <div
                ref={host}
                onMouseDown={(e) => {
                    const v = view.current;
                    const box = e.currentTarget;
                    if (!v || readOnly || e.button !== 0 || v.contentDOM.contains(e.target as Node)) return;
                    if (e.clientX >= box.getBoundingClientRect().left + box.clientLeft + box.clientWidth) return; // 滚动条
                    e.preventDefault();
                    v.focus();
                    v.dispatch({
                        selection: { anchor: v.posAtCoords({ x: e.clientX, y: e.clientY }, false) },
                        userEvent: "select.pointer",
                    });
                }}
                // 无选区时拦截复制与剪切, 抑制 CodeMirror 整行复制默认行为
                onCopyCapture={(e) => {
                    if (view.current?.state.selection.main.empty) e.stopPropagation();
                }}
                onCutCapture={(e) => {
                    if (view.current?.state.selection.main.empty) e.stopPropagation();
                }}
                className={cn("min-w-0 max-w-full overflow-x-hidden", !readOnly && "cursor-text", className)}
            />
            <span ref={palette} hidden>
                {[...commands].map((name) => {
                    const Icon = commandIcon(name);
                    return (
                        <span key={`/${name}`} data-mark={`/${name}`}>
                            <Icon aria-hidden className={commandChipIconClass} />
                        </span>
                    );
                })}
                {[...plugins].map(([token, p]) => (
                    <span key={token} data-mark={token}>
                        <PluginMark kind={p.kind} entryKey={p.key} entry={p.entry} />
                    </span>
                ))}
            </span>
        </>
    );
}
