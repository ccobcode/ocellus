export type DiffRow = { text: string; className: string };

const HUNK_HEADER = /^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@/;
const BODY: Record<string, string> = { "+": "bg-diff-add", "-": "bg-diff-del", "\\": "text-code-dim" };
const HEAD = "text-code-dim";
const HUNK = "text-syn-function";

/** 将 unified diff 拆分为着色行: 按段头行数界定范围 (截断时末段延至结尾). */
export function diffRows(diff: string, truncated: boolean): DiffRow[] {
    const lines = diff.replace(/\n$/, "").split("\n");
    const tail = truncated ? lines.findLastIndex((line) => HUNK_HEADER.test(line)) : -1;
    let del = 0;
    let add = 0;
    return lines.map((text, i) => {
        const hunk = HUNK_HEADER.exec(text);
        if (hunk) {
            del = i === tail ? Infinity : Number(hunk[1] ?? 1);
            add = i === tail ? Infinity : Number(hunk[2] ?? 1);
            return { text, className: HUNK };
        }
        if (del <= 0 && add <= 0) return { text, className: HEAD };
        const op = text[0] ?? " ";
        if (op === " " || op === "-") del--;
        if (op === " " || op === "+") add--;
        return { text, className: BODY[op] ?? "" };
    });
}
