// - layout under stress: with very long lines and wide code everywhere and every collapsible expanded, nothing overflows
//   horizontally, expanding never widens the content around it (the text column of the user's message keeps its width)
//   and opening a row never moves its own header;
// - a ledger part (recorded for the runtime, never sent to the model) draws no row;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";

export default async function ({ evaluate, wait, open, WS, overflow }) {
    // Layout under stress: expand every collapsible in the timeline; the bubble keeps its width and nothing overflows
    await open(`${WS}/sessions/1011`);
    await wait(
        `[...document.querySelectorAll("[data-feed-scroll] *")].some((e)=>e.childElementCount===0&&e.textContent==="ok")`,
        "the timeline with the stress messages",
    );
    const bubbleWidth = `(()=>{const e=[...document.querySelectorAll("[data-feed-scroll] *")].find((e)=>e.childElementCount===0&&e.textContent==="ok");return Math.round(e.closest('[class*="group/row"]').firstElementChild.getBoundingClientRect().width)})()`;
    const narrow = await evaluate(bubbleWidth);
    // Every header that opens keeps its own geometry: its height and where each of its parts sits must not move
    const heads = `[...document.querySelectorAll('[data-feed-scroll] button[aria-expanded="false"]:not([aria-haspopup])')]`;
    const layoutOf = `(b)=>{const r=b.getBoundingClientRect();return [Math.round(r.height*2)/2,...[...b.children].map((c)=>Math.round((c.getBoundingClientRect().top-r.top)*2)/2)].join(",")}`;
    await evaluate(`(window.__heads=[],0)`);
    for (let i = 0; i < 5; i++) {
        const opened = await evaluate(
            `(()=>{const c=${heads};c.forEach((b)=>window.__heads.push([b,(${layoutOf})(b)]));c.forEach((b)=>b.click());return c.length})()`,
        );
        if (!opened) break;
        await sleep(300);
    }
    assert.equal(
        await evaluate(
            `document.querySelectorAll('[data-feed-scroll] button[aria-expanded="false"]:not([aria-haspopup])').length`,
        ),
        0,
        "every collapsible expands",
    );
    const moved = await evaluate(
        `window.__heads.filter(([b,before])=>(${layoutOf})(b)!==before).map(([b,before])=>b.textContent.slice(0,40)+" "+before+" -> "+(${layoutOf})(b))`,
    );
    assert.deepEqual(moved, [], "opening a row must not move its header: the header keeps every part where it was");
    assert.equal(
        await evaluate(bubbleWidth),
        narrow,
        "expanding anything must not widen the text column of the user's message",
    );
    const shown = await evaluate(
        `[...new Set([...document.querySelectorAll("[data-feed-scroll] [data-category]")].map((e)=>e.dataset.category))].sort().join(",")`,
    );
    assert.equal(shown, "chain,developer,group,reply,tool,user", "every kind of row in the timeline renders");
    assert.ok(
        !(await evaluate(
            `[...document.querySelectorAll("[data-feed-scroll] *")].some((e)=>e.childElementCount===0&&e.textContent==="tools")`,
        )),
        "a ledger part (recorded only, never sent to the model) draws no row",
    );
    const spill = await evaluate(overflow);
    assert.ok(
        spill.feed <= 1 && spill.page <= 1,
        `nothing may overflow horizontally once everything is expanded: ${JSON.stringify(spill)}`,
    );
}
