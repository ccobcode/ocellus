import assert from "node:assert/strict";
import { test } from "node:test";
import { detectJSON, highlighter, MAX_HIGHLIGHT_CHARS } from "./highlight.ts";

const text = (lines) => lines.map((line) => line.map(({ content }) => content).join("")).join("\n");
const colored = (lines) => lines.flat().filter(({ className }) => className);

test("auto-detects complete JSON objects and arrays without treating logs or text as code", () => {
    assert.equal(detectJSON(' \n{"enabled": true}\n'), "json");
    assert.equal(detectJSON('[false, {"id": 5}]'), "json");
    for (const text of ['{"enabled":', 'log: {"enabled": true}', '{"ok": true}\n{"ok": false}', "true", "42"])
        assert.equal(detectJSON(text), undefined);
    assert.equal(detectJSON(JSON.stringify(["a".repeat(MAX_HIGHLIGHT_CHARS)])), undefined);
});

test("JSON highlighting distinguishes keys and value types while preserving the source", async () => {
    const run = await highlighter({ lang: "json" });
    const code = '{\n  "key": "value",\n  "values": [12, true, null]\n}\n';
    const lines = run(code);
    assert.equal(text(lines), code);
    assert.deepEqual(colored(lines), [
        { content: '"key"', className: "text-syn-property" },
        { content: '"value"', className: "text-syn-string" },
        { content: '"values"', className: "text-syn-property" },
        { content: "12", className: "text-syn-number" },
        { content: "true", className: "text-syn-keyword" },
        { content: "null", className: "text-syn-keyword" },
    ]);
});

test("files load their language by name, legacy modes included, and unknown targets stay plain", async () => {
    const run = await highlighter({ file: "docker/sandbox/Dockerfile" });
    const lines = run("FROM alpine:3\n# base\nRUN echo hi");
    assert.equal(text(lines), "FROM alpine:3\n# base\nRUN echo hi");
    assert.deepEqual(
        colored(lines).map(({ content, className }) => [content, className]),
        [
            ["FROM", "text-syn-keyword"],
            ["# base", "text-syn-comment"],
            ["RUN", "text-syn-keyword"],
        ],
    );
    assert.equal(await highlighter({ file: "notes.unknownext" }), null);
    assert.equal(await highlighter({ lang: "nosuchlang" }), null);
    assert.equal((await highlighter({ lang: "json" }))("[1]".padEnd(MAX_HIGHLIGHT_CHARS + 1)), null);
});
