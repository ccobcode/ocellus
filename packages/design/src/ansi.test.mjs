import assert from "node:assert/strict";
import { test } from "node:test";
import { ansiLines, ansiTokens, stripAnsi } from "./ansi.ts";

const E = "\u001b";

test("the Kali login box is colored, with ESC and with the U+FFFD a context tag leaves of it", () => {
    for (const esc of [E, "\ufffd"])
        assert.deepEqual(
            ansiTokens(`(${esc}[2;37mRun: ${esc}[00m${esc}[1;36mtouch${esc}[00m)`).map(({ content, style }) => [
                content,
                style?.color,
                style?.fontWeight,
            ]),
            [
                ["(", undefined, undefined],
                ["Run: ", "var(--term-white)", undefined],
                ["touch", "var(--term-cyan)", 600],
                [")", undefined, undefined],
            ],
        );
});

test("a color runs across lines, and text on a background takes the paper color", () => {
    assert.deepEqual(
        ansiLines(`${E}[97;41ma\nb${E}[0m\nc`).map((line) => line.map((t) => [t.content, t.style?.color])),
        [[["a", "var(--term-bg)"]], [["b", "var(--term-bg)"]], [["c", undefined]]],
    );
});

test("text without colors keeps its syntax highlighting and is left as it is", () => {
    for (const text of ["=> [2158ms] ok", "([2;37m", "\ufffd[x]", "a\nb"]) {
        assert.equal(stripAnsi(text), text);
        assert.equal(ansiLines(text), null);
    }
    assert.equal(ansiLines(`a${E}[0m`), null);
});
