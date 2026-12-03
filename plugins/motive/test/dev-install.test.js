import test from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, statSync, utimesSync, appendFileSync, existsSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

test("the plugin build updates the reload signal only when frontend content changes; a CSS-only change also triggers it", (t) => {
    const root = fileURLToPath(new URL("../", import.meta.url));
    const dir = mkdtempSync(path.join(tmpdir(), "motive-dev-install-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const output = path.join(dir, "motive");
    const build = () =>
        execFileSync(process.execPath, ["dev.mjs", "--once", "--out", output], { cwd: root, stdio: "pipe" });
    build();
    const manifest = JSON.parse(readFileSync(path.join(output, "plugin.json"), "utf8"));
    assert.equal(manifest.skills, "skills");
    for (const rel of [
        "schema/template.schema.json",
        "templates/cyber-proactive/template.yaml",
        "skills/contract/SKILL.md",
    ]) {
        assert.equal(existsSync(path.join(output, rel)), true, `bundled ${rel}`);
    }
    const index = path.join(output, "web/dist/index.js"),
        css = path.join(output, "web/dist/index.css");
    const before = new Date("2020-01-01T00:00:00Z");
    utimesSync(index, before, before);
    utimesSync(css, before, before);
    build();
    assert.equal(statSync(index).mtimeMs, +before);
    assert.equal(statSync(css).mtimeMs, +before);
    appendFileSync(css, "\n/* stale CSS fixture */\n");
    build();
    assert(statSync(index).mtimeMs > +before, "CSS 变化刷新前端入口信号");
});
