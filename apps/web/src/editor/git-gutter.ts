// CodeMirror Git 改动槽扩展: 实时对比基准行并在行号旁绘制新增/修改/删除标记.
import { Chunk, type DiffConfig } from "@codemirror/merge";
import { type Extension, RangeSet, StateEffect, StateField, Text } from "@codemirror/state";
import { EditorView, GutterMarker, gutter } from "@codemirror/view";

type Kind = "added" | "modified" | "deleted";

class ChangeMarker extends GutterMarker {
    readonly kind: Kind;
    constructor(kind: Kind) {
        super();
        this.kind = kind;
    }
    eq(other: GutterMarker) {
        return other instanceof ChangeMarker && other.kind === this.kind;
    }
    toDOM() {
        const el = document.createElement("div");
        el.className = `cm-git-${this.kind}`;
        return el;
    }
}
const MARKERS: Record<Kind, ChangeMarker> = {
    added: new ChangeMarker("added"),
    modified: new ChangeMarker("modified"),
    deleted: new ChangeMarker("deleted"),
};

export const setGitBase = StateEffect.define<readonly string[] | null>();

/** 限制大差异扫描步数以防阻塞输入. */
const DIFF: DiffConfig = { scanLimit: 500 };

/** 将 diff Chunk 映射为新文档 1-based 行级改动 (纯删除标于上一行, 末尾空行不计). */
export function lineChanges(chunks: readonly Chunk[], a: Text, b: Text): Map<number, Kind> {
    const lines = (doc: Text, from: number, to: number) => {
        if (to <= from) return null;
        const first = doc.lineAt(from).number;
        let last = doc.lineAt(to - 1).number;
        if (last === doc.lines && doc.line(last).length === 0) last--;
        return last >= first ? [first, last] : null;
    };
    const out = new Map<number, Kind>();
    for (const c of chunks) {
        const inA = lines(a, c.fromA, c.toA);
        const inB = lines(b, c.fromB, c.toB);
        if (inB) for (let n = inB[0]; n <= inB[1]; n++) out.set(n, inA ? "modified" : "added");
        else if (inA) {
            const line = Math.max(1, b.lineAt(c.fromB).number - 1);
            if (!out.has(line)) out.set(line, "deleted");
        }
    }
    return out;
}

type Git = { base: Text; chunks: readonly Chunk[]; markers: RangeSet<GutterMarker> };

function withMarkers(base: Text, chunks: readonly Chunk[], doc: Text): Git {
    const changes = [...lineChanges(chunks, base, doc).entries()].sort((x, y) => x[0] - y[0]);
    return {
        base,
        chunks,
        markers: RangeSet.of(changes.map(([line, kind]) => MARKERS[kind].range(doc.line(line).from))),
    };
}

const gitField = StateField.define<Git | null>({
    create: () => null,
    update(value, tr) {
        for (const e of tr.effects)
            if (e.is(setGitBase)) {
                if (!e.value) return null;
                const base = Text.of(e.value.length ? e.value : [""]);
                return withMarkers(base, Chunk.build(base, tr.state.doc, DIFF), tr.state.doc);
            }
        if (!value || !tr.docChanged) return value;
        const chunks = Chunk.updateB(value.chunks, value.base, tr.state.doc, tr.changes, DIFF);
        return withMarkers(value.base, chunks, tr.state.doc);
    },
});

const theme = EditorView.theme({
    ".cm-git-gutter .cm-gutterElement": { padding: "0 3px 0 0" },
    ".cm-git-added, .cm-git-modified, .cm-git-deleted": { width: "3px", height: "100%", position: "relative" },
    ".cm-git-added": { backgroundColor: "var(--color-success)" },
    ".cm-git-modified": { backgroundColor: "var(--color-info)" },
    ".cm-git-deleted::after": {
        content: '""',
        position: "absolute",
        left: "0",
        bottom: "-4px",
        borderTop: "4px solid transparent",
        borderBottom: "4px solid transparent",
        borderLeft: "5px solid var(--color-danger)",
    },
});

export function gitGutter(onOpen: () => void): Extension {
    return [
        gitField,
        gutter({
            class: "cm-git-gutter",
            markers: (view) => view.state.field(gitField)?.markers ?? RangeSet.empty,
            domEventHandlers: {
                mousedown(view, line) {
                    let marked = false;
                    view.state.field(gitField)?.markers.between(line.from, line.from, () => {
                        marked = true;
                    });
                    if (marked) onOpen();
                    return marked;
                },
            },
        }),
        theme,
    ];
}
