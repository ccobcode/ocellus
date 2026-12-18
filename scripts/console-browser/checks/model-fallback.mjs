// - model fallback: a reply from a model that took over says which model failed and why, naming the provider (two relays list
//   the same model id), and links the failed request; a takeover that failed too says the same above its error. A failing
//   model carries a Failing mark in the session's model menu and in the model priority, where Recover clears it.
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, press, WS, feed, settle, settles }) {
    fixture.modelFaults = true;
    try {
        await open(`${WS}/sessions/1019`);
        await wait(`${feed}?.textContent.includes("from relay b")`, "the reply from the model that took over");
        // Open the folded status groups (the rows' summaries show once their group is open)
        for (let depth = 0; depth < 2; depth++) {
            await evaluate(
                `${feed}.querySelectorAll('button[aria-expanded="false"]').forEach((b)=>{if(!b.textContent.includes("Switched"))b.click()})`,
            );
            await settle();
        }
        const text = await evaluate(`${feed}.innerText`);
        for (const row of [
            "m (Relay A): Out of balance or billing restricted. Switched to m (Relay B)",
            "m (Relay B): Rate limited by the provider. Switched to x (Relay C)",
        ])
            assert.ok(text.includes(row), `the feed says which model failed, why, and which took over: ${row}`);

        // The takeover's row links the request that failed on Relay A
        await evaluate(
            `[...${feed}.querySelectorAll('[aria-expanded="false"]')].find((b)=>b.textContent.includes("Switched to m (Relay B)")).click()`,
        );
        await wait(
            `[...${feed}.querySelectorAll('button')].some((b)=>b.textContent==="View request")`,
            "the takeover's View request",
        );
        await evaluate(`[...${feed}.querySelectorAll('button')].find((b)=>b.textContent==="View request").click()`);
        await wait(
            `[...document.querySelectorAll('[role="dialog"]')].some((d)=>d.textContent.includes("Relay A"))`,
            "the failed request on Relay A",
        );
        await press("Escape", "Escape", 27);
        await settle();

        // The session's model menu marks the failing model
        await evaluate(`document.querySelector('button[aria-label^="Choose a model"]').click()`);
        await wait(`document.querySelectorAll('[cmdk-item]').length===3`, "the model menu");
        assert.deepEqual(
            await evaluate(
                `[...document.querySelectorAll('[cmdk-group]')].map((g)=>[g.querySelector('[cmdk-group-heading]').textContent,[...g.querySelectorAll('[cmdk-item]')].map((i)=>i.textContent.includes("Failing"))])`,
            ),
            [
                ["Relay A", [true]],
                ["Relay B", [false]],
                ["Relay C", [false]],
            ],
            "only Relay A's model is marked failing",
        );
        await press("Escape", "Escape", 27);

        // The model priority marks it too, and Recover clears it
        const priorityRows = () =>
            evaluate(
                `[...document.querySelectorAll('[data-model-priority] [data-list-line-row]')].filter((r)=>r.getClientRects().length>0).map((r)=>r.textContent)`,
            );
        await open("/settings/providers");
        await settles(
            priorityRows,
            ["1Mm·Relay AFailingDefault model", "2Mm·Relay B", "3Xx·Relay C"],
            "the failing model is marked in the model priority",
        );
        writes.length = 0;
        await evaluate(
            `[...document.querySelectorAll('[data-model-priority] button[aria-label="Recover"]')].filter((b)=>b.getClientRects().length>0)[0].click()`,
        );
        await settles(
            priorityRows,
            ["1Mm·Relay ADefault model", "2Mm·Relay B", "3Xx·Relay C"],
            "Recover clears the mark",
        );
        assert.deepEqual(
            writes.map((w) => [w.method, w.path, w.body]),
            [["POST", "/api/v1/agent/providers/1/recover", { model: "m" }]],
            "Recover asks the server to clear that model's fault",
        );
    } finally {
        fixture.modelFaults = false;
    }
}
