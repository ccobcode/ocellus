// An internal session: the composer turns it on and off (a PATCH of internal), and the session's row in the sidebar carries the mark.
// The mock server pushes no live frames, so the page is reopened to read the row as the server now sends it.
import assert from "node:assert/strict";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, WS }) {
    const toggle = `document.querySelector('button[aria-label="Internal session"]')`;
    const mark = `document.querySelector('[data-left-sidebar] [data-session-row] [aria-label="Internal session"]')`;
    const flip = async (on) => {
        await evaluate(`${toggle}.click()`);
        await wait(
            `${toggle}.getAttribute('aria-pressed')==="${on}"`,
            `turning it ${on ? "on" : "off"} presses the toggle`,
        );
        await open(`${WS}/sessions/1011`);
        await wait(
            `${toggle}?.getAttribute('aria-pressed')==="${on}" && ${on ? "!!" : "!"}${mark}`,
            `the row ${on ? "carries" : "drops"} the mark`,
        );
    };
    await open(`${WS}/sessions/1011`);
    await wait(`${toggle}?.getAttribute('aria-pressed')==="false" && !${mark}`, "the composer offers the toggle, off");
    writes.length = 0;
    await flip(true);
    await flip(false);
    assert.deepEqual(
        writes.filter((w) => w.method === "PATCH").map((w) => [w.method, w.path, w.body]),
        [
            ["PATCH", "/api/v1/agent/sessions/1011", { internal: true }],
            ["PATCH", "/api/v1/agent/sessions/1011", { internal: false }],
        ],
        "the toggle patches internal",
    );
}
