// - focus: closing an overlay gives the focus back to where it was, however the overlay was opened;
// - input: a child session's view takes input like a top-level session's, in the same message box at the same place;
// - the timeline's layers: every top-level row (the user's input, another input's quote, the model's text, a tool card, a
//   chain or a group) starts on the column's left edge, and a chain's lines are one level in, their glyph under its name; the
//   user's own input is the message box once sent (same width and edges, its text where it was typed);
// - rewriting the last input: the quote block turns into the editor in place (same box, same text column) without moving what
//   is above it, also while the editor grows; cancel restores it; sending is one call to the rewrite route;
// - a running session: its tool chain shows collapsed, joined across a round that goes on calling tools; the last call's
//   output streams in under the live row; Enter cuts in, ⌘Enter queues;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, mod, press, WS, box }) {
    // Focus goes back where it was when an overlay closes, however it was opened: /bug opens a dialog from the message box,
    // and Esc closing it returns the focus to the box
    await open(`${WS}/sessions/1011`);
    await wait(`!!${box}`, "the message box");
    await evaluate(`(${box}.focus(),document.execCommand("insertText",false,"/bug"))`);
    await wait(`!!document.querySelector('[role="listbox"]')`, "the slash menu");
    await press("Enter", "Enter", 13);
    await wait(`!!document.querySelector('[role="dialog"]')`, "the bug report dialog");
    await press("Escape", "Escape", 27);
    await wait(`!document.querySelector('[role="dialog"]')`, "the dialog to close");
    assert.ok(
        await evaluate(`document.activeElement===${box}`),
        "closing an overlay gives the focus back to where it was (the message box after /bug and Esc)",
    );

    // The timeline's layers: the user's input, another input's quote (the Automator's push), the model's text, a tool card and
    // a chain or group of notes all start on the column's left edge; a chain's lines are one level in, their glyph under the
    // chain's name
    const quote = `[...document.querySelectorAll("[data-feed-scroll] [data-category=user] *")].find((e)=>e.childElementCount===0&&e.textContent==="edit me")?.closest('[class*="group/row"]')`;
    const pushed = `document.querySelector("[data-feed-scroll] [data-category=developer] [class*='group/row']")`;
    await open(`${WS}/sessions/1011`);
    await wait(`!!${quote}&&!!${pushed}`, "the last input and the Automator's push");
    await evaluate(`${pushed}.scrollIntoView({block:"center"})`);
    await sleep(300);
    const leads = await evaluate(`(()=>{
        const lead=(row)=>{
            const c=row.dataset.category;
            if(c==="chain"||c==="group") return row.querySelector("button svg");
            if(c==="user"||c==="developer") return row.querySelector('[class*="group/row"]');
            return row.firstElementChild;
        };
        const out={};
        for(const row of document.querySelectorAll("[data-feed-scroll] [data-category]")){
            const el=lead(row);
            if(el) (out[row.dataset.category]??=[]).push(Math.round(el.getBoundingClientRect().left-row.getBoundingClientRect().left));
        }
        return Object.fromEntries(Object.entries(out).map(([c,v])=>[c,[...new Set(v)]]));
    })()`);
    assert.deepEqual(
        Object.keys(leads)
            .sort()
            .map((c) => [c, leads[c]]),
        Object.keys(leads)
            .sort()
            .map((c) => [c, [0]]),
        "every top-level row starts on the timeline's left edge",
    );
    assert.ok(
        ["chain", "developer", "user"].every((c) => c in leads),
        `the layers are measured on each kind: ${JSON.stringify(leads)}`,
    );
    const chainHead = `document.querySelector("[data-feed-scroll] [data-category=chain]").firstElementChild.firstElementChild`;
    await evaluate(
        `${chainHead}.scrollIntoView({block:"center"}),${chainHead}.getAttribute("data-state")==="open"||${chainHead}.click()`,
    );
    await wait(`${chainHead}.getAttribute("data-state")==="open"`, "a chain to open");
    const level2 = await evaluate(`(()=>{
        const head=${chainHead};
        const name=head.querySelector("span").getBoundingClientRect();
        const glyph=head.closest("[data-category]").querySelector('button[class*="group/step"]').firstElementChild.getBoundingClientRect();
        return {name:Math.round(name.left*2)/2,glyph:Math.round((glyph.left+glyph.width/2)*2)/2};
    })()`);
    assert.ok(
        Math.abs(level2.glyph - level2.name) <= 1.5,
        `a chain's lines are one level in, their glyph under its name: ${JSON.stringify(level2)}`,
    );
    assert.deepEqual(
        await evaluate(`(()=>{
            const q=${pushed};
            const mds=q.querySelectorAll('.not-md .md[data-md-size="xs"]');
            const [field,body]=mds;
            const li=body?.querySelector("li");
            const h2=body?.querySelector("h2");
            return {
                count:mds.length,
                fieldBold:field?.querySelector("strong")?.textContent??"",
                fieldCode:field?.querySelector("code")?.textContent??"",
                fieldFont:field?getComputedStyle(field).fontSize:"",
                bodyBold:li?.querySelector("strong")?.textContent??"",
                bodyFont:li?getComputedStyle(li).fontSize:"",
                h2Font:h2?getComputedStyle(h2).fontSize:"",
            };
        })()`),
        {
            count: 2,
            fieldBold: "scope",
            fieldCode: "/api/v1",
            fieldFont: "13px",
            bodyBold: "auth",
            bodyFont: "13px",
            h2Font: "14px",
        },
        "pushed event cards render field values and body_markdown as xs Markdown",
    );
    // A lone event is open; a batch is one line an event, and an open event's details keep one left edge however deep its
    // values nest, with a long list cut to five
    const batch = `${pushed}.querySelectorAll("[data-event-list]")[1]`;
    const lines = `[...${batch}.querySelectorAll("[data-event]")]`;
    assert.deepEqual(
        await evaluate(
            `[...${pushed}.querySelectorAll("[data-event] > div:first-child > button")].map((b)=>b.getAttribute("aria-expanded"))`,
        ),
        ["true", "false", "false"],
        "a lone event opens by itself, a batch starts folded",
    );
    assert.deepEqual(
        await evaluate(`${lines}.map((e)=>e.querySelector("[data-event-note]")?.textContent)`),
        ["Signs in through /api/v1/session", "surveys 3 · observations 14"],
        "a folded event sums itself up in one line",
    );
    await wait(`${lines}[0].textContent.includes("@Child checks")`, "an event names the session it came from");
    await evaluate(`${lines}[0].querySelector("button[aria-expanded]").click()`);
    await wait(`!!${batch}.querySelector("dl")`, "the event's details");
    assert.deepEqual(
        await evaluate(`(()=>{
            const e=${lines}[0],left=(n)=>Math.round(n.getBoundingClientRect().left);
            const lists=[...e.querySelectorAll("dd ul")];
            return {
                edges:new Set([e.querySelector("[data-event-facts]"),e.querySelector(".md"),...e.querySelectorAll("dt")].map(left)).size,
                values:new Set([...e.querySelectorAll("dd li")].map(left)).size,
                nested:e.querySelectorAll("dd dl, li li").length,items:lists.map((l)=>l.children.length),
                over:e.lastElementChild.scrollWidth-e.lastElementChild.clientWidth,
            };
        })()`),
        { edges: 1, values: 1, nested: 0, items: [5, 1], over: 0 },
        "an open event has one level of details",
    );
    // The user's input is the message box once sent: as wide as the message box, its text where it was typed
    await evaluate(`${quote}.scrollIntoView({block:"center"})`);
    await sleep(300);
    const sentBox = await evaluate(
        `(()=>{const q=${quote}.getBoundingClientRect();const c=${quote}.firstElementChild.getBoundingClientRect();const b=${box}.closest("section").getBoundingClientRect();return {left:Math.round(q.left-b.left),width:Math.round(q.width-b.width),text:Math.round(c.left-b.left)}})()`,
    );
    assert.deepEqual(
        [sentBox.left, sentBox.width],
        [0, 0],
        "the user's input is as wide as the message box and lines up with it",
    );
    assert.ok(
        Math.abs(sentBox.text - 16) <= 1,
        `the user's text starts where it was typed: ${JSON.stringify(sentBox)}`,
    );

    // Rewriting the last input: the quote block itself becomes the editor. Same box, same text column, nothing above it moves
    // (the view follows the bottom, so a box that is not held would move up as the editor grows); Esc gives the quote back;
    // sending is exactly one call to the rewrite route, and the console opens the new session
    await open(`${WS}/sessions/1011`);
    await wait(`!!${quote}`, "the last input");
    await sleep(500);
    await evaluate(`(window.__quote=${quote},0)`);
    const geometry = `(()=>{const f=window.__quote;const r=f.getBoundingClientRect();const c=f.firstElementChild.getBoundingClientRect();return {connected:f.isConnected,top:Math.round(r.top),left:Math.round(r.left),width:Math.round(r.width),textLeft:Math.round(c.left),textWidth:Math.round(c.width)}})()`;
    const editor = `window.__quote.querySelector('[contenteditable="true"]')`;
    const reading = await evaluate(geometry);
    writes.length = 0;
    await evaluate(`window.__quote.lastElementChild.querySelector("button:not([aria-haspopup])").click()`);
    await wait(`!!${editor}`, "the quote block to turn into the editor in place");
    await sleep(300);
    assert.deepEqual(
        await evaluate(geometry),
        reading,
        "the editor replaces the quote in place: same box, same text column",
    );
    assert.equal(await evaluate(`${editor}.textContent`), "edit me", "the editor starts from the input's text");
    assert.ok(await evaluate(`${editor}.contains(document.activeElement)`), "the editor has the focus");
    await press("Enter", "Enter", 13, 8);
    await press("Enter", "Enter", 13, 8);
    await evaluate(`document.execCommand("insertText",false,"more")`);
    await sleep(300);
    assert.ok(
        (await evaluate(`window.__quote.getBoundingClientRect().height`)) > 60,
        "the editor grows with its lines",
    );
    assert.deepEqual(await evaluate(geometry), reading, "a growing editor moves nothing above it: the box stays put");
    await press("Escape", "Escape", 27);
    await wait(`!${editor}`, "Esc to give the quote back");
    assert.equal(await evaluate(`${quote}===window.__quote`), true, "the quote comes back in the same box");
    assert.deepEqual(await evaluate(geometry), reading, "cancelling restores the quote where it was");
    await evaluate(`window.__quote.lastElementChild.querySelector("button:not([aria-haspopup])").click()`);
    await wait(`!!${editor}`, "the editor again");
    await wait(`${editor}.contains(document.activeElement)`, "the reopened editor to take focus before typing");
    await evaluate(
        `(()=>{const el=${editor};el.focus();getSelection().selectAllChildren(el);document.execCommand("insertText",false,"edited")})()`,
    );
    await wait(`${editor}.textContent==="edited"`, "the rewrite text to be inserted");
    await sleep(50);
    await press("Enter", "Enter", 13);
    await wait(`location.pathname==="/organizations/101/sessions/1013"`, "the console to open the new session");
    assert.deepEqual(
        writes.filter((w) => w.path.includes("/sessions/")).map((w) => [w.method, w.path, w.body?.seq, w.body?.text]),
        [["POST", "/api/v1/agent/sessions/1011/rewrite", 10, "edited"]],
        "sending a rewrite is exactly one call to the rewrite route",
    );

    // A running session: the tool chain shows collapsed and stays so, a round that goes on calling tools after the previous
    // round's chain joins it (one chain, no round foot between), and the last call's output streams in under the live row,
    // its last lines only. Enter sends a running session's message as a cut-in, ⌘Enter queues it until the round ends.
    await open(`${WS}/sessions/1016`);
    const liveFeed = `[...document.querySelectorAll('[data-feed-scroll]')].find(e=>e.getClientRects().length)`;
    await wait(`${liveFeed}?.textContent.includes("line 9")`, "the running command's output under the live row");
    assert.deepEqual(
        await evaluate(
            `[...${liveFeed}.querySelectorAll("[data-category=chain] > [data-state]")].map((e)=>e.dataset.state)`,
        ),
        ["closed"],
        "the running session's tool calls are one chain across both rounds, and it shows collapsed",
    );
    assert.deepEqual(
        await evaluate(
            `(()=>{const pre=[...${liveFeed}.querySelectorAll("pre")].find((e)=>e.textContent.includes("line 9"));return pre.textContent.split("\\n")})()`,
        ),
        ["line 4", "line 5", "line 6", "line 7", "line 8", "line 9"],
        "the live row shows the last lines of the running call's output",
    );
    await wait(`!!${box}`, "the running session's message box");
    writes.length = 0;
    await evaluate(`(${box}.focus(),document.execCommand("insertText",false,"now"))`);
    const sent = async (n, what) => {
        for (let i = 0; i < 50 && writes.filter((w) => w.path.endsWith("/input")).length < n; i++) await sleep(100);
        assert.equal(writes.filter((w) => w.path.endsWith("/input")).length, n, what);
    };
    await press("Enter", "Enter", 13);
    await sent(1, "Enter sends the message");
    await evaluate(`(${box}.focus(),document.execCommand("insertText",false,"later"))`);
    await mod("Enter", "Enter", 13);
    await sent(2, "⌘Enter sends the message");
    assert.deepEqual(
        writes.filter((w) => w.path.endsWith("/input")).map((w) => [w.body.text, Boolean(w.body.next_round)]),
        [
            ["now", false],
            ["later", true],
        ],
        "Enter cuts in while the session runs, ⌘Enter queues until the round ends",
    );

    // A child session takes input like a top-level one: its view has the same message box, at the same place
    const boxAt = `(()=>{const r=${box}.closest("section").getBoundingClientRect();return [r.left,r.width,r.bottom].map(Math.round).join(",")})()`;
    await open(`${WS}/sessions/1011`);
    await wait(`!!${box}`, "the message box of a top-level session");
    const topBox = await evaluate(boxAt);
    await open(`${WS}/sessions/1012`);
    await wait(`!!${box}`, "the message box of a child session");
    assert.equal(await evaluate(boxAt), topBox, "a child session's message box sits where a top-level session's does");
}
