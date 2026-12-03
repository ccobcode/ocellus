// CodeMirror 代码编辑框: 按文件名按需加载语言包, JSON 启用语法校验.
import { useEffect, useRef, useState } from "react";
import type { Options } from "prettier";
import { ClipboardPaste, Copy, Scissors, Search, SquareDashedText, WandSparkles } from "lucide-react";
import { toast } from "sonner";
import { basicSetup } from "codemirror";
import { Compartment, EditorState, Prec, StateEffect, Transaction } from "@codemirror/state";
import { EditorView, keymap, placeholder as hint } from "@codemirror/view";
import {
    deleteGroupBackward,
    deleteGroupForward,
    deleteToLineEnd,
    indentWithTab,
    selectAll,
} from "@codemirror/commands";
import { openSearchPanel, search, selectNextOccurrence } from "@codemirror/search";
import { searchPanel } from "./editor-search";
import { moveCompletionSelection } from "@codemirror/autocomplete";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { jsonParseLinter } from "@codemirror/lang-json";
import { linter, lintGutter } from "@codemirror/lint";
import { tags as t } from "@lezer/highlight";
import {
    ContextMenu,
    ContextMenuContent,
    ContextMenuItem,
    ContextMenuSeparator,
    ContextMenuTrigger,
} from "@ocellus/design";
import { useT } from "@/i18n";
import { codemirrorBindings, KeyHint } from "@/keyboard";
import { languageOfFile } from "@/lib/languages";
import { cn } from "@ocellus/design";
import { canFormat, formatText } from "./format";
import { gitGutter, setGitBase } from "./git-gutter";

// 绑定 --code-* 与界面主题变量, 随主题即时生效.
const editorTheme = EditorView.theme({
    "&": {
        height: "100%",
        fontSize: "var(--text-code)",
        backgroundColor: "var(--code-pane)",
        color: "var(--code-ink)",
    },
    "&.cm-focused": { outline: "none" },
    ".cm-scroller": {
        fontFamily: "var(--font-mono)",
        lineHeight: "var(--text-code--line-height)",
    },
    ".cm-gutters": { backgroundColor: "var(--code-gutter)", border: "none", color: "var(--code-dim)" },
    ".cm-activeLine": { backgroundColor: "color-mix(in oklab, var(--code-ink) 5%, transparent)" },
    ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--code-ink)" },
    ".cm-cursor": { borderLeftColor: "var(--code-ink)" },
    "&.cm-focused .cm-selectionBackground, .cm-selectionBackground": {
        backgroundColor: "color-mix(in oklab, var(--accent) 22%, transparent)",
    },
    ".cm-panels": { backgroundColor: "var(--bg)", color: "var(--fg)" },
    ".cm-panels-top": { borderBottom: "none" },
    ".cm-searchMatch": { backgroundColor: "color-mix(in oklab, #f5c518 30%, transparent)", outline: "none" },
    ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "color-mix(in oklab, #f59e0b 60%, transparent)" },
    ".cm-selectionMatch": {
        backgroundColor: "color-mix(in oklab, var(--accent) 12%, transparent)",
    },
    ".cm-tooltip": {
        backgroundColor: "var(--bg-subtle)",
        color: "var(--fg)",
        border: "1px solid var(--border)",
        borderRadius: "var(--radius-md)",
        overflow: "hidden",
    },
    ".cm-tooltip-autocomplete ul": { fontFamily: "var(--font-mono)", fontSize: "var(--text-code)" },
    ".cm-tooltip-autocomplete ul li": { padding: "1px 8px", lineHeight: "20px" },
    ".cm-tooltip-autocomplete ul li[aria-selected]": {
        backgroundColor: "var(--accent-subtle)",
        color: "var(--fg)",
    },
    ".cm-completionDetail": { color: "var(--fg-subtle)" },
    ".cm-completionMatchedText": {
        textDecoration: "none",
        fontWeight: "var(--font-weight-bold)",
        color: "var(--syn-function, var(--fg))",
    },
    "&.cm-focused .cm-matchingBracket": {
        backgroundColor: "color-mix(in oklab, var(--code-ink) 12%, transparent)",
        outline: "none",
    },
    "&.cm-focused .cm-nonmatchingBracket": {
        backgroundColor: "color-mix(in oklab, var(--danger) 25%, transparent)",
    },
    ".cm-foldPlaceholder": {
        backgroundColor: "var(--bg-muted)",
        border: "none",
        color: "var(--fg-subtle)",
        padding: "0 4px",
        borderRadius: "var(--radius-xs)",
    },
});

const ideEditing = (format: () => boolean) => [
    search({ top: true, createPanel: searchPanel }),
    Prec.high(
        keymap.of(
            codemirrorBindings({
                "editor.find": { run: openSearchPanel, preventDefault: true },
                "editor.format": { run: format, preventDefault: true },
                "editor.selectNext": { run: selectNextOccurrence, preventDefault: true },
                "editor.completionNext": moveCompletionSelection(true),
                "editor.completionPrev": moveCompletionSelection(false),
                "editor.deleteToLineEnd": deleteToLineEnd,
                "editor.deleteWordBackward": deleteGroupBackward,
                "editor.deleteWordForward": deleteGroupForward,
            }),
        ),
    ),
];

const syn = (name: string) => `var(--syn-${name})`;

const style = HighlightStyle.define([
    { tag: t.meta, color: syn("meta") },
    { tag: t.link, textDecoration: "underline", color: syn("link") },
    { tag: t.heading, textDecoration: "underline", fontWeight: "var(--font-weight-medium)", color: syn("heading") },
    { tag: t.emphasis, fontStyle: "italic" },
    { tag: t.strong, fontWeight: "var(--font-weight-bold)" },
    { tag: t.strikethrough, textDecoration: "line-through" },
    { tag: [t.keyword, t.self], color: syn("keyword") },
    { tag: [t.atom, t.bool, t.null, t.url, t.contentSeparator, t.labelName], color: syn("atom") },
    { tag: t.literal, color: syn("number") },
    { tag: [t.string, t.attributeValue], color: syn("string") },
    { tag: [t.regexp, t.escape, t.special(t.string)], color: syn("regexp") },
    { tag: t.definition(t.variableName), color: syn("definition") },
    { tag: t.local(t.variableName), color: syn("local") },
    {
        tag: [t.function(t.variableName), t.function(t.propertyName), t.function(t.definition(t.variableName))],
        color: syn("function"),
    },
    { tag: [t.typeName, t.namespace], color: syn("type") },
    { tag: t.className, color: syn("class") },
    { tag: [t.special(t.variableName), t.macroName], color: syn("macro") },
    { tag: t.variableName, color: syn("local") },
    { tag: t.operator, color: syn("keyword") },
    { tag: t.propertyName, color: syn("property") },
    { tag: t.comment, color: syn("comment") },
    { tag: t.tagName, color: syn("tag") },
    { tag: t.attributeName, color: syn("attribute") },
    { tag: t.inserted, color: syn("inserted") },
    { tag: t.deleted, color: syn("deleted") },
    { tag: t.invalid, color: syn("invalid") },
]);

export const highlighting = () => syntaxHighlighting(style);

function loadLanguage(view: EditorView, lang: Compartment, path: string) {
    languageOfFile(path)
        ?.load()
        .then((l) => view.dom.isConnected && view.dispatch({ effects: lang.reconfigure(l) }))
        .catch((err) => console.error("[code-field] failed to load the language", path, err));
}

const isJson = (path: string) => /\.json$/i.test(path);

const jsonLint = () => [linter(jsonParseLinter()), lintGutter()];

const menuKey = "ml-auto pl-4 text-xs";

/** 受控 CodeMirror 编辑器: path 变化时重建实例, diffBase 驱动行级 Git 改动槽. */
export default function CodeField({
    path,
    value,
    onChange,
    placeholder,
    formatOptions,
    diffBase = null,
    onDiffClick,
    className,
}: {
    path: string;
    value: string;
    onChange: (text: string) => void;
    placeholder?: string;
    formatOptions?: () => Promise<Options>;
    diffBase?: readonly string[] | null;
    onDiffClick?: () => void;
    className?: string;
}) {
    const t = useT();
    const host = useRef<HTMLDivElement>(null);
    const view = useRef<EditorView | null>(null);
    const cb = useRef({ onChange, onDiffClick });
    cb.current = { onChange, onDiffClick };
    const syncing = useRef(false);
    const formattable = canFormat(path);

    const format = async () => {
        const v = view.current;
        if (!v || !formattable) return;
        const text = v.state.doc.toString();
        try {
            const options = (await formatOptions?.()) ?? {};
            const r = await formatText(path, text, v.state.selection.main.head, options);
            if (r.formatted === text) {
                toast.success(t("editor.formatUnchanged"));
                return;
            }
            if (v.state.doc.toString() !== text) return; // 格式化异步期间文档有变动则放弃结果.
            const top = v.scrollDOM.scrollTop;
            v.dispatch({
                changes: { from: 0, to: v.state.doc.length, insert: r.formatted },
                selection: { anchor: Math.min(Math.max(r.cursorOffset, 0), r.formatted.length) },
            });
            v.scrollDOM.scrollTop = top;
        } catch (err) {
            toast.error(t("editor.formatFailed", { error: (err as Error).message.split("\n")[0] }));
        }
    };
    const formatRef = useRef(format);
    formatRef.current = format;

    const [selected, setSelected] = useState(false);
    const selection = () => {
        const v = view.current;
        return v ? v.state.sliceDoc(v.state.selection.main.from, v.state.selection.main.to) : "";
    };
    const clipboard = async (run: (v: EditorView) => Promise<void>) => {
        const v = view.current;
        if (!v) return;
        try {
            await run(v);
        } catch (err) {
            toast.error(t("editor.clipboardFailed", { error: (err as Error).message }));
        }
        v.focus();
    };
    const saved = useRef<{ path: string; state: EditorState; top: number; left: number } | null>(null);

    // path 为重建键; value 外部同步由下方 effect 处理.
    // biome-ignore lint/correctness/useExhaustiveDependencies: 见上
    useEffect(() => {
        if (!host.current) return;
        const lang = new Compartment();
        const extensions = [
            basicSetup,
            ideEditing(() => {
                void formatRef.current();
                return true;
            }),
            keymap.of([indentWithTab]),
            editorTheme,
            highlighting(),
            lang.of([]),
            isJson(path) ? jsonLint() : [],
            gitGutter(() => cb.current.onDiffClick?.()),
            placeholder ? hint(placeholder) : [],
            EditorView.updateListener.of((u) => {
                if (u.docChanged && !syncing.current) cb.current.onChange(u.state.doc.toString());
            }),
        ];
        const previous = saved.current?.path === path ? saved.current : null;
        const state = previous
            ? previous.state.update({ effects: StateEffect.reconfigure.of(extensions) }).state
            : EditorState.create({ doc: value, extensions });
        const created = new EditorView({ parent: host.current, state });
        if (previous) {
            created.scrollDOM.scrollTop = previous.top;
            created.scrollDOM.scrollLeft = previous.left;
        }
        view.current = created;
        loadLanguage(created, lang, path);
        return () => {
            saved.current = {
                path,
                state: created.state,
                top: created.scrollDOM.scrollTop,
                left: created.scrollDOM.scrollLeft,
            };
            created.destroy();
            if (view.current === created) view.current = null;
        };
    }, [path]);

    useEffect(() => {
        const v = view.current;
        if (!v || v.state.doc.toString() === value) return;
        syncing.current = true;
        // 首次异步填充文档内容不写入撤销历史, 防止 ⌘Z 清空文件.
        v.dispatch({
            changes: { from: 0, to: v.state.doc.length, insert: value },
            annotations: v.state.doc.length ? [] : Transaction.addToHistory.of(false),
        });
        syncing.current = false;
    }, [value]);

    // biome-ignore lint/correctness/useExhaustiveDependencies: 换了文件 (重建了编辑器) 也要重新给基准
    useEffect(() => {
        view.current?.dispatch({ effects: setGitBase.of(diffBase) });
    }, [diffBase, path]);

    return (
        <ContextMenu modal={false} onOpenChange={(open) => open && setSelected(selection() !== "")}>
            <ContextMenuTrigger asChild>
                <div ref={host} className={cn("min-h-0 overflow-hidden", className)} />
            </ContextMenuTrigger>
            <ContextMenuContent className="w-max min-w-52" onCloseAutoFocus={(e) => e.preventDefault()}>
                <ContextMenuItem
                    disabled={!selected}
                    onSelect={() =>
                        void clipboard(async (v) => {
                            await navigator.clipboard.writeText(selection());
                            v.dispatch(v.state.replaceSelection(""));
                        })
                    }
                >
                    <Scissors className="size-3.5" /> {t("editor.cut")}
                    <KeyHint id="editor.cut" className={menuKey} />
                </ContextMenuItem>
                <ContextMenuItem
                    disabled={!selected}
                    onSelect={() => void clipboard(() => navigator.clipboard.writeText(selection()))}
                >
                    <Copy className="size-3.5" /> {t("editor.copy")}
                    <KeyHint id="editor.copy" className={menuKey} />
                </ContextMenuItem>
                <ContextMenuItem
                    onSelect={() =>
                        void clipboard(async (v) => {
                            const text = await navigator.clipboard.readText();
                            v.dispatch(v.state.replaceSelection(text));
                        })
                    }
                >
                    <ClipboardPaste className="size-3.5" /> {t("editor.paste")}
                    <KeyHint id="editor.paste" className={menuKey} />
                </ContextMenuItem>
                <ContextMenuItem
                    onSelect={() => {
                        if (view.current && selectAll(view.current)) view.current.focus();
                    }}
                >
                    <SquareDashedText className="size-3.5" /> {t("editor.selectAll")}
                    <KeyHint id="editor.selectAll" className={menuKey} />
                </ContextMenuItem>
                <ContextMenuSeparator />
                <ContextMenuItem onSelect={() => view.current && openSearchPanel(view.current)}>
                    <Search className="size-3.5" /> {t("editor.findInFile")}
                    <KeyHint id="editor.find" className={menuKey} />
                </ContextMenuItem>
                {formattable ? (
                    <ContextMenuItem
                        onSelect={() => {
                            view.current?.focus();
                            void format();
                        }}
                    >
                        <WandSparkles className="size-3.5" /> {t("editor.formatDocument")}
                        <KeyHint id="editor.format" className={menuKey} />
                    </ContextMenuItem>
                ) : null}
            </ContextMenuContent>
        </ContextMenu>
    );
}
