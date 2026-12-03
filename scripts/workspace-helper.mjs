// Builds the in-container helper (apps/server/cmd/ocellus-workspace) that runs a sandboxed workspace's file operations and web fetches,
// for linux/amd64 and linux/arm64, gzipped into apps/server/runtime/internal/editor/sandbox/helper/ where the server embeds it.
// An architecture whose output is newer than every Go source the helper is built from is left as it is.
// Run: node scripts/workspace-helper.mjs (make workspace-helper; make dev and make release run it first).
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../apps/server");
const OUT = path.join(ROOT, "runtime/internal/editor/sandbox/helper");
const PKG = "./cmd/ocellus-workspace";

// The newest modification time among the helper's own Go sources (packages of this module it depends on) and go.mod/go.sum.
const dirs = execFileSync("go", ["list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}{{end}}", PKG], {
    cwd: ROOT,
    encoding: "utf8",
})
    .split("\n")
    .filter((dir) => dir && dir.startsWith(ROOT + path.sep));
let newest = Math.max(statSync(path.join(ROOT, "go.mod")).mtimeMs, statSync(path.join(ROOT, "go.sum")).mtimeMs);
for (const dir of dirs)
    for (const name of readdirSync(dir))
        if (name.endsWith(".go") && !name.endsWith("_test.go"))
            newest = Math.max(newest, statSync(path.join(dir, name)).mtimeMs);

const tmp = mkdtempSync(path.join(os.tmpdir(), "ocellus-workspace-"));
try {
    for (const arch of ["amd64", "arm64"]) {
        const out = path.join(OUT, `ocellus-workspace-linux-${arch}.gz`);
        if (existsSync(out) && statSync(out).mtimeMs >= newest) continue;
        const bin = path.join(tmp, arch);
        execFileSync("go", ["build", "-trimpath", "-ldflags=-s -w", "-o", bin, PKG], {
            cwd: ROOT,
            stdio: "inherit",
            env: { ...process.env, CGO_ENABLED: "0", GOOS: "linux", GOARCH: arch },
        });
        writeFileSync(out, gzipSync(readFileSync(bin), { level: 9 }));
        console.log(`[*] built ${path.relative(ROOT, out)}`);
    }
} finally {
    rmSync(tmp, { recursive: true, force: true });
}
