// - up and down are one primitive (↑↓, and ⌃P ⌃N on the Mac): turn by turn in the feed with sensible ends, history in the
//   message box;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { send } from "../chrome.mjs";

export default async function ({ sessionId, evaluate, wait, open, WS, box, feed, settle }) {
    // Up and down are one primitive: ↑↓ and, on the Mac, ⌃P ⌃N. In the conversation body they walk turn by turn (up goes to
    // the start of the turn being read, then the one before); past the first turn up reaches the start of the session, past
    // the last turn (or at the bottom) down returns to the bottom; quick presses continue from the turn being scrolled to.
    await open(`${WS}/sessions/1015`);
    await wait(`${feed}?.querySelectorAll('[data-user-turn]').length===30`, "the turn fixtures");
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
    const turnAt = `(()=>{const e=${feed};const line=e.getBoundingClientRect().top+(parseFloat(getComputedStyle(e).scrollPaddingTop)||0);
        const at=[...e.querySelectorAll('[data-user-turn]')].find(r=>Math.abs(r.getBoundingClientRect().top-line)<=6);
        return {turn:at?Number(at.dataset.userTurn):null,top:Math.round(e.scrollTop),gap:Math.round(e.scrollHeight-e.clientHeight-e.scrollTop)}})()`;
    const KEYS = {
        up: ["ArrowUp", "ArrowUp", 38, 0],
        down: ["ArrowDown", "ArrowDown", 40, 0],
        ctrlP: ["p", "KeyP", 80, 2],
        ctrlN: ["n", "KeyN", 78, 2],
    };
    // ⌃P ⌃N are the Mac's spelling of ↑↓; elsewhere Ctrl+P is Go to File, so off the Mac those steps press the arrows
    const mac = await evaluate(`/Mac|iPhone|iPad/.test(navigator.platform)`);
    const stroke = async (name) => {
        const [key, code, vk, modifiers] = KEYS[mac ? name : ({ ctrlP: "up", ctrlN: "down" }[name] ?? name)];
        for (const type of ["rawKeyDown", "keyUp"])
            await send("Input.dispatchKeyEvent", { type, key, code, windowsVirtualKeyCode: vk, modifiers }, sessionId);
    };
    const walk = async (name) => {
        await stroke(name);
        await settle();
        return evaluate(turnAt);
    };
    await evaluate(`${feed}.focus()`);
    assert.equal((await walk("up")).turn, 59, "↑ from inside the last turn goes to its start");
    assert.equal((await walk("ctrlP")).turn, 57, "⌃P goes to the turn before, like ↑");
    assert.equal((await walk("up")).turn, 55, "↑ again goes one more turn up");
    for (const name of ["up", "ctrlP", "up"]) {
        await stroke(name);
        await sleep(60);
    }
    await settle();
    assert.equal(
        (await evaluate(turnAt)).turn,
        49,
        "three quick presses go three turns up, counted from the turn being scrolled to",
    );
    assert.equal((await walk("down")).turn, 51, "↓ goes to the next turn");
    assert.equal((await walk("ctrlN")).turn, 53, "⌃N goes to the next turn, like ↓");
    await evaluate(`document.querySelector('[data-turn-target="1"]').click()`);
    await settle();
    await evaluate(`${feed}.focus()`);
    assert.equal((await evaluate(turnAt)).turn, 1, "the rail goes to the first turn");
    assert.equal((await walk("up")).top, 0, "↑ before the first turn goes to the start of the session");
    assert.equal((await walk("ctrlP")).top, 0, "⌃P at the start of the session stays there");
    assert.equal((await walk("ctrlN")).turn, 1, "⌃N from the start goes to the first turn");
    await evaluate(`document.querySelector('[data-turn-target="59"]').click()`);
    await settle();
    await evaluate(`${feed}.focus()`);
    const last = await evaluate(turnAt);
    assert.ok(
        last.turn === 59 && last.gap > 8,
        `the rail goes to the start of the long last turn: ${JSON.stringify(last)}`,
    );
    assert.ok((await walk("down")).gap <= 8, "↓ in the last turn returns to the bottom");
    assert.ok((await walk("ctrlN")).gap <= 8, "⌃N at the bottom stays at the bottom");
    // In the message box ↑ on the first line brings back the inputs sent before (as ⌃P did), ↓ goes back to the draft
    await evaluate(`${box}.focus()`);
    await stroke("up");
    await wait(`${box}.textContent.includes("Turn 30 question")`, "↑ in an empty message box recalls the last input");
    await stroke("down");
    await wait(`!${box}.textContent.includes("Turn 30 question")`, "↓ returns to the draft");
}
