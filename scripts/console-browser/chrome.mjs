// Headless Chrome for the console checks, driven over the DevTools pipe.
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

const browser =
    process.env.CHROME_PATH ||
    [
        "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
        "/usr/bin/google-chrome",
        "/usr/bin/chromium",
    ].find(existsSync);
if (!browser) throw Error("no Chrome found: set CHROME_PATH");

export const profile = await mkdtemp(path.join(tmpdir(), "ocellus-console-chrome-"));
export const chrome = spawn(
    browser,
    [
        "--headless",
        "--no-first-run",
        "--remote-debugging-pipe",
        // A page left for another stays in the back/forward cache with its event streams open (the fixture never ends
        // them); a few visits use up the six connections per host and the next page's requests wait forever
        "--disable-features=BackForwardCache",
        // A desktop with a mouse: headless Chrome on a Linux machine without input devices reports (hover: none), and the
        // console's hover styles sit in @media (hover: hover)
        "--blink-settings=primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4",
        // WebGL (the graph canvas) on a machine without a GPU, such as a CI runner, needs the software renderer
        "--enable-unsafe-swiftshader",
        "--user-data-dir=" + profile,
        ...(process.env.CI ? ["--no-sandbox"] : []),
        "about:blank",
    ],
    { stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"] },
);
// A Mac whose display sleeps stops headless Chrome's frames: view transitions and closing animations never finish. Wake the
// display and keep it on until this process exits.
if (process.platform === "darwin")
    for (const args of [
        ["-u", "-t", "1"],
        ["-d", "-w", String(process.pid)],
    ])
        spawn("caffeinate", args, { stdio: "ignore" })
            .on("error", () => {})
            .unref();
let id = 0;
let buffer = "";
const pending = new Map();
export const errors = [];
chrome.stdio[4].on("data", (bytes) => {
    buffer += bytes;
    for (let end; (end = buffer.indexOf("\0")) >= 0;) {
        const m = JSON.parse(buffer.slice(0, end));
        buffer = buffer.slice(end + 1);
        if (m.method === "Runtime.exceptionThrown")
            errors.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text);
        const p = pending.get(m.id);
        if (p) {
            pending.delete(m.id);
            m.error ? p.reject(Error(m.error.message)) : p.resolve(m.result);
        }
    }
});
export const send = (method, params = {}, sessionId) =>
    new Promise((resolve, reject) => {
        pending.set(++id, { resolve, reject });
        chrome.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + "\0");
    });
