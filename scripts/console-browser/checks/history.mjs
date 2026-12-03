// - history in pieces: the rail jumps straight to an unloaded turn, holes show a loading row and fill (bottom up, or from the
//   top when in view) without moving what is read, and a reconnect reads the latest page instead of replaying;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { history, historyMessages, historyTurn } from "../fixtures/runtime.mjs";

export default async function ({ evaluate, wait, open, contentTabs, WS, feed, settle }) {
    // History is read in pieces by cursor. The rail jumps straight to an unloaded turn (one page after it, not every page in
    // between); the hole between that piece and the latest one shows a loading row and fills from the bottom up while the
    // turn stays where it was put. A hole scrolled into view fills from its top, the row above it holding still. A reconnect
    // reads the latest page again and streams after it instead of replaying from where it left off; its hole fills the same way.
    await open(`${WS}/sessions/1017`);
    const seqRow = (seq) => `${feed}?.querySelector('[data-seq="${seq}"]')`;
    const hole = `!!${feed}?.querySelector('[data-gap]')`;
    const rowTop = (seq) =>
        evaluate(
            `(()=>{const e=${feed};const r=e.querySelector('[data-seq="${seq}"]');return r?Math.round(r.getBoundingClientRect().top-e.getBoundingClientRect().top):null})()`,
        );
    const rowsFrom = (lo, hi) =>
        evaluate(
            `(()=>{const e=${feed};for(let s=${lo};s<=${hi};s++)if(!e.querySelector('[data-seq="'+s+'"]'))return s;return true})()`,
        );
    // Samples a row's place until the hole closes: the most it moved
    const driftUntilFilled = async (seq, at) => {
        let drift = 0;
        for (let i = 0; i < 300 && (await evaluate(hole)); i++) {
            drift = Math.max(drift, Math.abs((await rowTop(seq)) - at));
            await sleep(50);
        }
        assert.ok(!(await evaluate(hole)), "the hole fills");
        return drift;
    };
    await wait(`!!${seqRow(158)}`, "the latest page of the long session");
    assert.ok(!(await evaluate(`!!${seqRow(150)}`)), "opening reads the latest three rounds only");
    history.delay = 150;
    let asked = history.asked.length;
    await evaluate(`document.querySelector('[data-turn-target="20"]').click()`);
    await wait(`!!${seqRow(20)}`, "the turn the rail jumps to");
    assert.equal(
        history.asked[asked],
        "?after=19&rounds=3",
        `the rail reads the page after the turn: ${JSON.stringify(history.asked.slice(asked))}`,
    );
    await wait(hole, "the loading row of the hole");
    await settle();
    const pinned = await rowTop(20);
    assert.ok(Math.abs(pinned - 64) <= 3, `the turn sits at the top of the view: ${pinned}`);
    assert.ok((await driftUntilFilled(20, pinned)) < 2, "the turn holds still while the hole fills");
    const fills = history.asked.slice(asked + 1);
    assert.ok(
        fills.length > 1 && fills.every((q) => q.startsWith("?before=")) && fills[0] === "?before=154&rounds=3",
        `the hole fills from the bottom up: ${JSON.stringify(fills)}`,
    );
    assert.equal(await rowsFrom(20, 159), true, "every message from the turn to the latest");

    history.delay = 2500;
    asked = history.asked.length;
    await evaluate(`document.querySelector('[data-turn-target="0"]').click()`);
    await wait(`!!${seqRow(0)}`, "the first turn");
    assert.equal(history.asked[asked], "?after=-1&rounds=3", "the first turn is read from the start");
    await settle();
    asked = history.asked.length;
    await evaluate(`${feed}.querySelector('[data-gap]').scrollIntoView({block:"center"})`);
    await sleep(100);
    const held = await rowTop(5);
    assert.ok((await driftUntilFilled(5, held)) < 2, "the row above a hole in view holds still while it fills");
    assert.equal(
        history.asked[asked],
        "?after=5&rounds=3",
        `a hole in view fills from its top: ${JSON.stringify(history.asked.slice(asked))}`,
    );
    assert.equal(await rowsFrom(0, 159), true, "every message of the session");

    history.delay = 0;
    await evaluate(`${feed}.parentElement.querySelector('[data-feed-dock] button.bottom-full').click()`);
    await wait(
        `(()=>{const e=${feed};return e.scrollHeight-e.clientHeight-e.scrollTop<=8})()`,
        "the feed at its bottom",
    );
    assert.notEqual(
        await evaluate(
            `(()=>{const h=[...document.querySelectorAll('[data-main-surface] header')].find(e=>e.getClientRects().length>0);return h?getComputedStyle(h).backgroundColor:"rgba(0, 0, 0, 0)"})()`,
        ),
        "rgba(0, 0, 0, 0)",
        "session header has an opaque background so scrolled messages never bleed behind the title",
    );
    const opened = history.opened.length;
    for (let i = 80; i < 100; i++) historyMessages.push(...historyTurn(i));
    for (const res of history.streams) res.end();
    for (let i = 0; i < 100 && history.opened.length <= opened; i++) await sleep(100);
    assert.equal(
        history.opened[opened],
        199,
        `a reconnect streams after the latest page, not from where it left off: ${JSON.stringify(history.opened)}`,
    );
    await wait(`!!${seqRow(199)}`, "the latest message after the reconnect");
    for (let i = 0; i < 100 && (await evaluate(hole)); i++) await sleep(100);
    assert.equal(await rowsFrom(0, 199), true, "the reconnect's hole fills");
    await settle();
    assert.ok(
        await evaluate(`(()=>{const e=${feed};return e.scrollHeight-e.clientHeight-e.scrollTop<=8})()`),
        "the feed following the bottom stays there",
    );
    // Switching sessions never keeps showing the session left while the next one's row is on its way
    history.sessionDelay = 1500;
    await evaluate(
        `history.pushState(null,"","/organizations/101/sessions/1015");dispatchEvent(new PopStateEvent("popstate"))`,
    );
    await sleep(300);
    assert.ok(
        !(await evaluate(`${feed}?.textContent.includes("History answer") ?? false`)),
        "the session left is not shown while the next one loads",
    );
    await wait(`${feed}?.textContent.includes("Turn 30 question") ?? false`, "the next session");
    history.sessionDelay = 0;

    await open(`${WS}/sessions/1011`);
    await wait(`${contentTabs}>0`, "the workspace tab title");
}
