// - Settings > Notifications lists the global notification channels above the browser's own notices: a row says the service,
//   where it sends, what it covers and the last failure, and never the credential; the rows of both sections share one
//   edge for their icons, one for their text and one for what stands at their end, and the channels are equally high;
// - a channel's form is two even columns that fit a laptop's window without scrolling;
// - a channel's form cannot be saved without a name, a credential and an address, and its test says in place whether the
//   message went, without saving anything; the result goes when the form changes;
// - editing keeps the stored credential unless a new one is typed, and a row's switch saves at once;
import assert from "node:assert/strict";
import { notificationChannels } from "../fixtures/ocellus.mjs";
import { writes } from "../server.mjs";

const CHANNELS = "/api/v1/notification-channels";

export default async function ({ evaluate, wait, open }) {
    const dialog = `document.querySelector('[role=dialog]')`;
    const submit = `document.querySelector('[role=dialog] button[type="submit"]')`;
    const button = (scope, text) =>
        `[...${scope}.querySelectorAll('button')].find((e)=>[e.textContent.trim(),e.getAttribute("aria-label")].includes(${JSON.stringify(text)}))`;
    const row = (name) =>
        `[...document.querySelectorAll('[data-list-line-row]')].find((e)=>e.textContent.includes(${JSON.stringify(name)}))`;
    const fill = (label, value) =>
        evaluate(`(()=>{
            const l=[...${dialog}.querySelectorAll('label')].find((e)=>e.textContent.replace("*","").trim()===${JSON.stringify(label)});
            const input=document.getElementById(l.htmlFor);
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(input,${JSON.stringify(value)});
            input.dispatchEvent(new Event("input",{bubbles:true}));
        })()`);
    const sent = async (method, path) => {
        for (let i = 0; i < 200; i++) {
            const w = writes.find((it) => it.method === method && it.path === path);
            if (w) return w.body;
            await new Promise((r) => setTimeout(r, 25));
        }
        throw Error(`no ${method} ${path}`);
    };

    await open("/settings/notifications");
    await wait(`!!${row("Security team")}&&!!${row("On call")}`, "the notification channels");
    const page = await evaluate(`document.querySelector('[data-main-surface]').innerText`);
    assert.ok(
        page.indexOf("Notification Channels") >= 0 &&
            page.indexOf("Notification Channels") < page.indexOf("Browser notifications"),
        "the channels stand above the browser's notices",
    );
    const text = (name) => evaluate(`${row(name)}.innerText`);
    for (const part of ["Telegram", "-1001234567890", "Work stopped", "Enabled"])
        assert.ok((await text("Security team")).includes(part), `a channel's row says ${part}`);
    for (const part of ["Disabled", "Forbidden: bot was kicked"])
        assert.ok((await text("On call")).includes(part), `a failing channel's row says ${part}`);

    const edges = await evaluate(`(()=>{
        const px=(v)=>Math.round(v),uniq=(l)=>[...new Set(l)],rows=[...document.querySelectorAll('[data-main-surface] [data-list-line-row]')];
        const title=(e)=>e.querySelector('.text-sm').getBoundingClientRect(),end=(e)=>e.querySelector('[data-list-line-trigger]>.ml-auto')?.lastElementChild;
        return {rows:rows.length,icons:uniq(rows.map((e)=>px(e.querySelector('svg').getBoundingClientRect().left))),texts:uniq(rows.map((e)=>px(title(e).left))),
            ends:uniq(rows.map(end).filter(Boolean).map((e)=>px(e.getBoundingClientRect().right))),
            heights:uniq(rows.slice(0,2).map((e)=>px(e.getBoundingClientRect().height)))}})()`);
    assert.deepEqual(
        [edges.rows, edges.icons.length, edges.texts.length, edges.ends.length, edges.heights.length],
        [4, 1, 1, 1, 1],
        `the rows line up (${JSON.stringify(edges)})`,
    );

    // Adding one: what is required gates Save and the test
    await evaluate(`${button("document", "Add Channel")}.click()`);
    await wait(`!!${submit}`, "the channel form");
    const columns = await evaluate(`(()=>{
        const px=(v)=>Math.round(v),d=${dialog},body=d.querySelector('[data-slot=dialog-body]'),set=body.querySelector('fieldset').getBoundingClientRect(),mid=(set.left+set.right)/2;
        const grid=[...body.querySelectorAll('section>.grid>*')],cells=grid.map((e)=>e.getBoundingClientRect());
        const control=(e)=>e?.querySelector('input,button')?.getBoundingClientRect().top;
        return {uneven:grid.filter((e,i)=>cells[i+1]?.top===cells[i].top&&control(e)!==control(grid[i+1])).map((e)=>e.textContent),over:body.scrollHeight-body.clientHeight,lefts:[...new Set(cells.map((r)=>px(r.left-(r.left<mid?set.left:mid))))],rights:[...new Set(cells.map((r)=>px((r.right>mid?set.right:mid)-r.right)))]}})()`);
    assert.deepEqual(
        columns,
        { uneven: [], over: 0, lefts: [0, 8], rights: [8, 0] },
        "the form is two even columns, all in view",
    );
    assert.equal(await evaluate(`${submit}.disabled`), true, "an empty form cannot be saved");
    await fill("Name", "Night shift");
    await fill("Bot token", "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456");
    assert.equal(await evaluate(`${submit}.disabled`), true, "a channel without an address cannot be saved");
    await fill("Chat ID", "-100404");
    await wait(`!${submit}.disabled`, "a complete form can be saved");
    writes.length = 0;
    await evaluate(`${button(dialog, "Send Test")}.click()`);
    await wait(`${dialog}.innerText.includes("Send failed: Bad Request: chat not found")`, "the refused test says why");
    await fill("Chat ID", "-1009876543210");
    await wait(`!${dialog}.innerText.includes("Send failed")`, "a changed form drops the last result");
    await evaluate(`${button(dialog, "Send Test")}.click()`);
    await wait(`${dialog}.innerText.includes("Sent, check that it arrived")`, "the test went");
    assert.ok(
        writes.every((w) => w.path === `${CHANNELS}/test`),
        "a test saves nothing",
    );
    writes.length = 0;
    await evaluate(`${submit}.click()`);
    const created = await sent("POST", CHANNELS);
    assert.deepEqual(
        [created.name, created.kind, created.settings, created.locale, created.enabled, created.min_severity],
        ["Night shift", "telegram", { chat_id: "-1009876543210" }, "en", true, "low"],
        "a new channel covers every severity, in the console's language",
    );
    assert.deepEqual(
        created.events,
        ["finding_found", "finding_changed", "goal_met", "work_stopped"],
        "a new channel covers every event",
    );
    await wait(`!${dialog}&&!!${row("Night shift")}`, "the new channel joins the list");

    // Editing: the credential stays on the server unless a new one is typed
    writes.length = 0;
    await evaluate(`${button(row("Night shift"), "Edit")}.click()`);
    await wait(`!!${submit}&&!${submit}.disabled`, "the edit form is complete without the credential");
    await evaluate(
        `[...${dialog}.querySelectorAll('[data-switch-field]')].find((e)=>e.textContent.includes("Goals met")).querySelector('[role=switch]').click()`,
    );
    await evaluate(`${submit}.click()`);
    const id = notificationChannels.at(-1).id;
    const edited = await sent("PUT", `${CHANNELS}/${id}`);
    assert.deepEqual(
        [edited.secret, edited.events],
        ["", ["finding_found", "finding_changed", "work_stopped"]],
        "an edit sends what changed and leaves the credential alone",
    );
    await wait(`!${dialog}`, "the edit form closes");

    writes.length = 0;
    await evaluate(`${button(row("Night shift"), "Disable")}.click()`);
    assert.equal((await sent("PUT", `${CHANNELS}/${id}`)).enabled, false, "a row's switch saves at once");
    await wait(`${row("Night shift")}.innerText.includes("Disabled")`, "the row says so");

    await evaluate(`${button(row("Night shift"), "Delete")}.click()`);
    await wait(
        `!!${button("document.querySelector('[role=dialog],[role=alertdialog]')", "Delete")}`,
        "the confirmation",
    );
    await evaluate(`${button("document.querySelector('[role=dialog],[role=alertdialog]')", "Delete")}.click()`);
    await wait(`!${row("Night shift")}`, "the deleted channel leaves the list");
}
